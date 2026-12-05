package account

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/99xiangqin/dating-shared/config"
	pb "github.com/99xiangqin/dating-shared/gen/dating/account/v1"
	_ "github.com/go-sql-driver/mysql"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestMySQLAccountGenderSetOnce(t *testing.T) {
	dsn := os.Getenv("ACCOUNT_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set ACCOUNT_TEST_MYSQL_DSN with migration 000006 applied")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	actor := func() context.Context {
		t.Helper()
		var raw [16]byte
		rand.Read(raw[:])
		id := hex.EncodeToString(raw[:])
		if _, err := db.ExecContext(ctx, "INSERT INTO accounts (user_id) VALUES (?)", id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DELETE FROM accounts WHERE user_id = ?", id); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		})
		return metadata.NewIncomingContext(ctx, metadata.Pairs("x-user-id", id))
	}
	first, second := actor(), actor()
	s := NewServer(db, config.Auth{})
	if response, err := s.GetGender(first, &pb.GetGenderRequest{}); err != nil || response.GetGender() != "" {
		t.Fatalf("new account gender: %v, %v", response, err)
	}
	if _, err := s.SetGender(first, &pb.SetGenderRequest{Gender: "male"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid gender: %v", err)
	}
	var group sync.WaitGroup
	var errs [2]error
	for i, gender := range []string{"男", "女"} {
		group.Go(func() {
			_, errs[i] = s.SetGender(first, &pb.SetGenderRequest{Gender: gender})
		})
	}
	group.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("expected one successful first write, got %v", errs)
	}
	winner, loser := "男", "女"
	if errs[0] != nil {
		winner, loser = loser, winner
	}
	for _, err := range errs {
		if err != nil && status.Code(err) != codes.AlreadyExists {
			t.Fatalf("concurrent write: %v", err)
		}
	}
	if response, err := s.SetGender(first, &pb.SetGenderRequest{Gender: winner}); err != nil || response.GetGender() != winner {
		t.Fatalf("retry: %v, %v", response, err)
	}
	if _, err := s.SetGender(first, &pb.SetGenderRequest{Gender: loser}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("attempt to change gender: %v", err)
	}
	if response, err := s.GetGender(second, &pb.GetGenderRequest{}); err != nil || response.GetGender() != "" {
		t.Fatalf("other account: %v, %v", response, err)
	}
}
