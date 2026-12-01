package account

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	pb "github.com/99xiangqin/dating-shared/gen/dating/account/v1"
	"github.com/go-sql-driver/mysql"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	passwordFailureLimit = 5
	passwordLockTime     = time.Minute
	// A fixed, valid cost-10 bcrypt hash serves only to match the cost of a missing user.
	dummyPasswordHash = "$2a$10$XajjQvNhvvRt5GSeFk1xFeyqRrsxkhBkUiQeg0dt.wU1qD4aFDcga"
)

var (
	usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_]{3,32}$`)
	usernameTaken   = status.Error(codes.AlreadyExists, "username already registered")
	passwordSlots   = make(chan struct{}, min(8, runtime.GOMAXPROCS(0)))
)

func (s *Server) RegisterPassword(ctx context.Context, r *pb.PasswordRequest) (*pb.LoginResponse, error) {
	return s.passwordSession(ctx, r, true)
}

func (s *Server) LoginPassword(ctx context.Context, r *pb.PasswordRequest) (*pb.LoginResponse, error) {
	return s.passwordSession(ctx, r, false)
}

func (s *Server) passwordSession(ctx context.Context, r *pb.PasswordRequest, register bool) (*pb.LoginResponse, error) {
	if !usernamePattern.MatchString(r.GetUsername()) || !utf8.ValidString(r.GetPassword()) ||
		len(r.GetPassword()) < 8 || len(r.GetPassword()) > 72 || !validRequest(r.GetDeviceId(), r.GetIdempotencyKey()) {
		return nil, status.Error(codes.InvalidArgument, "invalid username or password format")
	}
	if s.db == nil || len(s.key) < 32 {
		return nil, unavailable
	}
	select {
	case passwordSlots <- struct{}{}:
		defer func() { <-passwordSlots }()
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	username := strings.ToLower(r.Username)
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, unavailable
	}
	defer tx.Rollback()

	var user string
	operation := "password-register"
	if !register {
		operation = "password-login"
		user, err = s.verifyPassword(ctx, tx, username, r.Password)
		if err != nil {
			return nil, err
		}
	}
	// Passwords never enter the replay keys. Every credential replay must still pass bcrypt.
	session, err := s.reserveSession(ctx, tx, s.digest(operation, username, r.IdempotencyKey),
		s.digest("password-request", username, r.DeviceId), r.DeviceId)
	if err != nil {
		return nil, err
	}
	if register && session.generation == 0 {
		userID, err := registerUsername(ctx, tx, username, r.Password)
		if err != nil {
			return nil, err
		}
		session.user, session.newUser = userID, true
		return s.issueSession(ctx, tx, session)
	}
	if register {
		user, err = s.verifyPassword(ctx, tx, username, r.Password)
		if err != nil {
			return nil, err
		}
	}
	if session.generation != 0 {
		if session.user != user {
			return nil, invalidCredential
		}
		if err = tx.Commit(); err != nil {
			return nil, unavailable
		}
		return s.response(session)
	}
	session.user = user
	return s.issueSession(ctx, tx, session)
}

func registerUsername(ctx context.Context, tx *sql.Tx, username, password string) (string, error) {
	var id [16]byte
	rand.Read(id[:])
	userID := hex.EncodeToString(id[:])
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", unavailable
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO accounts (user_id) VALUES (?)", userID); err != nil {
		return "", unavailable
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO account_password_users (username,user_id,password_hash) VALUES (?,?,?)", username, userID, hash)
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
		return "", usernameTaken
	}
	if err != nil {
		return "", unavailable
	}
	return userID, nil
}

func (s *Server) verifyPassword(ctx context.Context, tx *sql.Tx, username, password string) (string, error) {
	var user string
	var hash []byte
	var failures int
	var lockedUntil int64
	err := tx.QueryRowContext(ctx, `SELECT user_id, password_hash, failed_attempts, locked_until
		FROM account_password_users WHERE username=? FOR UPDATE`, username).Scan(&user, &hash, &failures, &lockedUntil)
	now := s.now().Unix()
	if err == sql.ErrNoRows || (err == nil && lockedUntil > now) {
		_ = bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte(password))
		return "", invalidCredential
	}
	if err != nil {
		return "", unavailable
	}
	if err := bcrypt.CompareHashAndPassword(hash, []byte(password)); err != nil {
		failures++
		lockedUntil = 0
		if failures >= passwordFailureLimit {
			failures = 0
			lockedUntil = now + int64(passwordLockTime/time.Second)
		}
		_, err := tx.ExecContext(ctx, "UPDATE account_password_users SET failed_attempts=?, locked_until=? WHERE username=?", failures, lockedUntil, username)
		if err != nil {
			return "", unavailable
		}
		// Invalid passwords have no new session to commit. Persist only the attempt.
		if err = tx.Commit(); err != nil {
			return "", unavailable
		}
		return "", invalidCredential
	}
	if failures != 0 || lockedUntil != 0 {
		if _, err := tx.ExecContext(ctx, "UPDATE account_password_users SET failed_attempts=0, locked_until=0 WHERE username=?", username); err != nil {
			return "", unavailable
		}
	}
	return user, nil
}
