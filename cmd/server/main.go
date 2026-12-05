package main

import (
	"github.com/99xiangqin/dating-account/internal/account"
	"github.com/99xiangqin/dating-account/internal/discovery"
	"github.com/99xiangqin/dating-account/internal/profile"
	"github.com/99xiangqin/dating-shared/config"
	"github.com/99xiangqin/dating-shared/dependencies"
	accountv1 "github.com/99xiangqin/dating-shared/gen/dating/account/v1"
	discoveryv1 "github.com/99xiangqin/dating-shared/gen/dating/discovery/v1"
	profilev1 "github.com/99xiangqin/dating-shared/gen/dating/profile/v1"
	"github.com/99xiangqin/dating-shared/service"
	"google.golang.org/grpc"
)

func main() {
	service.RunRPCWithClients("account", register)
}

func register(server *grpc.Server, c config.Config, clients *dependencies.Clients) {
	accountv1.RegisterAccountServiceServer(server, account.NewServer(clients.DB, c.Auth))
	profilev1.RegisterProfileServiceServer(server, &profile.Server{DB: clients.DB})
	discoveryv1.RegisterDiscoveryServiceServer(server, &discovery.Server{DB: clients.DB})
}
