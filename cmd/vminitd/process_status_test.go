//go:build linux

package main

import (
	"fmt"
	"syscall"
	"testing"

	pb "github.com/tmc/vz-container/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestProcessLifecycleStatusCodes(t *testing.T) {
	containerID := "ctr"
	server := NewSandboxServer(NewProcessSupervisor())

	_, err := server.DeleteProcess(t.Context(), &pb.DeleteProcessRequest{
		Id:          containerID,
		ContainerID: &containerID,
	})
	if code := status.Code(err); code != codes.NotFound {
		t.Fatalf("DeleteProcess missing container code = %v, want %v", code, codes.NotFound)
	}

	if _, err := server.CreateProcess(t.Context(), &pb.CreateProcessRequest{
		Id:          containerID,
		ContainerID: &containerID,
	}); err != nil {
		t.Fatalf("CreateProcess: %v", err)
	}
	_, err = server.CreateProcess(t.Context(), &pb.CreateProcessRequest{
		Id:          containerID,
		ContainerID: &containerID,
	})
	if code := status.Code(err); code != codes.AlreadyExists {
		t.Fatalf("CreateProcess duplicate code = %v, want %v", code, codes.AlreadyExists)
	}

	_, err = server.StartProcess(t.Context(), &pb.StartProcessRequest{
		Id:          "missing",
		ContainerID: &containerID,
	})
	if code := status.Code(err); code != codes.FailedPrecondition {
		t.Fatalf("StartProcess missing exec code = %v, want %v", code, codes.FailedPrecondition)
	}

	_, err = server.ResizeProcess(t.Context(), &pb.ResizeProcessRequest{
		Id:          containerID,
		ContainerID: &containerID,
	})
	if code := status.Code(err); code != codes.Unimplemented {
		t.Fatalf("ResizeProcess non-terminal code = %v, want %v", code, codes.Unimplemented)
	}
}

func TestKillProcessExitedNoop(t *testing.T) {
	supervisor := NewProcessSupervisor()
	proc := &ManagedProcess{
		ID:          "ctr",
		ContainerID: "ctr",
		pid:         999999,
		exited:      true,
	}
	if err := supervisor.AddProcess(proc); err != nil {
		t.Fatal(err)
	}
	if _, err := supervisor.KillProcess("ctr", "ctr", syscall.SIGTERM); err != nil {
		t.Fatalf("KillProcess exited process: %v", err)
	}
}

func TestCreateProcessRejectsFullOCIInitIDMismatch(t *testing.T) {
	containerID := "ctr"
	root := t.TempDir()
	config := []byte(fmt.Sprintf(`{
		"root": {"path": %q},
		"process": {"args": ["/bin/sh"]}
	}`, root))

	_, err := NewSandboxServer(NewProcessSupervisor()).CreateProcess(t.Context(), &pb.CreateProcessRequest{
		Id:            "exec",
		ContainerID:   &containerID,
		Configuration: config,
	})
	if code := status.Code(err); code != codes.InvalidArgument {
		t.Fatalf("CreateProcess full OCI init mismatch code = %v, want %v", code, codes.InvalidArgument)
	}
}
