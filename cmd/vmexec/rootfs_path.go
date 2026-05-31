package main

import "path/filepath"

func rootfsPath(bundlePath, rootPath string) string {
	if rootPath == "" {
		return filepath.Join(bundlePath, "rootfs")
	}
	if filepath.IsAbs(rootPath) {
		return rootPath
	}
	return filepath.Join(bundlePath, rootPath)
}
