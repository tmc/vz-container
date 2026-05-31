package main

import (
	"os/exec"
	"time"
)

type processExitStatus struct {
	ExitCode int
	ExitedAt time.Time
}

func processExitStatusFromWaitErr(waitErr error, exitedAt time.Time) processExitStatus {
	status := processExitStatus{ExitedAt: exitedAt}
	if waitErr == nil {
		return status
	}
	if exitErr, ok := waitErr.(*exec.ExitError); ok {
		status.ExitCode = exitErr.ExitCode()
		return status
	}
	status.ExitCode = -1
	return status
}
