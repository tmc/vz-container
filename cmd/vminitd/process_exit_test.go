package main

import (
	"errors"
	"syscall"
	"testing"
	"time"
)

func TestProcessExitStatusFromWaitErrSuccess(t *testing.T) {
	exitedAt := time.Unix(123, 456)
	status := processExitStatusFromWaitErr(nil, exitedAt)
	if status.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", status.ExitCode)
	}
	if !status.ExitedAt.Equal(exitedAt) {
		t.Fatalf("ExitedAt = %v, want %v", status.ExitedAt, exitedAt)
	}
}

func TestProcessExitStatusFromWaitStatus(t *testing.T) {
	exitedAt := time.Unix(123, 456)
	var waitStatus syscall.WaitStatus
	waitStatus = 7 << 8
	status := processExitStatusFromWaitStatus(waitStatus, exitedAt)
	if status.ExitCode != 7 {
		t.Fatalf("ExitCode = %d, want 7", status.ExitCode)
	}
	if !status.ExitedAt.Equal(exitedAt) {
		t.Fatalf("ExitedAt = %v, want %v", status.ExitedAt, exitedAt)
	}
}

func TestProcessExitStatusFromWaitErrUnknownError(t *testing.T) {
	exitedAt := time.Unix(123, 456)
	status := processExitStatusFromWaitErr(errors.New("wait failed"), exitedAt)
	if status.ExitCode != -1 {
		t.Fatalf("ExitCode = %d, want -1", status.ExitCode)
	}
	if !status.ExitedAt.Equal(exitedAt) {
		t.Fatalf("ExitedAt = %v, want %v", status.ExitedAt, exitedAt)
	}
}
