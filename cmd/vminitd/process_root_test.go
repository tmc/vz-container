package main

import "testing"

func TestProcessRootfsPath(t *testing.T) {
	tests := []struct {
		name string
		root string
		want string
	}{
		{
			name: "default",
			want: defaultProcessRootfs,
		},
		{
			name: "configured root",
			root: "/run/container/ctr/rootfs",
			want: "/run/container/ctr/rootfs",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := processRootfsPath(tt.root); got != tt.want {
				t.Fatalf("processRootfsPath(%q) = %q, want %q", tt.root, got, tt.want)
			}
		})
	}
}
