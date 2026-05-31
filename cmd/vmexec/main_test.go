package main

import "testing"

func TestRootfsPath(t *testing.T) {
	tests := []struct {
		name     string
		bundle   string
		rootPath string
		want     string
	}{
		{
			name:   "default",
			bundle: "/run/vmexec/ctr/proc",
			want:   "/run/vmexec/ctr/proc/rootfs",
		},
		{
			name:     "relative",
			bundle:   "/run/vmexec/ctr/proc",
			rootPath: "rootfs",
			want:     "/run/vmexec/ctr/proc/rootfs",
		},
		{
			name:     "absolute",
			bundle:   "/run/vmexec/ctr/proc",
			rootPath: "/rootfs",
			want:     "/rootfs",
		},
		{
			name:     "apple absolute",
			bundle:   "/run/vmexec/ctr/proc",
			rootPath: "/run/container/ctr/rootfs",
			want:     "/run/container/ctr/rootfs",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rootfsPath(tt.bundle, tt.rootPath); got != tt.want {
				t.Fatalf("rootfsPath(%q, %q) = %q, want %q", tt.bundle, tt.rootPath, got, tt.want)
			}
		})
	}
}

func TestParseExecArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want execArgs
	}{
		{
			name: "separate",
			args: []string{"--parent-pid", "123", "--process-path", "/run/p.json", "--rootfs-path", "/rootfs"},
			want: execArgs{parentPID: 123, processPath: "/run/p.json", rootfsPath: "/rootfs"},
		},
		{
			name: "equals",
			args: []string{"--parent-pid=456", "--process-path=/run/other.json", "--rootfs-path=/run/container/ctr/rootfs"},
			want: execArgs{parentPID: 456, processPath: "/run/other.json", rootfsPath: "/run/container/ctr/rootfs"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseExecArgs(tt.args)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("parseExecArgs(%q) = %#v, want %#v", tt.args, got, tt.want)
			}
		})
	}
}

func TestParseExecArgsErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "missing parent", args: []string{"--process-path", "/run/p.json"}},
		{name: "missing process", args: []string{"--parent-pid", "123"}},
		{name: "bad parent", args: []string{"--parent-pid", "nope", "--process-path", "/run/p.json"}},
		{name: "unknown", args: []string{"--parent-pid", "123", "--process-path", "/run/p.json", "--bogus"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := parseExecArgs(tt.args); err == nil {
				t.Fatalf("parseExecArgs(%q) succeeded, want error", tt.args)
			}
		})
	}
}

func TestParseExecChildArgs(t *testing.T) {
	got, err := parseExecChildArgs([]string{"--process-path=/run/p.json", "--rootfs-path=/rootfs"})
	if err != nil {
		t.Fatal(err)
	}
	if got.processPath != "/run/p.json" {
		t.Fatalf("processPath = %q, want /run/p.json", got.processPath)
	}
	if got.rootfsPath != "/rootfs" {
		t.Fatalf("rootfsPath = %q, want /rootfs", got.rootfsPath)
	}
	got, err = parseExecChildArgs([]string{"--process-fd=6"})
	if err != nil {
		t.Fatal(err)
	}
	if got.processFD != 6 {
		t.Fatalf("processFD = %d, want 6", got.processFD)
	}
	if _, err := parseExecChildArgs([]string{"--parent-pid=123", "--process-path=/run/p.json"}); err == nil {
		t.Fatal("parseExecChildArgs accepted parent pid")
	}
}
