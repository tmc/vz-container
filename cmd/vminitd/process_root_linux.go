//go:build linux

package main

import "golang.org/x/sys/unix"

func mountProcessRootfsImpl(source, target string) error {
	return unix.Mount(source, target, "", unix.MS_BIND|unix.MS_REC, "")
}
