package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestInitialProcessConfigUsesRuntimeSpec(t *testing.T) {
	cfg := &ContainerConfig{
		Command:  []string{"/bin/sh", "-c", "echo ok"},
		Env:      []string{"FOO=bar"},
		Memory:   512,
		CPUs:     2,
		Hostname: "guest",
		Sysctls:  map[string]string{"net.ipv4.ip_forward": "1"},
		TTY:      true,
	}

	data, err := initialProcessConfig("ctr123", cfg)
	if err != nil {
		t.Fatalf("initialProcessConfig: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal raw config: %v", err)
	}
	if _, ok := raw["ociVersion"]; !ok {
		t.Fatalf("ociVersion missing from config")
	}
	var spec ociSpec
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	if want := defaultMounts(); !reflect.DeepEqual(spec.Mounts, want) {
		t.Fatalf("mounts = %#v, want %#v", spec.Mounts, want)
	}
	if got, want := spec.Hostname, "guest"; got != want {
		t.Fatalf("hostname = %q, want %q", got, want)
	}
	if got, want := spec.Root.Path, guestRootfsPath("ctr123"); got != want {
		t.Fatalf("root path = %q, want %q", got, want)
	}
	if got, want := spec.Linux.CgroupsPath, "/container/ctr123"; got != want {
		t.Fatalf("cgroups path = %q, want %q", got, want)
	}
	if !reflect.DeepEqual(spec.Linux.Sysctl, cfg.Sysctls) {
		t.Fatalf("sysctl = %#v, want %#v", spec.Linux.Sysctl, cfg.Sysctls)
	}
	var namespaces []string
	for _, ns := range spec.Linux.Namespaces {
		namespaces = append(namespaces, ns.Type)
	}
	wantNamespaces := []string{"cgroup", "ipc", "mount", "pid", "uts"}
	if !reflect.DeepEqual(namespaces, wantNamespaces) {
		t.Fatalf("namespaces = %#v, want %#v", namespaces, wantNamespaces)
	}
	if got, want := *spec.Linux.Resources.Memory.Limit, int64(512*1024*1024); got != want {
		t.Fatalf("memory limit = %d, want %d", got, want)
	}
	if got, want := *spec.Linux.Resources.CPU.Quota, int64(200_000); got != want {
		t.Fatalf("cpu quota = %d, want %d", got, want)
	}
	if got, want := *spec.Linux.Resources.CPU.Period, int64(100_000); got != want {
		t.Fatalf("cpu period = %d, want %d", got, want)
	}
	if !spec.Process.Terminal {
		t.Fatalf("terminal = false, want true")
	}
	if !reflect.DeepEqual(spec.Process.Args, cfg.Command) {
		t.Fatalf("args = %#v, want %#v", spec.Process.Args, cfg.Command)
	}
	wantEnv := append(defaultEnv(), "FOO=bar")
	if !reflect.DeepEqual(spec.Process.Env, wantEnv) {
		t.Fatalf("env = %#v, want %#v", spec.Process.Env, wantEnv)
	}
}

func TestInitialProcessConfigDefaultsHostname(t *testing.T) {
	data, err := initialProcessConfig("ctr123", &ContainerConfig{})
	if err != nil {
		t.Fatalf("initialProcessConfig: %v", err)
	}
	var spec ociSpec
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	if got, want := spec.Hostname, "ctr123"; got != want {
		t.Fatalf("hostname = %q, want %q", got, want)
	}
}

func TestExecProcessConfigUsesRuntimeSpec(t *testing.T) {
	process := OCIProcess{
		Args: []string{"/bin/date"},
		Env:  append(defaultEnv(), "TZ=UTC"),
		Cwd:  "/",
		User: OCIUser{UID: 0, GID: 0},
	}
	data, err := execProcessConfig("ctr123", process, "", nil)
	if err != nil {
		t.Fatalf("execProcessConfig: %v", err)
	}
	var spec ociSpec
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	if got, want := spec.Hostname, "ctr123"; got != want {
		t.Fatalf("hostname = %q, want %q", got, want)
	}
	if got, want := spec.Root.Path, guestRootfsPath("ctr123"); got != want {
		t.Fatalf("root path = %q, want %q", got, want)
	}
	if got, want := spec.Linux.CgroupsPath, "/container/ctr123"; got != want {
		t.Fatalf("cgroups path = %q, want %q", got, want)
	}
	if !reflect.DeepEqual(spec.Process.Args, process.Args) {
		t.Fatalf("args = %#v, want %#v", spec.Process.Args, process.Args)
	}
	if spec.Linux.Resources.Memory != nil || spec.Linux.Resources.CPU != nil {
		t.Fatalf("resources = %+v, want empty", spec.Linux.Resources)
	}
}

func TestProcessConfigIncludesDefaultOCIMountsWithRuntime(t *testing.T) {
	cfg := &ContainerConfig{
		Command:    []string{"/bin/sh"},
		OCIRuntime: "/usr/bin/runc",
	}
	data, err := initialProcessConfig("ctr123", cfg)
	if err != nil {
		t.Fatalf("initialProcessConfig: %v", err)
	}
	var spec ociSpec
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	want := defaultOCIMounts()
	if !reflect.DeepEqual(spec.Mounts, want) {
		t.Fatalf("mounts = %#v, want %#v", spec.Mounts, want)
	}

	sysctls := map[string]string{"kernel.domainname": "example.test"}
	execData, err := execProcessConfig("ctr123", OCIProcess{Args: []string{"/bin/date"}}, cfg.OCIRuntime, sysctls)
	if err != nil {
		t.Fatalf("execProcessConfig: %v", err)
	}
	var execSpec ociSpec
	if err := json.Unmarshal(execData, &execSpec); err != nil {
		t.Fatalf("unmarshal exec config: %v", err)
	}
	if !reflect.DeepEqual(execSpec.Mounts, want) {
		t.Fatalf("exec mounts = %#v, want %#v", execSpec.Mounts, want)
	}
	if !reflect.DeepEqual(execSpec.Linux.Sysctl, sysctls) {
		t.Fatalf("exec sysctl = %#v, want %#v", execSpec.Linux.Sysctl, sysctls)
	}
}
