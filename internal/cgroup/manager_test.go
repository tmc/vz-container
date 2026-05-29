//go:build linux

package cgroup

import (
	"slices"
	"testing"
)

func TestSubtreeControlDirs(t *testing.T) {
	tests := []struct {
		name string
		root string
		path string
		want []string
	}{
		{
			name: "container leaf",
			root: "/sys/fs/cgroup",
			path: "/sys/fs/cgroup/container/abc123",
			want: []string{"/sys/fs/cgroup", "/sys/fs/cgroup/container"},
		},
		{
			name: "single level leaf",
			root: "/sys/fs/cgroup",
			path: "/sys/fs/cgroup/abc123",
			want: []string{"/sys/fs/cgroup"},
		},
		{
			name: "deep nesting",
			root: "/sys/fs/cgroup",
			path: "/sys/fs/cgroup/a/b/c/leaf",
			want: []string{
				"/sys/fs/cgroup",
				"/sys/fs/cgroup/a",
				"/sys/fs/cgroup/a/b",
				"/sys/fs/cgroup/a/b/c",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := subtreeControlDirs(tt.root, tt.path)
			if err != nil {
				t.Fatalf("subtreeControlDirs: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("subtreeControlDirs(%q, %q) = %v, want %v", tt.root, tt.path, got, tt.want)
			}
			// The leaf must never be in the result: a cgroup with controllers
			// enabled in its own subtree_control cannot hold processes.
			if slices.Contains(got, tt.path) {
				t.Errorf("leaf %q must not appear in subtree control dirs %v", tt.path, got)
			}
		})
	}
}
