//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigureConsoleSetsPtmxSymlink(t *testing.T) {
	root := t.TempDir()
	dev := filepath.Join(root, "dev")
	if err := os.MkdirAll(dev, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dev, "ptmx"), []byte{}, 0644); err != nil {
		t.Fatal(err)
	}
	if err := configureConsole(root); err != nil {
		t.Fatal(err)
	}
	target, err := os.Readlink(filepath.Join(dev, "ptmx"))
	if err != nil {
		t.Fatal(err)
	}
	if target != "pts/ptmx" {
		t.Fatalf("dev/ptmx = %q, want pts/ptmx", target)
	}
}
