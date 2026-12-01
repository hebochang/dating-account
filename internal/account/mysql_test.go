package account

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/99xiangqin/dating-shared/gen/dating/account/v1"
	_ "github.com/go-sql-driver/mysql"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// 将 ACCOUNT_TEST_MYSQL_DSN 设为已包含 000002 和 000003 迁移的测试数据库。
// 每次运行使用独立的应用标识，并在清理时删除自己的会话和用户。
func TestMySQLLoginAndRotation(t *testing.T) {
	dsn := os.Getenv("ACCOUNT_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set ACCOUNT_TEST_MYSQL_DSN to run against MySQL")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal("failed to configure test database")
	}
	t.Cleanup(func() { db.Close() })
	var nonce [16]byte
	rand.Read(nonce[:])
	now := time.Now().Truncate(time.Second)
	var exchanges atomic.Int64
	s := Server{db: db, appID: "test-" + hex.EncodeToString(nonce[:]), key: []byte(strings.Repeat("K", 32)), now: func() time.Time { return now }, issuer: "test", audience: "dating-app",
		exchange: func(ctx context.Context, code string) (string, error) {
			exchanges.Add(1)
			if code == "invalid" {
				return "", invalidCredential
			}
			if strings.HasPrefix(code, "pair-") {
				return "another-openid", nil
			}
			return "stable-openid", nil
		}}
	t.Cleanup(func() {
		if _, err := db.Exec(`DELETE s FROM account_sessions s JOIN account_wechat_users u ON s.user_id=u.user_id WHERE u.app_id=?`, s.appID); err != nil {
			t.Error("failed to remove test sessions")
		}
		if _, err := db.Exec(`DELETE a FROM accounts a JOIN account_wechat_users u ON a.user_id=u.user_id WHERE u.app_id=?`, s.appID); err != nil {
			t.Error("failed to remove test account identities")
		}
		if _, err := db.Exec(`DELETE FROM account_wechat_users WHERE app_id=?`, s.appID); err != nil {
			t.Error("failed to remove test accounts")
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r := &pb.LoginRequest{Code: "first-code", DeviceId: "device1", IdempotencyKey: "first-request"}
	const workers = 8
	var wg sync.WaitGroup
	var replies [workers]*pb.LoginResponse
	var errs [workers]error
	for i := range workers {
		wg.Add(1)
		go func() { defer wg.Done(); replies[i], errs[i] = s.Login(ctx, r) }()
	}
	wg.Wait()
	for i := range workers {
		if errs[i] != nil || !replies[i].GetIsNewUser() || !proto.Equal(replies[0], replies[i]) {
			t.Fatalf("concurrent retry %d failed: %v", i, errs[i])
		}
	}
	first := replies[0]
	if exchanges.Load() != 1 {
		t.Fatalf("code exchanged %d times", exchanges.Load())
	}
	anotherKey := &pb.LoginRequest{Code: r.Code, DeviceId: r.DeviceId, IdempotencyKey: "wrong-key"}
	if _, err := s.Login(ctx, anotherKey); status.Code(err) != codes.Unauthenticated {
		t.Fatal("replayed code with changed idempotency key accepted")
	}

	next := &pb.LoginRequest{Code: "fresh-code", DeviceId: r.DeviceId, IdempotencyKey: "another-request"}
	again, err := s.Login(ctx, next)
	if err != nil || again.IsNewUser || again.UserId != first.UserId || again.RefreshToken == first.RefreshToken {
		t.Fatal("fresh authorization did not reuse account")
	}
	rr := &pb.RefreshSessionRequest{RefreshToken: first.RefreshToken, DeviceId: r.DeviceId, IdempotencyKey: "refresh-1"}
	badDevice := &pb.RefreshSessionRequest{RefreshToken: first.RefreshToken, DeviceId: "other-device", IdempotencyKey: "refresh-1"}
	if _, err = s.RefreshSession(ctx, badDevice); status.Code(err) != codes.Unauthenticated {
		t.Fatal("wrong device accepted")
	}
	rotated, err := s.RefreshSession(ctx, rr)
	if err != nil || rotated.IsNewUser || rotated.RefreshToken == first.RefreshToken || rotated.AccessToken == first.AccessToken {
		t.Fatal("failed to rotate session")
	}
	retry, err := s.RefreshSession(ctx, rr)
	if err != nil || !proto.Equal(retry, rotated) {
		t.Fatal("rotation retry failed")
	}
	if _, err = s.Login(ctx, r); status.Code(err) != codes.Unauthenticated {
		t.Fatal("old code recovered rotated session")
	}
	oldToken := &pb.RefreshSessionRequest{RefreshToken: first.RefreshToken, DeviceId: r.DeviceId, IdempotencyKey: "different-key"}
	if _, err = s.RefreshSession(ctx, oldToken); status.Code(err) != codes.Unauthenticated {
		t.Fatal("rotated token accepted")
	}
	// 同一新身份的不同一次性验证码可能到达不同副本。
	for i, code := range []string{"pair-one", "pair-two"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replies[i], errs[i] = s.Login(ctx, &pb.LoginRequest{Code: code, IdempotencyKey: code})
		}()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || replies[0].UserId != replies[1].UserId ||
		replies[0].IsNewUser == replies[1].IsNewUser || replies[0].UserId == first.UserId {
		t.Fatalf("concurrent authorizations failed: %v / %v", errs[0], errs[1])
	}
	now = now.Add(retryWindow)
	if _, err = s.Login(ctx, next); status.Code(err) != codes.Unauthenticated {
		t.Fatal("login replay after deadline accepted")
	}
	if _, err = s.RefreshSession(ctx, rr); status.Code(err) != codes.Unauthenticated {
		t.Fatal("refresh replay after deadline accepted")
	}
	now = now.Add(sessionLifetime)
	expired := &pb.RefreshSessionRequest{RefreshToken: rotated.RefreshToken, DeviceId: r.DeviceId, IdempotencyKey: "expired"}
	if _, err = s.RefreshSession(ctx, expired); status.Code(err) != codes.Unauthenticated {
		t.Fatal("expired session accepted")
	}
	if _, err = s.Login(ctx, &pb.LoginRequest{Code: "invalid", IdempotencyKey: "test"}); status.Code(err) != codes.Unauthenticated {
		t.Fatal("invalid OAuth accepted")
	}
	var count int
	if err = db.QueryRow(`SELECT count(*) FROM account_sessions WHERE login_code_hash=?`, s.digest("wechat-code", s.appID, "invalid")).Scan(&count); err != nil || count != 0 {
		t.Fatal("invalid code persisted a session")
	}
}
