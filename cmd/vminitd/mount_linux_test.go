//go:build linux

package main

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestParseGuestMountOptions(t *testing.T) {
	tests := []struct {
		name     string
		options  []string
		wantFlag uintptr
		wantData string
	}{
		{
			name:     "bind readonly",
			options:  []string{"bind", "ro"},
			wantFlag: unix.MS_BIND | unix.MS_RDONLY,
		},
		{
			name:     "recursive bind",
			options:  []string{"rbind", "nosuid", "noexec", "nodev"},
			wantFlag: unix.MS_BIND | unix.MS_REC | unix.MS_NOSUID | unix.MS_NOEXEC | unix.MS_NODEV,
		},
		{
			name:     "clear readonly",
			options:  []string{"ro", "rw"},
			wantFlag: 0,
		},
		{
			name:     "data options",
			options:  []string{"defaults", "mode=755", "size=64m"},
			wantData: "defaults,mode=755,size=64m",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotFlag, gotData := parseGuestMountOptions(tt.options)
			if gotFlag != tt.wantFlag {
				t.Fatalf("flags = %#x, want %#x", gotFlag, tt.wantFlag)
			}
			if gotData != tt.wantData {
				t.Fatalf("data = %q, want %q", gotData, tt.wantData)
			}
		})
	}
}
