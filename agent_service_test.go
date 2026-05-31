package main

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/tmc/vz-container/proto"
)

func TestAgentClientUsesSandboxContextService(t *testing.T) {
	if got, want := pb.SandboxContext_ServiceDesc.ServiceName, "com.apple.containerization.sandbox.v3.SandboxContext"; got != want {
		t.Fatalf("service name = %q, want %q", got, want)
	}

	conn := new(recordingClientConn)
	agent := &AgentClient{client: pb.NewSandboxContextClient(conn)}
	if err := agent.Sync(context.Background()); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if got, want := conn.method, pb.SandboxContext_Sync_FullMethodName; got != want {
		t.Fatalf("Sync method = %q, want %q", got, want)
	}
	if !strings.HasPrefix(conn.method, "/"+pb.SandboxContext_ServiceDesc.ServiceName+"/") {
		t.Fatalf("method %q does not use service %q", conn.method, pb.SandboxContext_ServiceDesc.ServiceName)
	}
}

type recordingClientConn struct {
	method string
}

func (c *recordingClientConn) Invoke(ctx context.Context, method string, args, reply interface{}, opts ...grpc.CallOption) error {
	c.method = method
	return nil
}

func (c *recordingClientConn) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	c.method = method
	return nil, nil
}
