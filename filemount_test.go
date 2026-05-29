package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileMountContextSharesResolvedParent(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte("ok"), 0644); err != nil {
		t.Fatalf("WriteFile target: %v", err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink("target.txt", link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks dir: %v", err)
	}

	ctx := NewFileMountContext()
	mounts, err := ctx.Prepare([]Mount{{Source: link, Target: "/etc/target.txt", ReadOnly: true}})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(mounts) != 1 {
		t.Fatalf("len(mounts) = %d, want 1", len(mounts))
	}
	if mounts[0].Source != resolvedDir {
		t.Fatalf("mount source = %q, want %q", mounts[0].Source, resolvedDir)
	}
	if !mounts[0].ReadOnly {
		t.Fatalf("mount ReadOnly = false, want true")
	}

	binds := ctx.GuestBindMounts()
	if len(binds) != 1 {
		t.Fatalf("len(binds) = %d, want 1", len(binds))
	}
	wantSource := "/run/file-mounts/" + mounts[0].Tag + "/target.txt"
	if binds[0].Source != wantSource {
		t.Fatalf("bind source = %q, want %q", binds[0].Source, wantSource)
	}
	if binds[0].Target != "/etc/target.txt" {
		t.Fatalf("bind target = %q", binds[0].Target)
	}
}

func TestFileMountContextDeduplicatesParents(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")
	if err := os.WriteFile(a, []byte("a"), 0644); err != nil {
		t.Fatalf("WriteFile a: %v", err)
	}
	if err := os.WriteFile(b, []byte("b"), 0644); err != nil {
		t.Fatalf("WriteFile b: %v", err)
	}

	ctx := NewFileMountContext()
	mounts, err := ctx.Prepare([]Mount{
		{Source: a, Target: "/a"},
		{Source: b, Target: "/b"},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(mounts) != 1 {
		t.Fatalf("len(mounts) = %d, want 1", len(mounts))
	}
	binds := ctx.GuestBindMounts()
	if len(binds) != 2 {
		t.Fatalf("len(binds) = %d, want 2", len(binds))
	}
	if binds[0].Source == binds[1].Source {
		t.Fatalf("bind sources should point at different files: %q", binds[0].Source)
	}
}

func TestStableFileMountTag(t *testing.T) {
	a := stableFileMountTag("/tmp/a")
	b := stableFileMountTag("/tmp/a")
	c := stableFileMountTag("/tmp/c")
	if a != b {
		t.Fatalf("stableFileMountTag not stable: %q != %q", a, b)
	}
	if a == c {
		t.Fatalf("stableFileMountTag collision for test paths: %q", a)
	}
}
