package main

import (
	"fmt"
	"os"
	"path/filepath"

	pb "github.com/tmc/vz-container/proto"
)

func writeGuestFile(req *pb.WriteFileRequest) error {
	if req.Flags != nil && req.Flags.CreateParentDirs {
		if err := os.MkdirAll(filepath.Dir(req.Path), 0755); err != nil {
			return fmt.Errorf("mkdir parent: %w", err)
		}
	}

	flag := os.O_WRONLY
	if req.Flags != nil && req.Flags.CreateIfMissing {
		flag |= os.O_CREATE
	}
	if req.Flags != nil && req.Flags.Append {
		flag |= os.O_APPEND
	}

	mode := os.FileMode(req.Mode)
	if mode == 0 {
		mode = 0644
	}

	f, err := os.OpenFile(req.Path, flag, mode)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer f.Close()

	if _, err := f.Write(req.Data); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}
