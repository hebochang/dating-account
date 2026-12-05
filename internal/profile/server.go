package profile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	common "github.com/99xiangqin/dating-shared/gen/dating/common/v1"
	pb "github.com/99xiangqin/dating-shared/gen/dating/profile/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

var (
	userIDPattern    = regexp.MustCompile(`^[0-9a-f]{32}$`)
	editKeyPattern   = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
	avatarKeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_./-]{0,511}$`)
	unavailable      = status.Error(codes.Unavailable, "profile storage unavailable")
)

type Server struct {
	pb.UnimplementedProfileServiceServer
	DB *sql.DB
}

func AuthenticatedUserID(ctx context.Context) (string, error) {
	ids := metadata.ValueFromIncomingContext(ctx, "x-user-id")
	if len(ids) != 1 || ids[0] == "" {
		return "", status.Error(codes.Unauthenticated, "authenticated account required")
	}
	return ids[0], nil
}

func IsUserID(value string) bool {
	return userIDPattern.MatchString(value)
}

func (s *Server) GetProfile(ctx context.Context, r *pb.GetProfileRequest) (*pb.GetProfileResponse, error) {
	userID, err := AuthenticatedUserID(ctx)
	if err != nil {
		return nil, err
	}
	if target := r.GetUserId(); target != "" {
		if !IsUserID(target) {
			return nil, status.Error(codes.InvalidArgument, "invalid user ID")
		}
		userID = target
	}
	if s.DB == nil {
		return nil, unavailable
	}
	var document []byte
	var version uint64
	err = s.DB.QueryRowContext(ctx, "SELECT document, version FROM account_public_profiles WHERE user_id = ?", userID).Scan(&document, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "no public profile")
	}
	if err != nil {
		return nil, unavailable
	}
	return decodeProfile(document, version)
}

func (s *Server) UpdateProfile(ctx context.Context, r *pb.UpdateProfileRequest) (*pb.GetProfileResponse, error) {
	userID, err := AuthenticatedUserID(ctx)
	if err != nil {
		return nil, err
	}
	profile, err := normalize(r.GetProfile(), userID)
	if err != nil {
		return nil, err
	}
	key := r.GetIdempotencyKey()
	if !editKeyPattern.MatchString(key) {
		return nil, status.Error(codes.InvalidArgument, "invalid idempotency key")
	}
	if s.DB == nil {
		return nil, unavailable
	}
	request := &pb.UpdateProfileRequest{Profile: profile, ExpectedVersion: r.GetExpectedVersion()}
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(request)
	if err != nil {
		return nil, unavailable
	}
	digest := sha256.Sum256(wire)
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, unavailable
	}
	defer tx.Rollback()

	// Serialize edits and retries for this account, including its first profile.
	var lockedUserID string
	err = tx.QueryRowContext(ctx, "SELECT user_id FROM accounts WHERE user_id = ? FOR UPDATE", userID).Scan(&lockedUserID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.Unauthenticated, "account unavailable")
	}
	if err != nil {
		return nil, unavailable
	}
	var version uint64
	var document, previousDigest []byte
	err = tx.QueryRowContext(ctx, `SELECT request_digest, document, version FROM account_profile_edits
		WHERE user_id = ? AND idempotency_key = ?`, userID, key).Scan(&previousDigest, &document, &version)
	if err == nil {
		if !bytes.Equal(previousDigest, digest[:]) {
			return nil, status.Error(codes.AlreadyExists, "idempotency key already used")
		}
		return decodeProfile(document, version)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, unavailable
	}
	err = tx.QueryRowContext(ctx, "SELECT version FROM account_public_profiles WHERE user_id = ?", userID).Scan(&version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, unavailable
	}
	if expected := r.GetExpectedVersion(); expected != 0 && expected != version {
		return nil, status.Error(codes.Aborted, "profile has changed")
	}
	version++
	document, err = protojson.Marshal(profile)
	if err != nil {
		return nil, unavailable
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO account_public_profiles (user_id, city, age, document, version) VALUES (?, ?, ?, ?, ?) AS edited
		ON DUPLICATE KEY UPDATE city = edited.city, age = edited.age, document = edited.document, version = edited.version`,
		userID, profile.City, profile.Age, document, version)
	if err != nil {
		return nil, unavailable
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO account_profile_edits
		(user_id, idempotency_key, request_digest, document, version) VALUES (?, ?, ?, ?, ?)`,
		userID, key, digest[:], document, version)
	if err != nil {
		return nil, unavailable
	}
	if err := tx.Commit(); err != nil {
		return nil, unavailable
	}
	return &pb.GetProfileResponse{Profile: profile, Version: version}, nil
}

func normalize(input *common.PublicProfile, userID string) (*common.PublicProfile, error) {
	profile := &common.PublicProfile{
		UserId: userID, DisplayName: strings.TrimSpace(input.GetDisplayName()), Age: input.GetAge(),
		City: strings.TrimSpace(input.GetCity()), Occupation: strings.TrimSpace(input.GetOccupation()),
		Bio: strings.TrimSpace(input.GetBio()), AvatarObjectKey: strings.TrimSpace(input.GetAvatarObjectKey()),
	}
	if profile.DisplayName == "" || utf8.RuneCountInString(profile.DisplayName) > 50 ||
		(profile.Age != 0 && (profile.Age < 18 || profile.Age > 120)) ||
		utf8.RuneCountInString(profile.City) > 64 || utf8.RuneCountInString(profile.Occupation) > 64 ||
		utf8.RuneCountInString(profile.Bio) > 500 || len(input.GetInterests()) > 20 {
		return nil, status.Error(codes.InvalidArgument, "invalid public profile")
	}
	if key := profile.AvatarObjectKey; key != "" && (!avatarKeyPattern.MatchString(key) || strings.Contains("/"+key+"/", "/../")) {
		return nil, status.Error(codes.InvalidArgument, "invalid avatar key")
	}
	for _, value := range input.GetInterests() {
		value = strings.TrimSpace(value)
		if value == "" || utf8.RuneCountInString(value) > 32 {
			return nil, status.Error(codes.InvalidArgument, "invalid interest")
		}
		profile.Interests = append(profile.Interests, value)
	}
	return profile, nil
}

func decodeProfile(document []byte, version uint64) (*pb.GetProfileResponse, error) {
	profile := &common.PublicProfile{}
	if err := protojson.Unmarshal(document, profile); err != nil {
		return nil, unavailable
	}
	return &pb.GetProfileResponse{Profile: profile, Version: version}, nil
}
