package account

import (
	"context"
	"database/sql"
	"errors"
	"regexp"

	pb "github.com/99xiangqin/dating-shared/gen/dating/account/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

var accountID = regexp.MustCompile("^[0-9a-f]{32}$")
var genderUnavailable = status.Error(codes.Unavailable, "account gender temporarily unavailable")

func accountActor(ctx context.Context) (string, error) {
	users := metadata.ValueFromIncomingContext(ctx, "x-user-id")
	if len(users) != 1 || !accountID.MatchString(users[0]) {
		return "", status.Error(codes.Unauthenticated, "authenticated user required")
	}
	return users[0], nil
}

func (s *Server) GetGender(ctx context.Context, _ *pb.GetGenderRequest) (*pb.GenderResponse, error) {
	actor, err := accountActor(ctx)
	if err != nil {
		return nil, err
	}
	return s.getGender(ctx, actor)
}

func (s *Server) SetGender(ctx context.Context, request *pb.SetGenderRequest) (*pb.GenderResponse, error) {
	actor, err := accountActor(ctx)
	if err != nil {
		return nil, err
	}
	var value int
	switch request.GetGender() {
	case "男":
		value = 1
	case "女":
		value = 2
	default:
		return nil, status.Error(codes.InvalidArgument, "invalid account gender")
	}
	if s.db == nil {
		return nil, genderUnavailable
	}
	// The primary key arbitrates concurrent first writes. Once inserted, the
	// record stays unchanged, so each retry can compare against the winner.
	_, err = s.db.ExecContext(ctx, `INSERT INTO account_genders (user_id, gender)
		SELECT a.user_id, ? FROM accounts a WHERE a.user_id = ?
		ON DUPLICATE KEY UPDATE account_genders.user_id = account_genders.user_id`, value, actor)
	if err != nil {
		return nil, genderUnavailable
	}
	current, err := s.getGender(ctx, actor)
	if err != nil {
		return nil, err
	}
	if current.GetGender() != request.GetGender() {
		return nil, status.Error(codes.AlreadyExists, "account gender already set")
	}
	return current, nil
}

func (s *Server) getGender(ctx context.Context, actor string) (*pb.GenderResponse, error) {
	if s.db == nil {
		return nil, genderUnavailable
	}
	var value sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT g.gender
		FROM accounts a LEFT JOIN account_genders g ON g.user_id = a.user_id WHERE a.user_id = ?`, actor).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, invalidCredential
	}
	if err != nil {
		return nil, genderUnavailable
	}
	if !value.Valid {
		return &pb.GenderResponse{}, nil
	}
	switch value.Int64 {
	case 1:
		return &pb.GenderResponse{Gender: "男"}, nil
	case 2:
		return &pb.GenderResponse{Gender: "女"}, nil
	default:
		return nil, genderUnavailable
	}
}
