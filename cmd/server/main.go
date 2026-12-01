package main

import (
	"github.com/99xiangqin/dating-account/internal/account"
	"github.com/99xiangqin/dating-account/internal/discovery"
	"github.com/99xiangqin/dating-account/internal/profile"
	accountv1 "github.com/99xiangqin/dating-shared/gen/dating/account/v1"
	discoveryv1 "github.com/99xiangqin/dating-shared/gen/dating/discovery/v1"
	profilev1 "github.com/99xiangqin/dating-shared/gen/dating/profile/v1"
	"github.com/99xiangqin/dating-shared/service"
	"google.golang.org/grpc"
)

func main() {
	service.RunRPC("account", register)
}

func register(server *grpc.Server) {
	accountv1.RegisterAccountServiceServer(server, &account.Server{})
	profilev1.RegisterProfileServiceServer(server, &profile.Server{})
	discoveryv1.RegisterDiscoveryServiceServer(server, &discovery.Server{})
}
