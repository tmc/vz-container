//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"

	pb "github.com/tmc/vz-container/proto"
)

func TestBinfmtEntry(t *testing.T) {
	req := &pb.SetupEmulatorRequest{
		Name:       "x86_64",
		Type:       "M",
		Offset:     "",
		Magic:      `\x7fELF`,
		Mask:       `\xff\xff`,
		BinaryPath: "/mnt/rosetta/rosetta",
		Flags:      "CF",
	}

	got := binfmtEntry(req)
	want := `:x86_64:M::\x7fELF:\xff\xff:/mnt/rosetta/rosetta:CF`
	if got != want {
		t.Fatalf("binfmtEntry = %q, want %q", got, want)
	}
}

func TestBinfmtMounted(t *testing.T) {
	dir := t.TempDir()
	if binfmtMounted(dir) {
		t.Fatalf("binfmtMounted = true, want false")
	}

	if err := os.WriteFile(filepath.Join(dir, "register"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !binfmtMounted(dir) {
		t.Fatalf("binfmtMounted = false, want true")
	}
}

func TestRegisterBinfmt(t *testing.T) {
	dir := t.TempDir()
	req := &pb.SetupEmulatorRequest{
		Name:       "x86_64",
		Type:       "M",
		Magic:      `\x7fELF`,
		Mask:       `\xff\xff`,
		BinaryPath: "/mnt/rosetta/rosetta",
		Flags:      "CF",
	}
	register := filepath.Join(dir, "register")
	if err := os.WriteFile(register, nil, 0600); err != nil {
		t.Fatal(err)
	}

	if err := registerBinfmt(dir, req); err != nil {
		t.Fatalf("registerBinfmt: %v", err)
	}
	data, err := os.ReadFile(register)
	if err != nil {
		t.Fatalf("read register: %v", err)
	}
	if got, want := string(data), binfmtEntry(req); got != want {
		t.Fatalf("register contents = %q, want %q", got, want)
	}
}
