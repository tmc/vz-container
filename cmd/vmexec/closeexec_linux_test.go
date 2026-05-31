//go:build linux

package main

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestApplyCloseExecOnFDs(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	for _, f := range []*os.File{r, w} {
		if _, err := unix.FcntlInt(f.Fd(), unix.F_SETFD, 0); err != nil {
			t.Fatalf("clear close-on-exec: %v", err)
		}
	}

	if err := applyCloseExecOnFDs(); err != nil {
		t.Fatal(err)
	}

	for _, f := range []*os.File{r, w} {
		flags, err := unix.FcntlInt(f.Fd(), unix.F_GETFD, 0)
		if err != nil {
			t.Fatalf("get fd flags: %v", err)
		}
		if flags&unix.FD_CLOEXEC == 0 {
			t.Fatalf("fd %d missing close-on-exec", f.Fd())
		}
	}
}
