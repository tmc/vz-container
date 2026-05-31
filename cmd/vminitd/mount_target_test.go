package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareGuestBindTarget(t *testing.T) {
	tests := []struct {
		name       string
		sourceFile bool
		targetFile bool
		wantErr    string
	}{
		{name: "directory source creates directory"},
		{name: "file source creates file", sourceFile: true, targetFile: true},
		{name: "missing source", sourceFile: true, wantErr: "stat source"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			source := filepath.Join(dir, "source")
			target := filepath.Join(dir, "a", "b", "target")
			if tt.wantErr == "" {
				if tt.sourceFile {
					if err := os.WriteFile(source, []byte("source"), 0644); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Mkdir(source, 0755); err != nil {
					t.Fatal(err)
				}
			}

			err := prepareGuestBindTarget(source, target)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("prepareGuestBindTarget error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("prepareGuestBindTarget: %v", err)
			}
			info, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			if got := !info.IsDir(); got != tt.targetFile {
				t.Fatalf("target file = %v, want %v", got, tt.targetFile)
			}
		})
	}
}

func TestPrepareGuestBindTargetDoesNotTruncate(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(source, []byte("source"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("target data"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := prepareGuestBindTarget(source, target); err != nil {
		t.Fatalf("prepareGuestBindTarget: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "target data" {
		t.Fatalf("target data = %q, want unchanged", data)
	}
}
