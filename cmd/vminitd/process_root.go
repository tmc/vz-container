package main

import (
	"fmt"
	"os"
	"path/filepath"
)

const defaultProcessRootfs = "/rootfs"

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
	if _, err := os.Lstat(rootPath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat rootfs path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(rootPath), 0755); err != nil {
		return fmt.Errorf("mkdir rootfs parent: %w", err)
	}
	if err := os.Symlink(defaultProcessRootfs, rootPath); err != nil && !os.IsExist(err) {
		return fmt.Errorf("link rootfs path: %w", err)
	}
	return nil
}
