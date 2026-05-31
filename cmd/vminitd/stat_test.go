//go:build linux

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	pb "github.com/tmc/vz-container/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

func TestSandboxStatFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "link")
	if err := os.WriteFile(target, []byte("target data"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", link); err != nil {
		t.Fatal(err)
	}

	resp, err := NewSandboxServer(nil).Stat(t.Context(), &pb.StatRequest{Path: link})
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if resp.GetError() != "" {
		t.Fatalf("Stat error = %q", resp.GetError())
	}
	if got := resp.GetStat().GetMode() & syscall.S_IFMT; got != syscall.S_IFREG {
		t.Fatalf("Stat mode type = %#o, want regular file", got)
	}
	if got := resp.GetStat().GetSize(); got != int64(len("target data")) {
		t.Fatalf("Stat size = %d, want %d", got, len("target data"))
	}
}

func TestSandboxStatMissingPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing")
	resp, err := NewSandboxServer(nil).Stat(t.Context(), &pb.StatRequest{Path: path})
	if err == nil {
		t.Fatalf("Stat returned response %#v, want error", resp)
	}
	if got := status.Code(err); got != codes.NotFound {
		t.Fatalf("Stat error code = %v, want %v", got, codes.NotFound)
	}
}
