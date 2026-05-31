//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseProcessConfigSupportsFullOCI(t *testing.T) {
	data := []byte(`{
		"hostname": "guest",
		"root": {"path": "/rootfs"},
		"linux": {"cgroupsPath": ""},
		"process": {
			"terminal": true,
			"args": ["/bin/sh"],
			"env": ["PATH=/bin"]
		}
	}`)

	cfg, err := parseProcessConfig(data)
	if err != nil {
		t.Fatalf("parseProcessConfig: %v", err)
	}
	if !cfg.FullOCI {
		t.Fatalf("FullOCI = false, want true")
	}
	if cfg.RootPath != "/rootfs" || cfg.Hostname != "guest" {
		t.Fatalf("root/hostname = %q/%q, want /rootfs/guest", cfg.RootPath, cfg.Hostname)
	}
	if !cfg.Spec.Terminal || len(cfg.Spec.Args) != 1 || cfg.Spec.Args[0] != "/bin/sh" {
		t.Fatalf("process spec = %+v", cfg.Spec)
	}
	if cfg.Spec.Cwd != "/" {
		t.Fatalf("cwd = %q, want /", cfg.Spec.Cwd)
	}
}

func TestParseProcessConfigRequiresOCIRootAndProcess(t *testing.T) {
	if _, err := parseProcessConfig([]byte(`{"root":{"path":"/rootfs"}}`)); err == nil {
		t.Fatalf("parseProcessConfig without process succeeded")
	}
	if _, err := parseProcessConfig([]byte(`{"process":{"args":["/bin/sh"]}}`)); err == nil {
		t.Fatalf("parseProcessConfig without root succeeded")
	}
}

func TestWriteOCIHostname(t *testing.T) {
	root := t.TempDir()
	if err := writeOCIHostname(root, "guest"); err != nil {
		t.Fatalf("writeOCIHostname: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "etc", "hostname"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "guest" {
		t.Fatalf("hostname = %q, want guest", data)
	}
}
