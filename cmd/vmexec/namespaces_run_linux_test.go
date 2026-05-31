//go:build linux

package main

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestSetupNamespacesDefault(t *testing.T) {
	got, err := setupNamespaces(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := uintptr(unix.CLONE_NEWPID | unix.CLONE_NEWNS | unix.CLONE_NEWUTS)
	if got != want {
		t.Fatalf("setupNamespaces(nil) = %#x, want %#x", got, want)
	}
}

func TestNamespaceFlag(t *testing.T) {
	tests := []struct {
		name string
		want int
	}{
		{name: "cgroup", want: unix.CLONE_NEWCGROUP},
		{name: "ipc", want: unix.CLONE_NEWIPC},
		{name: "mount", want: unix.CLONE_NEWNS},
		{name: "pid", want: unix.CLONE_NEWPID},
		{name: "uts", want: unix.CLONE_NEWUTS},
		{name: "user", want: unix.CLONE_NEWUSER},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := namespaceFlag(tt.name)
			if !ok {
				t.Fatalf("namespaceFlag(%q) not found", tt.name)
			}
			if got != tt.want {
				t.Fatalf("namespaceFlag(%q) = %#x, want %#x", tt.name, got, tt.want)
			}
		})
	}
}
