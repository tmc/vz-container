//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func runChildAndExit(cloneFlags uintptr, args ...string) error {
	return runChildAndExitWithFiles(cloneFlags, nil, args...)
}

func runChildAndExitWithFiles(cloneFlags uintptr, extraFiles []*os.File, args ...string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing child command")
	}
	cmd := exec.Command(os.Args[0], args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	files, closeFiles := inheritedProtocolFiles()
	defer closeFiles()
	cmd.ExtraFiles = append(files, extraFiles...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: cloneFlags,
		Setpgid:    true,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start child: %w", err)
	}
	if err := writeChildPID(cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	err := cmd.Wait()
	os.Exit(waitExitCode(err))
	return nil
}

func inheritedProtocolFiles() ([]*os.File, func()) {
	files := []*os.File{
		os.NewFile(3, "sync"),
		os.NewFile(4, "ack"),
		os.NewFile(5, "error"),
	}
	return files, func() {
		for _, f := range files {
			if f != nil {
				f.Close()
			}
		}
	}
}

func writeChildPID(pid int) error {
	f := os.NewFile(6, "pid")
	if f == nil {
		return nil
	}
	defer f.Close()
	if _, err := fmt.Fprintf(f, "%d\n", pid); err != nil {
		return fmt.Errorf("write child pid: %w", err)
	}
	return nil
}

func waitExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}
