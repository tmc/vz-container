//go:build linux

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseProcessConfigSupportsFullOCI(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "etc", "passwd"), []byte("root:x:0:0:root:/root:/bin/sh\n"), 0644); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{
		"hostname": "guest",
		"root": {"path": "` + root + `"},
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
	if cfg.RootPath != root || cfg.Hostname != "guest" {
		t.Fatalf("root/hostname = %q/%q, want %q/guest", cfg.RootPath, cfg.Hostname, root)
	}
	if !cfg.Spec.Terminal || len(cfg.Spec.Args) != 1 || cfg.Spec.Args[0] != "/bin/sh" {
		t.Fatalf("process spec = %+v", cfg.Spec)
	}
	if cfg.Spec.Cwd != "/" {
		t.Fatalf("cwd = %q, want /", cfg.Spec.Cwd)
	}
	if got, want := cfg.Spec.Env, []string{"PATH=/bin", "HOME=/root", "TERM=xterm"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %#v, want %#v", got, want)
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

func TestApplyOCIProcessDefaultsUsesPasswdHome(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0755); err != nil {
		t.Fatal(err)
	}
	passwd := "root:x:0:0:root:/root:/bin/sh\napp:x:1000:1000:app:/home/app:/bin/sh\n"
	if err := os.WriteFile(filepath.Join(root, "etc", "passwd"), []byte(passwd), 0644); err != nil {
		t.Fatal(err)
	}
	spec := &ProcessSpec{
		Terminal: true,
		User:     &ProcessSpecUser{UID: 1000},
	}

	applyOCIProcessDefaults(spec, root)

	if got, want := spec.Cwd, "/"; got != want {
		t.Fatalf("cwd = %q, want %q", got, want)
	}
	want := []string{"PATH=" + linuxDefaultPath, "HOME=/home/app", "TERM=xterm"}
	if !reflect.DeepEqual(spec.Env, want) {
		t.Fatalf("env = %#v, want %#v", spec.Env, want)
	}
}
