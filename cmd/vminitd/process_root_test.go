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
	oldMount := mountProcessRootfs
	defer func() { mountProcessRootfs = oldMount }()

	var gotSource, gotTarget string
	mountProcessRootfs = func(source, target string) error {
		gotSource = source
		gotTarget = target
		return nil
	}

	root := filepath.Join(t.TempDir(), "run", "container", "ctr", "rootfs")
	if err := ensureProcessRootfsPath(root); err != nil {
		t.Fatalf("ensureProcessRootfsPath: %v", err)
	}
	info, err := os.Lstat(root)
	if err != nil {
		t.Fatalf("lstat rootfs: %v", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("rootfs mode = %v, want directory", info.Mode())
	}
	if gotSource != defaultProcessRootfs || gotTarget != root {
		t.Fatalf("mount rootfs = %q -> %q, want %q -> %q", gotSource, gotTarget, defaultProcessRootfs, root)
	}
}

func TestEnsureProcessRootfsPathReplacesSymlink(t *testing.T) {
	oldMount := mountProcessRootfs
	defer func() { mountProcessRootfs = oldMount }()
	mountProcessRootfs = func(source, target string) error { return nil }

	root := filepath.Join(t.TempDir(), "run", "container", "ctr", "rootfs")
	if err := os.MkdirAll(filepath.Dir(root), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(defaultProcessRootfs, root); err != nil {
		t.Fatal(err)
	}
	if err := ensureProcessRootfsPath(root); err != nil {
		t.Fatalf("ensureProcessRootfsPath: %v", err)
	}
	info, err := os.Lstat(root)
	if err != nil {
		t.Fatalf("lstat rootfs: %v", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("rootfs mode = %v, want directory", info.Mode())
	}
}
