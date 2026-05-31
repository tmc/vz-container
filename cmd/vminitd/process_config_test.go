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
		"linux": {
			"cgroupsPath": "/container/custom",
			"resources": {
				"memory": {"limit": 134217728, "swap": 268435456},
				"cpu": {"quota": 200000, "period": 100000},
				"pids": {"limit": 64}
			}
		},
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
	if cfg.Spec.User == nil || cfg.Spec.User.UID != 0 || cfg.Spec.User.GID != 0 {
		t.Fatalf("user = %+v, want uid/gid 0", cfg.Spec.User)
	}
	if got, want := cfg.Spec.Env, []string{"PATH=/bin", "HOME=/root", "TERM=xterm"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %#v, want %#v", got, want)
	}
	if cfg.Resources == nil {
		t.Fatalf("resources = nil")
	}
	if got, want := cfg.CgroupsPath, "/container/custom"; got != want {
		t.Fatalf("cgroups path = %q, want %q", got, want)
	}
	if got, want := *cfg.Resources.Memory.Limit, int64(134217728); got != want {
		t.Fatalf("memory limit = %d, want %d", got, want)
	}
	if got, want := *cfg.Resources.Memory.Swap, int64(268435456); got != want {
		t.Fatalf("memory swap = %d, want %d", got, want)
	}
	if got, want := *cfg.Resources.CPU.Quota, int64(200000); got != want {
		t.Fatalf("cpu quota = %d, want %d", got, want)
	}
	if got, want := *cfg.Resources.CPU.Period, int64(100000); got != want {
		t.Fatalf("cpu period = %d, want %d", got, want)
	}
	if got, want := *cfg.Resources.Pids.Limit, int64(64); got != want {
		t.Fatalf("pids limit = %d, want %d", got, want)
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

func TestApplyOCIHostname(t *testing.T) {
	sysRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(sysRoot, "kernel"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sysRoot, "kernel", "hostname"), []byte("other"), 0644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()

	if err := applyOCIHostname(sysRoot, root, "guest"); err != nil {
		t.Fatalf("applyOCIHostname: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(sysRoot, "kernel", "hostname"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "guest"; got != want {
		t.Fatalf("kernel hostname = %q, want %q", got, want)
	}
	data, err = os.ReadFile(filepath.Join(root, "etc", "hostname"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "guest"; got != want {
		t.Fatalf("rootfs hostname = %q, want %q", got, want)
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
		User:     &ProcessSpecUser{UID: 1000, GID: 1000},
	}

	if err := applyOCIProcessDefaults(spec, root); err != nil {
		t.Fatalf("applyOCIProcessDefaults: %v", err)
	}

	if got, want := spec.Cwd, "/"; got != want {
		t.Fatalf("cwd = %q, want %q", got, want)
	}
	want := []string{"PATH=" + linuxDefaultPath, "HOME=/home/app", "TERM=xterm"}
	if !reflect.DeepEqual(spec.Env, want) {
		t.Fatalf("env = %#v, want %#v", spec.Env, want)
	}
	if got, want := spec.User.GID, uint32(1000); got != want {
		t.Fatalf("gid = %d, want %d", got, want)
	}
	if got, want := spec.User.Groups, []uint32{1000}; !reflect.DeepEqual(got, want) {
		t.Fatalf("groups = %#v, want %#v", got, want)
	}
}

func TestApplyOCIProcessDefaultsResolvesUsernameAndGroups(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0755); err != nil {
		t.Fatal(err)
	}
	passwd := "root:x:0:0:root:/root:/bin/sh\napp:x:1000:1000:app:/home/app:/bin/sh\n"
	if err := os.WriteFile(filepath.Join(root, "etc", "passwd"), []byte(passwd), 0644); err != nil {
		t.Fatal(err)
	}
	group := "app:x:1000:\nwheel:x:10:app\nstaff:x:20:app\n"
	if err := os.WriteFile(filepath.Join(root, "etc", "group"), []byte(group), 0644); err != nil {
		t.Fatal(err)
	}
	spec := &ProcessSpec{User: &ProcessSpecUser{Username: "app", Groups: []uint32{20}}}

	if err := applyOCIProcessDefaults(spec, root); err != nil {
		t.Fatalf("applyOCIProcessDefaults: %v", err)
	}

	if got, want := spec.User.UID, uint32(1000); got != want {
		t.Fatalf("uid = %d, want %d", got, want)
	}
	if got, want := spec.User.GID, uint32(1000); got != want {
		t.Fatalf("gid = %d, want %d", got, want)
	}
	if got, want := spec.User.Groups, []uint32{20, 10, 1000}; !reflect.DeepEqual(got, want) {
		t.Fatalf("groups = %#v, want %#v", got, want)
	}
	if got, want := spec.Env, []string{"PATH=" + linuxDefaultPath, "HOME=/home/app"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %#v, want %#v", got, want)
	}
}
