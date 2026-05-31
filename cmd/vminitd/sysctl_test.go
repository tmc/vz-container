package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteSysctlsUsesDottedPath(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "net", "ipv4")
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(path, "ip_forward")
	if err := os.WriteFile(file, []byte("abcdef"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := writeSysctls(root, map[string]string{"net.ipv4.ip_forward": "xy"}); err != nil {
		t.Fatalf("writeSysctls: %v", err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "xycdef"; got != want {
		t.Fatalf("sysctl data = %q, want %q", got, want)
	}
}

func TestWriteSysctlsMissingPath(t *testing.T) {
	err := writeSysctls(t.TempDir(), map[string]string{"kernel.hostname": "guest"})
	if err == nil {
		t.Fatalf("writeSysctls succeeded, want error")
	}
}
