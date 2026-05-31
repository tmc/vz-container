package main

import (
	"fmt"
	"os"
)

const defaultProcessRootfs = "/rootfs"

var mountProcessRootfs = mountProcessRootfsImpl

func processRootfsPath(rootPath string) string {
	if rootPath == "" {
		return defaultProcessRootfs
	}
	return rootPath
}

func processDefaultsRootfsPath(rootPath string) string {
	return processDefaultsRootfsPathFrom(rootPath, defaultProcessRootfs)
}

func processDefaultsRootfsPathFrom(rootPath, mountedRoot string) string {
	if rootPath == "" || rootPath == defaultProcessRootfs {
		return processRootfsPath(rootPath)
	}
	if _, err := os.Stat(rootPath); err == nil {
		return rootPath
	}
	if _, err := os.Stat(mountedRoot); err == nil {
		return mountedRoot
	}
	return rootPath
}

func ensureProcessRootfsPath(rootPath string) error {
	rootPath = processRootfsPath(rootPath)
	if rootPath == defaultProcessRootfs {
		return nil
	}
	if info, err := os.Lstat(rootPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(rootPath); err != nil {
				return fmt.Errorf("remove rootfs symlink: %w", err)
			}
		} else if !info.IsDir() {
			return fmt.Errorf("rootfs path is not a directory: %s", rootPath)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat rootfs path: %w", err)
	}
	if err := os.MkdirAll(rootPath, 0755); err != nil {
		return fmt.Errorf("mkdir rootfs path: %w", err)
	}
	if err := mountProcessRootfs(defaultProcessRootfs, rootPath); err != nil {
		return fmt.Errorf("mount rootfs path: %w", err)
	}
	return nil
}
