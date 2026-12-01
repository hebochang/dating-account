package account

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/99xiangqin/dating-shared/gen/dating/account/v1"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestPasswordInput(t *testing.T) {
	s := &Server{}
	for _, tc := range []struct {
		name, password string
		want           codes.Code
	}{
		{"Ab_123", strings.Repeat("密", 24), codes.Unavailable},
		{"ab", "password", codes.InvalidArgument},
		{"ab 123", "password", codes.InvalidArgument},
		{"ＡBC", "password", codes.InvalidArgument},
		{strings.Repeat("A", 33), "password", codes.InvalidArgument},
		{"abc", "1234567", codes.InvalidArgument},
		{"abc", strings.Repeat("密", 25), codes.InvalidArgument},
		{"abc", "01234567\xff", codes.InvalidArgument},
	} {
		request := &pb.PasswordRequest{Username: tc.name, Password: tc.password, IdempotencyKey: "test-key"}
		for _, method := range []func(context.Context, *pb.PasswordRequest) (*pb.LoginResponse, error){s.RegisterPassword, s.LoginPassword} {
			if _, err := method(context.Background(), request); status.Code(err) != tc.want {
				t.Fatalf("username %q, password length %d: %v", tc.name, len(tc.password), err)
			}
		}
	}
}

func TestMySQLPasswordSessions(t *testing.T) {
	dsn := os.Getenv("ACCOUNT_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set ACCOUNT_TEST_MYSQL_DSN with migrations 000002 and 000003 applied")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal("invalid test database configuration")
	}
	t.Cleanup(func() { db.Close() })
	now := time.Now().Truncate(time.Second)
	s := &Server{db: db, key: []byte(strings.Repeat("k", 32)), issuer: "test", audience: "dating-app", now: func() time.Time { return now }}
	var nonce [8]byte
	rand.Read(nonce[:])
	username := "test_" + hex.EncodeToString(nonce[:])
	password := "  密码test spaces  "
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	request := func(name, pass, key string) *pb.PasswordRequest {
		return &pb.PasswordRequest{Username: name, Password: pass, DeviceId: "device", IdempotencyKey: key}
	}
	t.Cleanup(func() {
		var id string
		if err := db.QueryRow("SELECT user_id FROM account_password_users WHERE username=?", username).Scan(&id); err == sql.ErrNoRows {
			return
		} else if err != nil {
			t.Error("cleanup lookup failed")
			return
		}
		for _, q := range []string{"DELETE FROM account_sessions WHERE user_id=?", "DELETE FROM account_password_users WHERE user_id=?", "DELETE FROM accounts WHERE user_id=?"} {
			if _, err := db.Exec(q, id); err != nil {
				t.Error("failed to clean up test account")
				return
			}
		}
	})
	// 两个并发注册用不同的幂等键，只能有一个创建用户名和会话。
	var wg sync.WaitGroup
	var replies [2]*pb.LoginResponse
	var errs [2]error
	keys := [2]string{"sign-up-one", "sign-up-two"}
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replies[i], errs[i] = s.RegisterPassword(ctx, request(username, password, keys[i]))
		}()
	}
	wg.Wait()
	winner := 0
	if errs[0] != nil {
		winner = 1
	}
	if errs[winner] != nil || !replies[winner].GetIsNewUser() || status.Code(errs[1-winner]) != codes.AlreadyExists {
		t.Fatalf("registration race: %v / %v", errs[0], errs[1])
	}
	first := replies[winner]
	replayed, err := s.RegisterPassword(ctx, request(strings.ToUpper(username), password, keys[winner]))
	if err != nil || !proto.Equal(replayed, first) {
		t.Fatal("registration retry did not use original session")
	}
	if _, err = s.RegisterPassword(ctx, request(username, "wrong-password", keys[winner])); status.Code(err) != codes.Unauthenticated {
		t.Fatal("registration replay accepted the wrong password")
	}
	var storedHash []byte
	if err = db.QueryRow("SELECT password_hash FROM account_password_users WHERE username=?", username).Scan(&storedHash); err != nil {
		t.Fatal("missing password hash")
	}
	cost, err := bcrypt.Cost(storedHash)
	if err != nil || cost < bcrypt.DefaultCost || bcrypt.CompareHashAndPassword(storedHash, []byte(password)) != nil {
		t.Fatal("invalid password hash")
	}
	login := request(strings.ToUpper(username), password, "sign-in")
	for i := range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); replies[i], errs[i] = s.LoginPassword(ctx, login) }()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || !proto.Equal(replies[0], replies[1]) || replies[0].UserId != first.UserId || replies[0].IsNewUser || replies[0].RefreshToken == first.RefreshToken {
		t.Fatalf("concurrent login retry: %v / %v", errs[0], errs[1])
	}
	signed := replies[0]
	refresh, err := s.RefreshSession(ctx, &pb.RefreshSessionRequest{RefreshToken: signed.RefreshToken, DeviceId: "device", IdempotencyKey: "rotate"})
	if err != nil || refresh.UserId != first.UserId || refresh.RefreshToken == signed.RefreshToken {
		t.Fatal("password session did not rotate")
	}
	if _, err = s.LoginPassword(ctx, login); status.Code(err) != codes.Unauthenticated {
		t.Fatal("rotated login replay was accepted")
	}
	_, missing := s.LoginPassword(ctx, request(username+"x", password, "bad"))
	if status.Code(missing) != codes.Unauthenticated {
		t.Fatal("unknown account accepted")
	}
	for i := 0; i < passwordFailureLimit; i++ {
		_, err = s.LoginPassword(ctx, request(username, strings.TrimSpace(password), "bad"))
		if status.Code(err) != codes.Unauthenticated || err.Error() != missing.Error() {
			t.Fatal("credentials exposed account existence")
		}
	}
	if _, err = s.LoginPassword(ctx, request(username, password, "locked")); status.Code(err) != codes.Unauthenticated {
		t.Fatal("lockout bypassed")
	}
	now = now.Add(passwordLockTime)
	if _, err = s.LoginPassword(ctx, request(username, password, "unlocked")); err != nil {
		t.Fatalf("login after lockout: %v", err)
	}
}
