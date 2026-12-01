package account

import (
	"context"

	pb "github.com/99xiangqin/dating-shared/gen/dating/account/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Server is the account domain boundary. Business handlers are intentionally unimplemented.
type Server struct {
	pb.UnimplementedAccountServiceServer
}

func (*Server) SendCode(context.Context, *pb.SendCodeRequest) (*pb.SendCodeResponse, error) {
	return nil, status.Error(codes.Unimplemented, "account.SendCode is not implemented")
}

func (*Server) Login(context.Context, *pb.LoginRequest) (*pb.LoginResponse, error) {
	return nil, status.Error(codes.Unimplemented, "account.Login is not implemented")
}

func (*Server) RefreshSession(context.Context, *pb.RefreshSessionRequest) (*pb.LoginResponse, error) {
	return nil, status.Error(codes.Unimplemented, "account.RefreshSession is not implemented")
}
