package discovery

import (
	"context"

	pb "github.com/99xiangqin/dating-shared/gen/dating/discovery/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Server is the discovery domain boundary. Business handlers are intentionally unimplemented.
type Server struct {
	pb.UnimplementedDiscoveryServiceServer
}

func (*Server) ListCandidates(context.Context, *pb.ListCandidatesRequest) (*pb.ListCandidatesResponse, error) {
	return nil, status.Error(codes.Unimplemented, "discovery.ListCandidates is not implemented")
}
