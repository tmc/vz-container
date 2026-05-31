//go:build linux

package main

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

type parentNamespace struct {
	name string
	flag int
}

type openNamespace struct {
	parentNamespace
	file *os.File
}

var parentNamespaces = []parentNamespace{
	{name: "cgroup", flag: unix.CLONE_NEWCGROUP},
	{name: "ipc", flag: unix.CLONE_NEWIPC},
	{name: "mnt", flag: unix.CLONE_NEWNS},
	{name: "pid", flag: unix.CLONE_NEWPID},
	{name: "uts", flag: unix.CLONE_NEWUTS},
}

func joinParentNamespaces(parentPID int) error {
	files := make([]openNamespace, 0, len(parentNamespaces))
	for _, ns := range parentNamespaces {
		f, err := os.Open(fmt.Sprintf("/proc/%d/ns/%s", parentPID, ns.name))
		if err != nil {
			if os.IsNotExist(err) && ns.name == "cgroup" {
				continue
			}
			closeFiles(files)
			return fmt.Errorf("open parent namespace %s: %w", ns.name, err)
		}
		files = append(files, openNamespace{parentNamespace: ns, file: f})
	}
	defer closeFiles(files)

	for _, ns := range files {
		if ns.name == "mnt" {
			if err := unix.Unshare(unix.CLONE_FS); err != nil {
				return fmt.Errorf("unshare fs before parent mount namespace: %w", err)
			}
		}
		if err := unix.Setns(int(ns.file.Fd()), ns.flag); err != nil {
			return fmt.Errorf("setns parent namespace %s: %w", ns.name, err)
		}
	}
	return nil
}

func closeFiles(files []openNamespace) {
	for _, ns := range files {
		ns.file.Close()
	}
}
