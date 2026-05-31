package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/tmc/vz-container/proto"
)

func TestAgentStatReturnsMetadata(t *testing.T) {
	want := &pb.Stat{Mode: 0644, Size: 12}
	client := &statSandboxClient{resp: &pb.StatResponse{Stat: want}}
	agent := &AgentClient{client: client}

	got, err := agent.Stat(context.Background(), "/tmp/file")
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if got != want {
		t.Fatalf("Stat returned %p, want %p", got, want)
	}
	if client.req.GetPath() != "/tmp/file" {
		t.Fatalf("Stat path = %q, want /tmp/file", client.req.GetPath())
	}
}

func TestAgentStatReturnsGuestError(t *testing.T) {
	agent := &AgentClient{client: &statSandboxClient{resp: &pb.StatResponse{Error: "no such file"}}}
	_, err := agent.Stat(context.Background(), "/missing")
	if err == nil {
		t.Fatalf("Stat succeeded")
	}
	if !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("Stat error = %v, want no such file", err)
	}
}

func TestAgentStatReturnsRPCError(t *testing.T) {
	want := errors.New("rpc failed")
	agent := &AgentClient{client: &statSandboxClient{err: want}}
	_, err := agent.Stat(context.Background(), "/tmp/file")
	if !errors.Is(err, want) {
		t.Fatalf("Stat error = %v, want %v", err, want)
	}
}

type statSandboxClient struct {
	pb.SandboxContextClient
	req  *pb.StatRequest
	resp *pb.StatResponse
	err  error
}

func (c *statSandboxClient) Stat(ctx context.Context, req *pb.StatRequest, opts ...grpc.CallOption) (*pb.StatResponse, error) {
	c.req = req
	return c.resp, c.err
}
