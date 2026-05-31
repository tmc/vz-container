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
