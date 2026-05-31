//go:build linux

package main

import (
	"fmt"
	"os"
	"path/filepath"

	pb "github.com/tmc/vz-container/proto"
)

const binfmtPath = "/proc/sys/fs/binfmt_misc"

func binfmtRegisterPath(path string) string {
	return filepath.Join(path, "register")
}

func binfmtMounted(path string) bool {
	_, err := os.Stat(binfmtRegisterPath(path))
	return err == nil
}

func binfmtEntry(req *pb.SetupEmulatorRequest) string {
	return fmt.Sprintf(":%s:%s:%s:%s:%s:%s:%s",
		req.Name,
		req.Type,
		req.Offset,
		req.Magic,
		req.Mask,
		req.BinaryPath,
		req.Flags,
	)
}

func registerBinfmt(path string, req *pb.SetupEmulatorRequest) error {
	f, err := os.OpenFile(binfmtRegisterPath(path), os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("open binfmt_misc register: %w", err)
	}
	defer f.Close()

	if _, err := f.WriteString(binfmtEntry(req)); err != nil {
		return fmt.Errorf("register binfmt_misc: %w", err)
	}
	return nil
}
