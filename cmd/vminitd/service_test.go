//go:build linux

package main

import (
	"testing"

	pb "github.com/tmc/vz-container/proto"
	"google.golang.org/grpc"
)

func TestVminitdRegistersSandboxContextService(t *testing.T) {
	server := grpc.NewServer()
	pb.RegisterSandboxContextServer(server, NewSandboxServer(NewProcessSupervisor()))

	services := server.GetServiceInfo()
	info, ok := services[pb.SandboxContext_ServiceDesc.ServiceName]
	if !ok {
		t.Fatalf("registered services = %v, missing %q", serviceNames(services), pb.SandboxContext_ServiceDesc.ServiceName)
	}
	if got, want := len(info.Methods), len(pb.SandboxContext_ServiceDesc.Methods)+len(pb.SandboxContext_ServiceDesc.Streams); got != want {
		t.Fatalf("registered method count = %d, want %d", got, want)
	}
}

func serviceNames(services map[string]grpc.ServiceInfo) []string {
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	return names
}
