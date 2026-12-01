package profile

import (
	"context"

	pb "github.com/99xiangqin/dating-shared/gen/dating/profile/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Server is the profile domain boundary. Business handlers are intentionally unimplemented.
type Server struct {
	pb.UnimplementedProfileServiceServer
}

func (*Server) GetProfile(context.Context, *pb.GetProfileRequest) (*pb.GetProfileResponse, error) {
	return nil, status.Error(codes.Unimplemented, "profile.GetProfile is not implemented")
}

func (*Server) UpdateProfile(context.Context, *pb.UpdateProfileRequest) (*pb.GetProfileResponse, error) {
	return nil, status.Error(codes.Unimplemented, "profile.UpdateProfile is not implemented")
}
