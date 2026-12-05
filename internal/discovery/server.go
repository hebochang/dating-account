package discovery

import (
	"context"
	"database/sql"
	"strings"
	"unicode/utf8"

	"github.com/99xiangqin/dating-account/internal/profile"
	common "github.com/99xiangqin/dating-shared/gen/dating/common/v1"
	pb "github.com/99xiangqin/dating-shared/gen/dating/discovery/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

var unavailable = status.Error(codes.Unavailable, "discovery storage unavailable")

type Server struct {
	pb.UnimplementedDiscoveryServiceServer
	DB *sql.DB
}

func (s *Server) ListCandidates(ctx context.Context, r *pb.ListCandidatesRequest) (*pb.ListCandidatesResponse, error) {
	userID, err := profile.AuthenticatedUserID(ctx)
	if err != nil {
		return nil, err
	}
	cursor, city := r.GetCursor(), strings.TrimSpace(r.GetCity())
	minimumAge, maximumAge := r.GetMinimumAge(), r.GetMaximumAge()
	if (cursor != "" && !profile.IsUserID(cursor)) || utf8.RuneCountInString(city) > 64 ||
		minimumAge > 120 || maximumAge > 120 || (maximumAge != 0 && minimumAge > maximumAge) {
		return nil, status.Error(codes.InvalidArgument, "invalid candidate filters")
	}
	if s.DB == nil {
		return nil, unavailable
	}
	limit := min(r.GetLimit(), 50)
	if limit == 0 {
		limit = 20
	}
	query := "SELECT document FROM account_public_profiles WHERE user_id > ? AND user_id <> ?"
	params := []any{cursor, userID}
	if city != "" {
		query += " AND city = ?"
		params = append(params, city)
	}
	if minimumAge > 0 {
		query += " AND age >= ?"
		params = append(params, minimumAge)
	}
	if maximumAge > 0 {
		query += " AND age BETWEEN 1 AND ?"
		params = append(params, maximumAge)
	}
	query += " ORDER BY user_id LIMIT ?"
	rows, err := s.DB.QueryContext(ctx, query, append(params, limit+1)...)
	if err != nil {
		return nil, unavailable
	}
	defer rows.Close()

	result := &pb.ListCandidatesResponse{}
	for rows.Next() {
		if len(result.Candidates) == int(limit) {
			result.NextCursor = result.Candidates[len(result.Candidates)-1].UserId
			break
		}
		var document []byte
		candidate := &common.PublicProfile{}
		if err := rows.Scan(&document); err != nil {
			return nil, unavailable
		}
		if err := protojson.Unmarshal(document, candidate); err != nil {
			return nil, unavailable
		}
		result.Candidates = append(result.Candidates, candidate)
	}
	if rows.Err() != nil {
		return nil, unavailable
	}
	return result, nil
}
