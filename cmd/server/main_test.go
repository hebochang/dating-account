package main

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/99xiangqin/dating-shared/api"
	"github.com/99xiangqin/dating-shared/config"
	"github.com/99xiangqin/dating-shared/dependencies"
	accountv1 "github.com/99xiangqin/dating-shared/gen/dating/account/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

func TestAllPublishedRoutesReachTheirHandlers(t *testing.T) {
	var routes []struct {
		Domain    string `json:"domain"`
		RPCMethod string `json:"rpcMethod"`
	}
	if err := json.Unmarshal(api.RoutesJSON, &routes); err != nil {
		t.Fatal(err)
	}
	const group = "account"
	server := grpc.NewServer()
	register(server, config.Config{}, &dependencies.Clients{})
	wantDomains := config.DomainsForRPC(group)
	if got := len(server.GetServiceInfo()); got != len(wantDomains) {
		t.Fatalf("%s has %d services, want %d", group, got, len(wantDomains))
	}
	listener := bufconn.Listen(1024 * 1024)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	connection, err := grpc.NewClient("passthrough:///"+group, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
		return listener.Dial()
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	for _, route := range routes {
		if config.RPCGroup(route.Domain) != group {
			continue
		}
		t.Run(route.RPCMethod, func(t *testing.T) {
			parts := strings.Split(strings.TrimPrefix(route.RPCMethod, "/"), "/")
			if len(parts) != 2 {
				t.Fatalf("invalid method %q", route.RPCMethod)
			}
			descriptor, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(parts[0]))
			if err != nil {
				t.Fatal(err)
			}
			service, ok := descriptor.(protoreflect.ServiceDescriptor)
			if !ok {
				t.Fatalf("%q is not a service", parts[0])
			}
			method := service.Methods().ByName(protoreflect.Name(parts[1]))
			if method == nil {
				t.Fatalf("method %q is missing", parts[1])
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			err = connection.Invoke(ctx, route.RPCMethod, dynamicpb.NewMessage(method.Input()), dynamicpb.NewMessage(method.Output()))
			want := codes.Unauthenticated
			if route.Domain == "account" && route.RPCMethod != accountv1.AccountService_GetGender_FullMethodName && route.RPCMethod != accountv1.AccountService_SetGender_FullMethodName {
				want = codes.InvalidArgument
			}
			if status.Code(err) != want {
				t.Fatalf("got %v, want %v", err, want)
			}
		})
	}
}
