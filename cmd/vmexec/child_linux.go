//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
)

const (
	vmexecAckPID     = "AckPid"
	vmexecAckConsole = "AckConsole"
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
	cmd.ExtraFiles = append(files, extraFiles...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: cloneFlags,
	}
	if err := cmd.Start(); err != nil {
		closeFiles()
		return fmt.Errorf("start child: %w", err)
	}
	if err := writeChildPID(files[0], cmd.Process.Pid); err != nil {
		closeFiles()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	closeFiles()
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

func writeChildPID(w io.Writer, pid int) error {
	if pid <= 0 || pid > 1<<31-1 {
		return fmt.Errorf("invalid child pid %d", pid)
	}
	var buf [4]byte
	binary.NativeEndian.PutUint32(buf[:], uint32(pid))
	if _, err := w.Write(buf[:]); err != nil {
		return fmt.Errorf("write child pid: %w", err)
	}
	return nil
}

func waitForPIDAck() error {
	return readPIDAck(fdReader(4))
}

func readPIDAck(r io.Reader) error {
	buf := make([]byte, len(vmexecAckPID))
	if _, err := io.ReadFull(r, buf); err != nil {
		return fmt.Errorf("read pid ack: %w", err)
	}
	if string(buf) != vmexecAckPID {
		return fmt.Errorf("invalid pid ack %q", string(buf))
	}
	return nil
}

type fdReader int

func (fd fdReader) Read(p []byte) (int, error) {
	return syscall.Read(int(fd), p)
}

type fdWriter int

func (fd fdWriter) Write(p []byte) (int, error) {
	return syscall.Write(int(fd), p)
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
