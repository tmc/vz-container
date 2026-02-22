package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseImageRef(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    *ImageRef
		wantErr bool
	}{
		{
			name:  "docker hub short name",
			input: "alpine",
			want: &ImageRef{
				Registry:   "docker.io",
				Repository: "library/alpine",
				Tag:        "latest",
			},
		},
		{
			name:  "explicit registry and tag",
			input: "ghcr.io/org/app:v1",
			want: &ImageRef{
				Registry:   "ghcr.io",
				Repository: "org/app",
				Tag:        "v1",
			},
		},
		{
			name:  "registry with port",
			input: "localhost:5000/org/app:v2",
			want: &ImageRef{
				Registry:   "localhost:5000",
				Repository: "org/app",
				Tag:        "v2",
			},
		},
		{
			name:  "digest reference",
			input: "ghcr.io/org/app@sha256:abc123",
			want: &ImageRef{
				Registry:   "ghcr.io",
				Repository: "org/app",
				Tag:        "",
				Digest:     "sha256:abc123",
			},
		},
		{
			name:    "empty",
			input:   "",
			wantErr: true,
		},
		{
			name:    "empty tag",
			input:   "alpine:",
			wantErr: true,
		},
		{
			name:    "empty digest",
			input:   "alpine@",
			wantErr: true,
		},
		{
			name:    "invalid repo suffix",
			input:   "docker.io/",
			wantErr: true,
		},
		{
			name:    "invalid double slash",
			input:   "docker.io//alpine",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseImageRef(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseImageRef(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if *got != *tt.want {
				t.Fatalf("parseImageRef(%q) = %+v, want %+v", tt.input, *got, *tt.want)
			}
		})
	}
}

func TestParseVolumeMount(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "source")
	if err := os.Mkdir(src, 0o755); err != nil {
		t.Fatalf("Mkdir source: %v", err)
	}

	tests := []struct {
		name    string
		spec    string
		want    Mount
		wantErr bool
	}{
		{
			name: "rw mount",
			spec: src + ":/data",
			want: Mount{Source: src, Target: "/data"},
		},
		{
			name: "ro mount",
			spec: src + ":/data:ro",
			want: Mount{Source: src, Target: "/data", ReadOnly: true},
		},
		{
			name: "rw explicit",
			spec: src + ":/data:rw",
			want: Mount{Source: src, Target: "/data"},
		},
		{
			name:    "missing target",
			spec:    src + ":",
			wantErr: true,
		},
		{
			name:    "unknown option",
			spec:    src + ":/data:cached",
			wantErr: true,
		},
		{
			name:    "too many fields",
			spec:    src + ":/data:ro:extra",
			wantErr: true,
		},
		{
			name:    "missing source",
			spec:    ":/data",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseVolumeMount(tt.spec)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseVolumeMount(%q) error = %v, wantErr %v", tt.spec, err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if got != tt.want {
				t.Fatalf("parseVolumeMount(%q) = %+v, want %+v", tt.spec, got, tt.want)
			}
		})
	}
}

func TestFindContainer(t *testing.T) {
	oldDataDir := dataDir
	dataDir = t.TempDir()
	t.Cleanup(func() { dataDir = oldDataDir })

	stateA := &ContainerState{
		ID:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Name:      "alpha",
		Image:     "alpine",
		Command:   []string{"/bin/sh"},
		Status:    "running",
		CreatedAt: time.Now(),
	}
	stateB := &ContainerState{
		ID:        "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Name:      "beta",
		Image:     "busybox",
		Command:   []string{"/bin/sh"},
		Status:    "stopped",
		CreatedAt: time.Now(),
	}
	if err := saveContainerStateToFile(stateA); err != nil {
		t.Fatalf("saveContainerStateToFile(stateA): %v", err)
	}
	if err := saveContainerStateToFile(stateB); err != nil {
		t.Fatalf("saveContainerStateToFile(stateB): %v", err)
	}

	got, err := findContainer("alpha")
	if err != nil {
		t.Fatalf("findContainer by name: %v", err)
	}
	if got.ID != stateA.ID {
		t.Fatalf("findContainer(alpha) got ID %s, want %s", got.ID, stateA.ID)
	}

	got, err = findContainer(stateB.ID[:12])
	if err != nil {
		t.Fatalf("findContainer by id prefix: %v", err)
	}
	if got.ID != stateB.ID {
		t.Fatalf("findContainer(prefix) got ID %s, want %s", got.ID, stateB.ID)
	}

	if _, err := findContainer("cccc"); err == nil {
		t.Fatalf("findContainer(non-existent) expected error")
	}

	stateC := &ContainerState{
		ID:      "aaaa1111111111111111111111111111",
		Name:    "gamma",
		Image:   "ubuntu",
		Command: []string{"/bin/sh"},
		Status:  "running",
	}
	if err := saveContainerStateToFile(stateC); err != nil {
		t.Fatalf("saveContainerStateToFile(stateC): %v", err)
	}
	if _, err := findContainer("aaaa"); err == nil {
		t.Fatalf("findContainer(ambiguous prefix) expected error")
	}
}
