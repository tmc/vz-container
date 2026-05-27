package main

import (
	"strings"
	"testing"
)

func TestCloneVMConfigWithStateDirSetsDefault(t *testing.T) {
	orig := &VMConfig{CPUs: 2, MemoryMB: 512}
	got := cloneVMConfigWithStateDir(orig, "/tmp/vz-container-test")

	if got == orig {
		t.Fatalf("cloneVMConfigWithStateDir returned original pointer")
	}
	if got.StateDir != "/tmp/vz-container-test" {
		t.Fatalf("StateDir = %q, want %q", got.StateDir, "/tmp/vz-container-test")
	}
	if orig.StateDir != "" {
		t.Fatalf("original StateDir = %q, want empty", orig.StateDir)
	}
}

func TestCloneVMConfigWithStateDirPreservesExplicit(t *testing.T) {
	orig := &VMConfig{StateDir: "/tmp/explicit"}
	got := cloneVMConfigWithStateDir(orig, "/tmp/default")

	if got.StateDir != "/tmp/explicit" {
		t.Fatalf("StateDir = %q, want explicit value", got.StateDir)
	}
}

func TestVMConfigStateDirRequiresExplicitStateDir(t *testing.T) {
	_, err := vmConfigStateDir(&VMConfig{})
	if err == nil {
		t.Fatalf("vmConfigStateDir succeeded without StateDir")
	}
	if !strings.Contains(err.Error(), "state dir") {
		t.Fatalf("vmConfigStateDir error = %v, want state dir", err)
	}
}

func TestVMConfigStateDirUsesExplicitStateDir(t *testing.T) {
	got, err := vmConfigStateDir(&VMConfig{StateDir: "/tmp/explicit"})
	if err != nil {
		t.Fatalf("vmConfigStateDir: %v", err)
	}
	if got != "/tmp/explicit" {
		t.Fatalf("vmConfigStateDir = %q, want explicit value", got)
	}
}
