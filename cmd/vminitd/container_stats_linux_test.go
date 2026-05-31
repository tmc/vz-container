//go:build linux

package main

import (
	"testing"

	pb "github.com/tmc/vz-container/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestContainerStatisticsUnknownContainer(t *testing.T) {
	server := NewSandboxServer(NewProcessSupervisor())
	_, err := server.ContainerStatistics(t.Context(), &pb.ContainerStatisticsRequest{
		ContainerIds: []string{"missing"},
	})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("ContainerStatistics unknown container error = %v, want NotFound", err)
	}
	if got, want := status.Convert(err).Message(), "container missing not found"; got != want {
		t.Fatalf("error message = %q, want %q", got, want)
	}
}
