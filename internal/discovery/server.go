package discovery

import (
	"context"

	pb "github.com/99xiangqin/dating-shared/gen/dating/discovery/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Server 是发现域边界。业务处理器有意暂不实现。
type Server struct {
	pb.UnimplementedDiscoveryServiceServer
}

func (*Server) ListCandidates(context.Context, *pb.ListCandidatesRequest) (*pb.ListCandidatesResponse, error) {
	return nil, status.Error(codes.Unimplemented, "discovery.ListCandidates is not implemented")
}
