package profile

import (
	"context"

	pb "github.com/99xiangqin/dating-shared/gen/dating/profile/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Server 是资料域边界。业务处理器有意暂不实现。
type Server struct {
	pb.UnimplementedProfileServiceServer
}

func (*Server) GetProfile(context.Context, *pb.GetProfileRequest) (*pb.GetProfileResponse, error) {
	return nil, status.Error(codes.Unimplemented, "profile.GetProfile is not implemented")
}

func (*Server) UpdateProfile(context.Context, *pb.UpdateProfileRequest) (*pb.GetProfileResponse, error) {
	return nil, status.Error(codes.Unimplemented, "profile.UpdateProfile is not implemented")
}
