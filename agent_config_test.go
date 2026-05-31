package main

import (
	"context"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/tmc/vz-container/proto"
)

func TestAgentConfigureDnsSetsLocation(t *testing.T) {
	client := &configSandboxClient{}
	agent := &AgentClient{client: client}

	if err := agent.ConfigureDns(context.Background(), []string{"1.1.1.1"}, []string{"example.test"}); err != nil {
		t.Fatalf("ConfigureDns: %v", err)
	}
	if got := client.dns.GetLocation(); got != "/" {
		t.Fatalf("ConfigureDns location = %q, want /", got)
	}
	if got := client.dns.GetNameservers(); len(got) != 1 || got[0] != "1.1.1.1" {
		t.Fatalf("ConfigureDns nameservers = %v, want [1.1.1.1]", got)
	}
	if got := client.dns.GetSearchDomains(); len(got) != 1 || got[0] != "example.test" {
		t.Fatalf("ConfigureDns search = %v, want [example.test]", got)
	}
}

type configSandboxClient struct {
	pb.SandboxContextClient
	dns *pb.ConfigureDnsRequest
}

func (c *configSandboxClient) ConfigureDns(ctx context.Context, req *pb.ConfigureDnsRequest, opts ...grpc.CallOption) (*pb.ConfigureDnsResponse, error) {
	c.dns = req
	return &pb.ConfigureDnsResponse{}, nil
}
