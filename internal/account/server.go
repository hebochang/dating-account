package account

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/99xiangqin/dating-shared/auth"
	"github.com/99xiangqin/dating-shared/config"
	pb "github.com/99xiangqin/dating-shared/gen/dating/account/v1"
	"github.com/golang-jwt/jwt/v4"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	accessLifetime  = time.Hour
	sessionLifetime = 30 * 24 * time.Hour
	retryWindow     = 2 * time.Minute
)

var (
	identifier        = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	authorizationCode = regexp.MustCompile(`^[A-Za-z0-9._-]{1,256}$`)
	unavailable       = status.Error(codes.Unavailable, "account login temporarily unavailable")
	invalidCredential = status.Error(codes.Unauthenticated, "credential expired or invalid")
)

type Server struct {
	pb.UnimplementedAccountServiceServer
	db               *sql.DB
	appID            string
	exchange         func(context.Context, string) (string, error)
	key              []byte
	issuer, audience string
	now              func() time.Time
}

func NewServer(db *sql.DB, cfg config.Auth) *Server {
	appID, appSecret := os.Getenv("WECHAT_APP_ID"), os.Getenv("WECHAT_APP_SECRET")
	s := &Server{db: db, key: []byte(os.Getenv(cfg.SecretEnv)), issuer: cfg.Issuer, audience: cfg.Audience, now: time.Now, appID: appID}
	if appID != "" && len(appID) <= 128 && appSecret != "" {
		s.exchange = wechatExchange(appID, appSecret)
	}
	return s
}

func validRequest(device, key string) bool {
	return (device == "" || identifier.MatchString(device)) && identifier.MatchString(key)
}

// 长度前缀让字段边界没有歧义。
func (s *Server) digest(label string, fields ...string) []byte {
	h := hmac.New(sha256.New, s.key)
	h.Write([]byte(label))
	for _, field := range fields {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
		h.Write([]byte(field))
	}
	return h.Sum(nil)
}

