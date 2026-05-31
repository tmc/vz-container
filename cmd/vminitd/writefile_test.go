package main

import (
	"os"
	"path/filepath"
	"testing"

	pb "github.com/tmc/vz-container/proto"
)

func TestWriteGuestFileDoesNotTruncate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("abcdef"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := writeGuestFile(&pb.WriteFileRequest{
		Path: path,
		Data: []byte("xy"),
	}); err != nil {
		t.Fatalf("writeGuestFile: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "xycdef" {
		t.Fatalf("data = %q, want xycdef", data)
	}
}

func TestWriteGuestFileCreatesParents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b", "file")
	if err := writeGuestFile(&pb.WriteFileRequest{
		Path: path,
		Data: []byte("data"),
		Mode: 0600,
		Flags: &pb.WriteFileRequest_WriteFileFlags{
			CreateParentDirs: true,
			CreateIfMissing:  true,
		},
	}); err != nil {
		t.Fatalf("writeGuestFile: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "data" {
		t.Fatalf("data = %q, want data", data)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Fatalf("mode = %o, want 600", got)
	}
}

func TestWriteGuestFileAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("a"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := writeGuestFile(&pb.WriteFileRequest{
		Path: path,
		Data: []byte("b"),
		Flags: &pb.WriteFileRequest_WriteFileFlags{
			Append: true,
		},
	}); err != nil {
		t.Fatalf("writeGuestFile: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "ab" {
		t.Fatalf("data = %q, want ab", data)
	}
}
