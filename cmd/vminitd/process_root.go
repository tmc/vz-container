package main

const defaultProcessRootfs = "/rootfs"

func processRootfsPath(rootPath string) string {
	if rootPath == "" {
		return defaultProcessRootfs
	}
	return rootPath
}
