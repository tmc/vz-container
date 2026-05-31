package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProcessRootfsPath(t *testing.T) {
	tests := []struct {
		name string
		root string
		want string
	}{
		{
			name: "default",
			want: defaultProcessRootfs,
		},
		{
			name: "configured root",
			root: "/run/container/ctr/rootfs",
			want: "/run/container/ctr/rootfs",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := processRootfsPath(tt.root); got != tt.want {
				t.Fatalf("processRootfsPath(%q) = %q, want %q", tt.root, got, tt.want)
			}
		})
	}
}

func TestProcessDefaultsRootfsPathFallsBackToMountedRoot(t *testing.T) {
	mounted := t.TempDir()
	root := filepath.Join(t.TempDir(), "run", "container", "ctr", "rootfs")
	if got, want := processDefaultsRootfsPathFrom(root, mounted), mounted; got != want {
		t.Fatalf("processDefaultsRootfsPath(%q) = %q, want %q", root, got, want)
	}
}

func TestEnsureProcessRootfsPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "run", "container", "ctr", "rootfs")
	if err := ensureProcessRootfsPath(root); err != nil {
		t.Fatalf("ensureProcessRootfsPath: %v", err)
	}
	target, err := os.Readlink(root)
	if err != nil {
		t.Fatalf("readlink: %v", err)
	}
	if target != defaultProcessRootfs {
		t.Fatalf("rootfs link = %q, want %q", target, defaultProcessRootfs)
	}
}
