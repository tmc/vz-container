package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"os/exec"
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

func TestFindMkfsExt4MissingErrors(t *testing.T) {
	// findMkfsExt4 backs the BuildRootfsExt4 fallback; the default ext4 path is
	// the pure-Go formatter, which needs no external tool. When no mkfs is
	// available the lookup must error (so the caller knows the fallback is
	// unavailable) rather than returning a bogus path.
	if _, err := exec.LookPath("mkfs.ext4"); err == nil {
		t.Skip("mkfs.ext4 present on host")
	}
	if _, err := exec.LookPath("mke2fs"); err == nil {
		t.Skip("mke2fs present on host")
	}
	if _, err := findMkfsExt4(); err == nil {
		t.Fatal("expected error when no mkfs tool is available")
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

func TestRootfsBuilderRejectsSymlinkAncestor(t *testing.T) {
	b := newTestRootfsBuilder(t)
	outside := t.TempDir()
	writeLayer(t, b, []tarEntry{
		{name: "dir", symlink: outside},
	})

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	body := []byte("escape")
	if err := tw.WriteHeader(&tar.Header{Name: "dir/file", Mode: 0644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close tar: %v", err)
	}

	if err := b.UnpackLayerReader(bytes.NewReader(buf.Bytes()), false); err == nil {
		t.Fatal("UnpackLayerReader succeeded, want symlink ancestor error")
	}
	if _, err := os.Stat(filepath.Join(outside, "file")); !os.IsNotExist(err) {
		t.Fatalf("outside file was created: %v", err)
	}
}

func TestExtractTarReplacesFinalSymlink(t *testing.T) {
	dest := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(filepath.Join(outside, "file"), filepath.Join(dest, "link")); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	body := []byte("inside")
	if err := tw.WriteHeader(&tar.Header{Name: "link", Mode: 0644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close tar: %v", err)
	}

	if err := extractTar(bytes.NewReader(buf.Bytes()), dest); err != nil {
		t.Fatalf("extractTar: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dest, "link")); err != nil {
		t.Fatalf("Lstat link: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "link"))
	if err != nil {
		t.Fatalf("ReadFile link: %v", err)
	}
	if string(data) != string(body) {
		t.Fatalf("link data = %q, want %q", data, body)
	}
	if _, err := os.Stat(filepath.Join(outside, "file")); !os.IsNotExist(err) {
		t.Fatalf("outside file was created: %v", err)
	}
}

func TestExtractTarHandlesOldRegularFileType(t *testing.T) {
	dest := t.TempDir()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	body := []byte("old regular")
	if err := tw.WriteHeader(&tar.Header{Name: "file", Mode: 0644, Size: int64(len(body)), Typeflag: tar.TypeRegA}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close tar: %v", err)
	}

	if err := extractTar(bytes.NewReader(buf.Bytes()), dest); err != nil {
		t.Fatalf("extractTar: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "file"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(data) != string(body) {
		t.Fatalf("file data = %q, want %q", data, body)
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

func TestBuildRootfsIdempotentAndAtomic(t *testing.T) {
	// Build a tiny gzip tar layer containing one file.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte("hello rootfs")
	if err := tw.WriteHeader(&tar.Header{Name: "etc/greeting", Mode: 0644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	tw.Close()
	gz.Close()

	dir := t.TempDir()
	layer := filepath.Join(dir, "layer.tar.gz")
	if err := os.WriteFile(layer, buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "rootfs")

	if err := BuildRootfs(context.Background(), []string{layer}, out); err != nil {
		t.Fatalf("BuildRootfs: %v", err)
	}
	// Completion marker present (as a sibling) and content unpacked.
	if _, err := os.Stat(rootfsMarkerPath(out)); err != nil {
		t.Errorf("completion marker missing: %v", err)
	}
	// The marker must not leak into the guest-visible rootfs.
	if _, err := os.Stat(filepath.Join(out, rootfsCompleteMarker)); !os.IsNotExist(err) {
		t.Errorf("completion marker leaked inside rootfs")
	}
	got, err := os.ReadFile(filepath.Join(out, "etc/greeting"))
	if err != nil || string(got) != string(body) {
		t.Errorf("unpacked file = %q, %v; want %q", got, err, body)
	}
	// No temp dir left behind.
	if _, err := os.Stat(out + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temp dir not cleaned up")
	}

	// Second build is a cache hit: marker untouched, content unchanged. Mark
	// the directory read-only-ish by recording mtime and asserting no rebuild.
	markerBefore, err := os.Stat(rootfsMarkerPath(out))
	if err != nil {
		t.Fatal(err)
	}
	if err := BuildRootfs(context.Background(), []string{layer}, out); err != nil {
		t.Fatalf("BuildRootfs (cache hit): %v", err)
	}
	markerAfter, err := os.Stat(rootfsMarkerPath(out))
	if err != nil {
		t.Fatal(err)
	}
	if !markerBefore.ModTime().Equal(markerAfter.ModTime()) {
		t.Errorf("cache hit rebuilt the rootfs (marker mtime changed)")
	}
}
