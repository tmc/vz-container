//go:build linux

package main

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func setupNamespaces(namespaces []OCINamespace) error {
	flags := 0
	if len(namespaces) == 0 {
		flags = unix.CLONE_NEWNS | unix.CLONE_NEWUTS
	} else {
		for _, ns := range namespaces {
			flag, ok := namespaceFlag(ns.Type)
			if !ok {
				continue
			}
			if flag == unix.CLONE_NEWPID {
				continue
			}
			if ns.Path != "" {
				if err := enterNamespace(ns.Path, flag); err != nil {
					return err
				}
				continue
			}
			flags |= flag
		}
	}
	if flags == 0 {
		return nil
	}
	if err := unix.Unshare(flags); err != nil {
		return fmt.Errorf("unshare namespaces: %w", err)
	}
	return nil
}

func namespaceFlag(name string) (int, bool) {
	switch name {
	case "cgroup":
		return unix.CLONE_NEWCGROUP, true
	case "ipc":
		return unix.CLONE_NEWIPC, true
	case "mount":
		return unix.CLONE_NEWNS, true
	case "pid":
		return unix.CLONE_NEWPID, true
	case "uts":
		return unix.CLONE_NEWUTS, true
	default:
		return 0, false
	}
}

func enterNamespace(path string, flag int) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open namespace %s: %w", path, err)
	}
	defer f.Close()
	if err := unix.Setns(int(f.Fd()), flag); err != nil {
		return fmt.Errorf("setns %s: %w", path, err)
	}
	return nil
}
