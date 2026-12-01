package account

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/99xiangqin/dating-shared/auth"
	pb "github.com/99xiangqin/dating-shared/gen/dating/account/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestExchangeRequiresValidatedOpenID(t *testing.T) {
	for _, tt := range []struct {
		name, data string
		want       codes.Code
	}{
		{"valid", `{"openid":"verified-id","access_token":"provider-token"}`, codes.OK},
		{"used", `{"errcode":40163,"errmsg":"provider-sensitive-error"}`, codes.Unauthenticated},
		{"invalid", `{"errcode":40029,"openid":"ignore-this"}`, codes.Unauthenticated},
		{"misconfigured", `{"errcode":40125,"errmsg":"provider-sensitive-error"}`, codes.Unavailable},
		{"incomplete", `{"openid":"invalid-without-provider-token"}`, codes.Unavailable},
		{"malformed", `{"openid":`, codes.Unavailable},
		{"oversized", strings.Repeat(" ", 17<<10), codes.Unavailable},
		{"transport-error", "", codes.Unavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
				q := r.URL.Query()
				if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.Host != "api.weixin.qq.com" || r.URL.Path != "/sns/oauth2/access_token" || q.Get("grant_type") != "authorization_code" || q.Get("appid") != "app" || q.Get("secret") != "private" || q.Get("code") != "private-code" {
					t.Fatal("unexpected provider request")
				}
				if tt.data == "" {
					return nil, errors.New("provider-sensitive-error")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tt.data)), Header: make(http.Header)}, nil
			})}
			id, err := exchangeCode(context.Background(), client, "app", "private", "private-code")
			if status.Code(err) != tt.want {
				t.Fatalf("error code %v, want %v", status.Code(err), tt.want)
			}
			if tt.want == codes.OK && id != "verified-id" {
				t.Fatal("verified ID missing")
			}
			if err != nil && (id != "" || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "provider-sensitive-error")) {
				t.Fatal("provider data exposed")
			}
		})
	}
}

func TestValidationPrecedesConfigurationChecks(t *testing.T) {
	s := &Server{}
	ctx := context.Background()
	for _, r := range []*pb.LoginRequest{nil, {Code: "valid", IdempotencyKey: "key", ChallengeId: "sms"}, {Code: "valid", IdempotencyKey: "bad key"}} {
		if _, err := s.Login(ctx, r); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid login returned %v", err)
		}
	}
	if _, err := s.Login(ctx, &pb.LoginRequest{Code: "valid", IdempotencyKey: "key"}); status.Code(err) != codes.Unavailable {
		t.Fatalf("unconfigured login returned %v", err)
	}
	if _, err := s.RefreshSession(ctx, &pb.RefreshSessionRequest{RefreshToken: "malformed", IdempotencyKey: "key"}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("malformed credential returned %v", err)
	}
}

func TestIssuedAccessTokenMatchesGateway(t *testing.T) {
	now := time.Now().Unix()
	s := &Server{key: []byte(strings.Repeat("k", 32)), issuer: "99xiangqin", audience: "dating-app"}
	session := sessionState{id: make([]byte, 16), user: "user-42", generation: 1, issued: now, expires: now + 1800, newUser: true}
	resp, err := s.response(session)
	if err != nil {
		t.Fatal(err)
	}
	verifier := auth.Verifier{Secret: s.key, Issuer: s.issuer, Audience: s.audience}
	claims, err := verifier.Verify(resp.AccessToken)
	if err != nil || claims.Subject != "user-42" || claims.Role != "user" || resp.GetExpiresAt().AsTime().Unix() != session.expires {
		t.Fatal("issued access token incompatible with verifier")
	}
	if resp.RefreshToken == resp.AccessToken || !resp.IsNewUser || len(resp.RefreshToken) != 66 {
		t.Fatal("incorrect local session credentials")
	}
	session.generation++
	if resp.RefreshToken == s.refreshToken(session) {
		t.Fatal("rotation reused refresh credential")
	}
}
