package main

import (
	"archive/tar"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecureTarPathRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	if _, err := secureTarPath(root, "../escape"); err == nil {
		t.Fatalf("secureTarPath accepted traversal")
	}
	if _, err := secureTarPath(root, "safe/file"); err != nil {
		t.Fatalf("secureTarPath rejected safe path: %v", err)
	}
}

func TestDirSize(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a/b"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(rel string, n int) {
		if err := os.WriteFile(filepath.Join(root, rel), make([]byte, n), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("f1", 100)
	write("a/f2", 200)
	write("a/b/f3", 300)
	// A symlink must not be counted as a regular file.
	if err := os.Symlink("f1", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	got, err := dirSize(root)
	if err != nil {
		t.Fatalf("dirSize: %v", err)
	}
	if want := int64(600); got != want {
		t.Errorf("dirSize = %d, want %d", got, want)
	}
}

func TestFindMkfsExt4MissingIsActionable(t *testing.T) {
	// On a host without mkfs.ext4/mke2fs the lookup must fail with a message
	// that tells the user how to proceed rather than degrading silently.
	if _, err := exec.LookPath("mkfs.ext4"); err == nil {
		t.Skip("mkfs.ext4 present on host")
	}
	if _, err := exec.LookPath("mke2fs"); err == nil {
		t.Skip("mke2fs present on host")
	}
	_, err := findMkfsExt4()
	if err == nil {
		t.Fatal("expected error when no mkfs tool is available")
	}
	if !strings.Contains(err.Error(), "e2fsprogs") {
		t.Errorf("error not actionable: %v", err)
	}
}

func TestRootfsBuilderWhiteouts(t *testing.T) {
	b := newTestRootfsBuilder(t)
	writeLayer(t, b, []tarEntry{
		{name: "keep", body: "keep"},
		{name: "remove", body: "remove"},
		{name: "dir/a", body: "a"},
		{name: "dir/b", body: "b"},
	})
	writeLayer(t, b, []tarEntry{
		{name: ".wh.remove"},
		{name: "dir/.wh..wh..opq"},
		{name: "dir/c", body: "c"},
	})

	if _, err := os.Stat(filepath.Join(b.RootfsPath(), "remove")); !os.IsNotExist(err) {
		t.Fatalf("whiteout target still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(b.RootfsPath(), "dir", "a")); !os.IsNotExist(err) {
		t.Fatalf("opaque whiteout entry still exists: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(b.RootfsPath(), "dir", "c")); err != nil || string(data) != "c" {
		t.Fatalf("dir/c = %q, %v; want c", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(b.RootfsPath(), "keep")); err != nil || string(data) != "keep" {
		t.Fatalf("keep = %q, %v; want keep", data, err)
	}
}

func TestRootfsBuilderLinks(t *testing.T) {
	b := newTestRootfsBuilder(t)
	writeLayer(t, b, []tarEntry{
		{name: "target", body: "target"},
		{name: "hard", link: "target"},
		{name: "sym", symlink: "target"},
	})

	if data, err := os.ReadFile(filepath.Join(b.RootfsPath(), "hard")); err != nil || string(data) != "target" {
		t.Fatalf("hard = %q, %v; want target", data, err)
	}
	link, err := os.Readlink(filepath.Join(b.RootfsPath(), "sym"))
	if err != nil {
		t.Fatalf("Readlink sym: %v", err)
	}
	if link != "target" {
		t.Fatalf("sym -> %q, want target", link)
	}
}

type tarEntry struct {
	name    string
	body    string
	link    string
	symlink string
}

func newTestRootfsBuilder(t *testing.T) *RootfsBuilder {
	t.Helper()
	b := &RootfsBuilder{rootfs: t.TempDir()}
	return b
}

func writeLayer(t *testing.T, b *RootfsBuilder, entries []tarEntry) {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, entry := range entries {
		hdr := &tar.Header{Name: entry.name, Mode: 0644}
		switch {
		case entry.symlink != "":
			hdr.Typeflag = tar.TypeSymlink
			hdr.Linkname = entry.symlink
		case entry.link != "":
			hdr.Typeflag = tar.TypeLink
			hdr.Linkname = entry.link
		case entry.body == "":
			hdr.Typeflag = tar.TypeReg
		default:
			hdr.Typeflag = tar.TypeReg
			hdr.Size = int64(len(entry.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("WriteHeader %s: %v", entry.name, err)
		}
		if entry.body != "" {
			if _, err := tw.Write([]byte(entry.body)); err != nil {
				t.Fatalf("Write %s: %v", entry.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close tar: %v", err)
	}
	if err := b.UnpackLayerReader(bytes.NewReader(buf.Bytes()), false); err != nil {
		t.Fatalf("UnpackLayerReader: %v", err)
	}
}
