//go:build linux

package main

import "testing"

func TestProcessCgroupPath(t *testing.T) {
	tests := []struct {
		name       string
		container  string
		configured string
		want       string
	}{
		{name: "default", container: "abc", want: "container/abc"},
		{name: "absolute", container: "abc", configured: "/container/custom", want: "container/custom"},
		{name: "relative", container: "abc", configured: "container/custom", want: "container/custom"},
		{name: "clean", container: "abc", configured: "/container/../pod/abc", want: "pod/abc"},
		{name: "empty root", container: "abc", configured: "/", want: "container/abc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := processCgroupPath(tt.container, tt.configured); got != tt.want {
				t.Fatalf("processCgroupPath(%q, %q) = %q, want %q", tt.container, tt.configured, got, tt.want)
			}
		})
	}
}
