package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/tmc/vz-container/proto"
)

type syncOnlySandboxServer struct {
	pb.UnimplementedSandboxContextServer
}

func (syncOnlySandboxServer) Sync(context.Context, *pb.SyncRequest) (*pb.SyncResponse, error) {
	return &pb.SyncResponse{}, nil
}

func serveUnixGRPC(t *testing.T, register func(*grpc.Server), path string) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	s := grpc.NewServer()
	register(s)
	go func() {
		_ = s.Serve(l)
	}()
	t.Cleanup(func() {
		s.Stop()
		_ = l.Close()
	})
}

func newAgentSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "vzc-agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "agent.sock")
}

func TestDialAgentSocketRequiresSandboxContext(t *testing.T) {
	path := newAgentSocketPath(t)
	serveUnixGRPC(t, func(*grpc.Server) {}, path)

	agent, err := DialAgentSocket(context.Background(), path)
	if err == nil {
		agent.Close()
		t.Fatalf("DialAgentSocket succeeded for gRPC server without SandboxContext")
	}
}

func TestDialAgentSocketProbesSandboxContext(t *testing.T) {
	path := newAgentSocketPath(t)
	serveUnixGRPC(t, func(s *grpc.Server) {
		pb.RegisterSandboxContextServer(s, syncOnlySandboxServer{})
	}, path)

	agent, err := DialAgentSocket(context.Background(), path)
	if err != nil {
		t.Fatalf("DialAgentSocket: %v", err)
	}
	if err := agent.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
