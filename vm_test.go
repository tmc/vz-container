package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmc/apple/x/vzkit"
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

func TestCheckLinuxKernelImageRejectsEFIPE(t *testing.T) {
	kernel := filepath.Join(t.TempDir(), "vmlinuz")
	if err := os.WriteFile(kernel, []byte("MZefi"), 0644); err != nil {
		t.Fatal(err)
	}

	err := checkLinuxKernelImage(kernel)
	if err == nil {
		t.Fatal("checkLinuxKernelImage succeeded for EFI/PE kernel")
	}
	if !strings.Contains(err.Error(), "EFI/PE") {
		t.Fatalf("checkLinuxKernelImage error = %v, want EFI/PE", err)
	}
}

func TestCheckLinuxKernelImageAcceptsNonPE(t *testing.T) {
	kernel := filepath.Join(t.TempDir(), "Image")
	if err := os.WriteFile(kernel, []byte{0x00, 0x00, 0x00, 0x14}, 0644); err != nil {
		t.Fatal(err)
	}
	if err := checkLinuxKernelImage(kernel); err != nil {
		t.Fatalf("checkLinuxKernelImage: %v", err)
	}
}

func TestCheckLinuxKernelImageAcceptsArm64ImageWithEFIStub(t *testing.T) {
	kernel := filepath.Join(t.TempDir(), "Image")
	hdr := make([]byte, 64)
	copy(hdr, "MZ")
	copy(hdr[0x38:], "ARMd")
	if err := os.WriteFile(kernel, hdr, 0644); err != nil {
		t.Fatal(err)
	}
	if err := checkLinuxKernelImage(kernel); err != nil {
		t.Fatalf("checkLinuxKernelImage: %v", err)
	}
}

func TestBuildContainerVMConfigNetworkNone(t *testing.T) {
	dir := t.TempDir()
	rootfs := filepath.Join(dir, "rootfs")
	if err := os.Mkdir(rootfs, 0755); err != nil {
		t.Fatal(err)
	}
	kernel := filepath.Join(dir, "vmlinuz")
	if err := os.WriteFile(kernel, []byte("kernel"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := buildContainerVMConfig(&VMConfig{
		CPUs:     1,
		MemoryMB: 512,
		RootFS:   rootfs,
		Kernel:   kernel,
		StateDir: filepath.Join(dir, "state"),
		Network:  vzkit.NetworkConfig{Mode: vzkit.NetworkModeNone},
	})
	if err != nil {
		t.Fatalf("buildContainerVMConfig: %v", err)
	}
}
