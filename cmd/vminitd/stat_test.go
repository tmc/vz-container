//go:build linux

package main

import (
	"syscall"
	"testing"
)

func TestStatFromSys(t *testing.T) {
	st := &syscall.Stat_t{
		Dev:     1,
		Ino:     2,
		Mode:    0644,
		Nlink:   3,
		Uid:     4,
		Gid:     5,
		Rdev:    6,
		Size:    7,
		Blksize: 8,
		Blocks:  9,
		Atim:    syscall.Timespec{Sec: 10, Nsec: 11},
		Mtim:    syscall.Timespec{Sec: 12, Nsec: 13},
		Ctim:    syscall.Timespec{Sec: 14, Nsec: 15},
	}

	got := statFromSys(st)
	if got.Dev != 1 || got.Ino != 2 || got.Mode != 0644 || got.Nlink != 3 ||
		got.Uid != 4 || got.Gid != 5 || got.Rdev != 6 || got.Size != 7 ||
		got.Blksize != 8 || got.Blocks != 9 {
		t.Fatalf("statFromSys = %+v", got)
	}
	if got.Atime.GetSeconds() != 10 || got.Atime.GetNanos() != 11 {
		t.Fatalf("Atime = %v, want 10.11", got.Atime)
	}
	if got.Mtime.GetSeconds() != 12 || got.Mtime.GetNanos() != 13 {
		t.Fatalf("Mtime = %v, want 12.13", got.Mtime)
	}
	if got.Ctime.GetSeconds() != 14 || got.Ctime.GetNanos() != 15 {
		t.Fatalf("Ctime = %v, want 14.15", got.Ctime)
	}
}