func (s *Server) Login(ctx context.Context, r *pb.LoginRequest) (*pb.LoginResponse, error) {
	if r.GetChallengeId() != "" || !authorizationCode.MatchString(r.GetCode()) || !validRequest(r.GetDeviceId(), r.GetIdempotencyKey()) {
		return nil, status.Error(codes.InvalidArgument, "invalid WeChat login request")
	}
	if s.exchange == nil || s.db == nil || len(s.key) < 32 {
		return nil, unavailable
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, unavailable
	}
	defer tx.Rollback()
	session, err := s.reserveSession(ctx, tx, s.digest("wechat-code", s.appID, r.Code),
		s.digest("wechat-request", r.Code, r.DeviceId, r.IdempotencyKey), r.DeviceId)
	if err != nil {
		return nil, err
	}
	if session.generation != 0 {
		return s.response(session)
	}
	openID, err := s.exchange(ctx, r.Code)
	if err != nil {
		return nil, err
	}
	var candidate [16]byte
	rand.Read(candidate[:])
	proposedUser := hex.EncodeToString(candidate[:])
	_, err = tx.ExecContext(ctx, `INSERT INTO account_wechat_users (user_id, app_id, open_id)
		VALUES (?, ?, ?) ON DUPLICATE KEY UPDATE user_id = user_id`, proposedUser, s.appID, openID)
	if err != nil {
		return nil, unavailable
	}
	err = tx.QueryRowContext(ctx, `SELECT user_id FROM account_wechat_users WHERE app_id=? AND open_id=?`, s.appID, openID).Scan(&session.user)
	if err != nil {
		return nil, unavailable
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO accounts (user_id) VALUES (?) ON DUPLICATE KEY UPDATE user_id=user_id`, session.user)
	if err != nil {
		return nil, unavailable
	}
	session.newUser = session.user == proposedUser
	return s.issueSession(ctx, tx, session)
}

func (s *Server) reserveSession(ctx context.Context, tx *sql.Tx, operation, request []byte, device string) (sessionState, error) {
	var id [16]byte
	rand.Read(id[:])
	_, err := tx.ExecContext(ctx, `INSERT INTO account_sessions
		(session_id, login_code_hash, login_request_hash, device_hash) VALUES (?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE session_id = session_id`, id[:], operation, request, s.digest("device", device))
	if err != nil {
		return sessionState{}, unavailable
	}
	var session sessionState
	var savedRequest []byte
	err = tx.QueryRowContext(ctx, `SELECT session_id, IFNULL(user_id,''), generation, issued_at, expires_at,
		is_new_user, login_request_hash FROM account_sessions WHERE login_code_hash=? FOR UPDATE`, operation).
		Scan(&session.id, &session.user, &session.generation, &session.issued, &session.expires, &session.newUser, &savedRequest)
	if err != nil {
		return sessionState{}, unavailable
	}
	if session.generation != 0 && (session.generation != 1 || !hmac.Equal(savedRequest, request) || !session.canRetry(s.now().Unix())) {
		return sessionState{}, invalidCredential
	}
	return session, nil
}

func (s *Server) issueSession(ctx context.Context, tx *sql.Tx, session sessionState) (*pb.LoginResponse, error) {
	session.generation = 1
	session.issued = s.now().Unix()
	session.expires = session.issued + int64(sessionLifetime/time.Second)
	refreshHash := sha256.Sum256([]byte(s.refreshToken(session)))
	_, err := tx.ExecContext(ctx, `UPDATE account_sessions SET user_id=?, generation=?, issued_at=?, expires_at=?,
		refresh_hash=?, is_new_user=? WHERE session_id=?`, session.user, session.generation, session.issued,
		session.expires, refreshHash[:], session.newUser, session.id)
	if err != nil {
		return nil, unavailable
	}
	if err := tx.Commit(); err != nil {
		return nil, unavailable
	}
	return s.response(session)
}

type sessionState struct {
	id              []byte
	user            string
	generation      uint64
	issued, expires int64
	newUser         bool
}

func (session sessionState) canRetry(now int64) bool {
	return now >= session.issued && now < session.issued+int64(retryWindow/time.Second) && now < session.expires
}

// 前缀用于定位会话。密钥后缀只能由签发方重新生成。
func (s *Server) refreshToken(session sessionState) string {
	id := base64.RawURLEncoding.EncodeToString(session.id)
	secret := s.digest("refresh-token", id, strconv.FormatUint(session.generation, 10))
	return id + "." + base64.RawURLEncoding.EncodeToString(secret)
}

func (s *Server) RefreshSession(ctx context.Context, r *pb.RefreshSessionRequest) (*pb.LoginResponse, error) {
	if r.GetRefreshToken() == "" || !validRequest(r.GetDeviceId(), r.GetIdempotencyKey()) {
		return nil, status.Error(codes.InvalidArgument, "invalid refresh request")
	}
	raw := r.GetRefreshToken()
	if len(raw) != 66 || raw[22] != '.' {
		return nil, invalidCredential
	}
	id, err := base64.RawURLEncoding.Strict().DecodeString(raw[:22])
	if err != nil || len(id) != 16 {
		return nil, invalidCredential
	}
	if s.db == nil || len(s.key) < 32 {
		return nil, unavailable
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, unavailable
	}
	defer tx.Rollback()
	session := sessionState{id: id}
	var device, savedHash, savedRequest []byte
	err = tx.QueryRowContext(ctx, `SELECT user_id, generation, issued_at, expires_at, device_hash,
		refresh_hash, last_refresh_request FROM account_sessions WHERE session_id=? FOR UPDATE`, id).
		Scan(&session.user, &session.generation, &session.issued, &session.expires, &device, &savedHash, &savedRequest)
	if err == sql.ErrNoRows {
		return nil, invalidCredential
	}
	if err != nil {
		return nil, unavailable
	}
	now := s.now().Unix()
	if now >= session.expires || len(savedHash) == 0 || !hmac.Equal(device, s.digest("device", r.DeviceId)) {
		return nil, invalidCredential
	}
	requestHash := s.digest("refresh-request", raw, r.DeviceId, r.IdempotencyKey)
	if hmac.Equal(requestHash, savedRequest) && session.canRetry(now) {
		return s.response(session)
	}
	hash := sha256.Sum256([]byte(raw))
	if !hmac.Equal(savedHash, hash[:]) {
		return nil, invalidCredential
	}
	session.generation++
	session.issued = now
	newHash := sha256.Sum256([]byte(s.refreshToken(session)))
	_, err = tx.ExecContext(ctx, `UPDATE account_sessions SET generation=?, issued_at=?, refresh_hash=?, last_refresh_request=?
		WHERE session_id=?`, session.generation, now, newHash[:], requestHash, session.id)
	if err != nil {
		return nil, unavailable
	}
	if err := tx.Commit(); err != nil {
		return nil, unavailable
	}
	return s.response(session)
}

func (s *Server) response(session sessionState) (*pb.LoginResponse, error) {
	issued := time.Unix(session.issued, 0)
	expires := time.Unix(min(session.issued+int64(accessLifetime/time.Second), session.expires), 0)
	claims := auth.Claims{Role: "user", RegisteredClaims: jwt.RegisteredClaims{
		Subject: session.user, Issuer: s.issuer, Audience: jwt.ClaimStrings{s.audience},
		ID:       hex.EncodeToString(session.id) + "." + strconv.FormatUint(session.generation, 10),
		IssuedAt: jwt.NewNumericDate(issued), ExpiresAt: jwt.NewNumericDate(expires),
	}}
	accessToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(s.key)
	if err != nil {
		return nil, unavailable
	}
	return &pb.LoginResponse{UserId: session.user, AccessToken: accessToken, RefreshToken: s.refreshToken(session),
		ExpiresAt: timestamppb.New(expires), IsNewUser: session.newUser}, nil
}
