package main

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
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
