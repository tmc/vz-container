package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmc/apple/x/vzkit"
	pb "github.com/tmc/vz-container/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

func TestCommandFlagSetParseErrorsReturn(t *testing.T) {
	tests := []struct {
		name string
		cmd  func(context.Context, []string) error
		args []string
	}{
		{name: "run", cmd: cmdRun, args: []string{"-bogus"}},
		{name: "pull", cmd: cmdPull, args: []string{"-bogus"}},
		{name: "ps", cmd: cmdPS, args: []string{"-bogus"}},
		{name: "stop", cmd: cmdStop, args: []string{"-bogus"}},
		{name: "rm", cmd: cmdRemove, args: []string{"-bogus"}},
		{name: "exec", cmd: cmdExec, args: []string{"-bogus"}},
		{name: "stats", cmd: cmdStats, args: []string{"-bogus"}},
		{name: "cp", cmd: cmdCopy, args: []string{"-bogus"}},
		{name: "boot", cmd: cmdBoot, args: []string{"-bogus"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.cmd(context.Background(), tt.args); err == nil {
				t.Fatalf("%s returned nil for invalid flag", tt.name)
			}
		})
	}
}

func TestInitialProcessIDUsesContainerID(t *testing.T) {
	if got, want := initialProcessID("ctr123"), "ctr123"; got != want {
		t.Fatalf("initialProcessID = %q, want %q", got, want)
	}
}

func TestCmdBootMissingInitrdErrors(t *testing.T) {
	tmp := t.TempDir()
	kernel := filepath.Join(tmp, "vmlinuz")
	if err := os.WriteFile(kernel, []byte("kernel"), 0644); err != nil {
		t.Fatal(err)
	}
	missingInitrd := filepath.Join(tmp, "missing-initrd.img")
	err := cmdBoot(context.Background(), []string{
		"-kernel", kernel,
		"-initrd", missingInitrd,
	})
	if err == nil {
		t.Fatal("cmdBoot succeeded with missing initrd")
	}
	if !strings.Contains(err.Error(), "initrd not found") {
		t.Fatalf("cmdBoot error = %v, want initrd not found", err)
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

func TestSaveContainerStateAndStatus(t *testing.T) {
	oldDataDir := dataDir
	dataDir = t.TempDir()
	t.Cleanup(func() { dataDir = oldDataDir })

	cvm := &ContainerVM{
		ID: "cccccccccccccccccccccccccccccccc",
		Config: &ContainerConfig{
			Image:   "alpine",
			Command: []string{"/bin/sh"},
		},
		StateDir: filepath.Join(dataDir, "containers", "cccccccccccccccccccccccccccccccc"),
	}
	if err := saveContainerState(cvm); err != nil {
		t.Fatalf("saveContainerState: %v", err)
	}

	state := readContainerState(cvm.StateDir)
	if state.Status != "created" {
		t.Fatalf("Status = %q, want created", state.Status)
	}
	if state.Name != cvm.ID {
		t.Fatalf("Name = %q, want ID", state.Name)
	}
	if state.PID != os.Getpid() {
		t.Fatalf("PID = %d, want %d", state.PID, os.Getpid())
	}

	if err := saveContainerRunning(cvm, "/tmp/agent.sock", "/tmp/control.sock"); err != nil {
		t.Fatalf("saveContainerRunning: %v", err)
	}
	state = readContainerState(cvm.StateDir)
	if state.Status != "running" {
		t.Fatalf("Status = %q, want running", state.Status)
	}
	if state.AgentSocket != "/tmp/agent.sock" {
		t.Fatalf("AgentSocket = %q, want /tmp/agent.sock", state.AgentSocket)
	}
	if state.ControlSocket != "/tmp/control.sock" {
		t.Fatalf("ControlSocket = %q, want /tmp/control.sock", state.ControlSocket)
	}
	if state.StartedAt.IsZero() {
		t.Fatalf("StartedAt is zero")
	}

	if err := saveContainerStatus(cvm, "stopped"); err != nil {
		t.Fatalf("saveContainerStatus: %v", err)
	}
	state = readContainerState(cvm.StateDir)
	if state.Status != "stopped" {
		t.Fatalf("Status = %q, want stopped", state.Status)
	}
	if state.ControlSocket != "" {
		t.Fatalf("ControlSocket = %q, want empty", state.ControlSocket)
	}
	if state.AgentSocket != "" {
		t.Fatalf("AgentSocket = %q, want empty", state.AgentSocket)
	}
}

func TestCmdPSAllowsShortContainerID(t *testing.T) {
	oldDataDir := dataDir
	dataDir = t.TempDir()
	t.Cleanup(func() { dataDir = oldDataDir })

	if err := os.MkdirAll(filepath.Join(dataDir, "containers", "boot-test"), 0755); err != nil {
		t.Fatal(err)
	}

	out := captureStdout(t, func() {
		if err := cmdPS(context.Background(), []string{"-a"}); err != nil {
			t.Fatalf("cmdPS: %v", err)
		}
	})
	if !strings.Contains(out, "boot-test") {
		t.Fatalf("cmdPS output = %q, want boot-test", out)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()

	fn()

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestContainerSocketPathUsesShortTempPath(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	id := "cccccccccccccccccccccccccccccccc"
	path := containerSocketPath(id, "agent")

	if len(path) >= 100 {
		t.Fatalf("socket path length = %d, want under 100: %s", len(path), path)
	}
	if strings.Contains(path, id) {
		t.Fatalf("socket path contains full container id: %s", path)
	}
	if !strings.Contains(filepath.Base(path), shortContainerID(id)) {
		t.Fatalf("socket path = %s, want short id %s", path, shortContainerID(id))
	}
}

func TestParseStatCategories(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    []pb.StatCategory
		wantErr bool
	}{
		{
			name:  "empty means all",
			input: "",
		},
		{
			name:  "all means all",
			input: "all",
		},
		{
			name:  "selected categories",
			input: "process,memory,cpu",
			want: []pb.StatCategory{
				pb.StatCategory_STAT_CATEGORY_PROCESS,
				pb.StatCategory_STAT_CATEGORY_MEMORY,
				pb.StatCategory_STAT_CATEGORY_CPU,
			},
		},
		{
			name:  "aliases and dedupe",
			input: "block-io,block_io,memory-events,memory_events",
			want: []pb.StatCategory{
				pb.StatCategory_STAT_CATEGORY_BLOCK_IO,
				pb.StatCategory_STAT_CATEGORY_MEMORY_EVENTS,
			},
		},
		{
			name:    "unknown",
			input:   "memory,gpu",
			wantErr: true,
		},
		{
			name:    "empty member",
			input:   "memory,,cpu",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseStatCategories(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseStatCategories(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if len(got) != len(tt.want) {
				t.Fatalf("parseStatCategories(%q) length = %d, want %d", tt.input, len(got), len(tt.want))
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("parseStatCategories(%q)[%d] = %v, want %v", tt.input, i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestParseCpSpec(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		dst     string
		want    cpSpec
		wantErr bool
	}{
		{
			name: "to container",
			src:  "/tmp/file",
			dst:  "alpha:/etc/file",
			want: cpSpec{
				Direction:     cpToContainer,
				Container:     "alpha",
				HostPath:      "/tmp/file",
				ContainerPath: "/etc/file",
			},
		},
		{
			name: "from container",
			src:  "alpha:/etc/file",
			dst:  "/tmp/file",
			want: cpSpec{
				Direction:     cpFromContainer,
				Container:     "alpha",
				HostPath:      "/tmp/file",
				ContainerPath: "/etc/file",
			},
		},
		{
			name:    "two containers",
			src:     "alpha:/etc/file",
			dst:     "beta:/tmp/file",
			wantErr: true,
		},
		{
			name:    "host only",
			src:     "/tmp/a",
			dst:     "/tmp/b",
			wantErr: true,
		},
		{
			name:    "empty container",
			src:     ":/tmp/a",
			dst:     "/tmp/b",
			wantErr: true,
		},
		{
			name:    "empty container path",
			src:     "alpha:",
			dst:     "/tmp/b",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseCpSpec(tt.src, tt.dst)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseCpSpec(%q, %q) error = %v, wantErr %v", tt.src, tt.dst, err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if *got != tt.want {
				t.Fatalf("parseCpSpec(%q, %q) = %+v, want %+v", tt.src, tt.dst, *got, tt.want)
			}
		})
	}
}

func TestResolveCopyInContainerPath(t *testing.T) {
	tests := []struct {
		name        string
		hostPath    string
		target      string
		sourceIsDir bool
		stat        *pb.Stat
		statErr     error
		want        string
		wantErr     string
	}{
		{
			name:     "file into existing directory",
			hostPath: "/host/file.txt",
			target:   "/tmp/dst",
			stat:     &pb.Stat{Mode: linuxSIFDIR | 0755},
			want:     "/tmp/dst/file.txt",
		},
		{
			name:        "directory into existing directory",
			hostPath:    "/host/tree",
			target:      "/tmp/dst",
			sourceIsDir: true,
			stat:        &pb.Stat{Mode: linuxSIFDIR | 0755},
			want:        "/tmp/dst/tree",
		},
		{
			name:     "file to missing non-directory path",
			hostPath: "/host/file.txt",
			target:   "/tmp/file.txt",
			statErr:  os.ErrNotExist,
			want:     "/tmp/file.txt",
		},
		{
			name:     "file to missing non-directory path rpc not found",
			hostPath: "/host/file.txt",
			target:   "/tmp/file.txt",
			statErr:  status.Error(codes.NotFound, "stat: path not found"),
			want:     "/tmp/file.txt",
		},
		{
			name:        "directory to missing directory path",
			hostPath:    "/host/tree",
			target:      "/tmp/new-tree/",
			sourceIsDir: true,
			statErr:     os.ErrNotExist,
			want:        "/tmp/new-tree/",
		},
		{
			name:     "file to missing directory path",
			hostPath: "/host/file.txt",
			target:   "/tmp/missing/",
			statErr:  os.ErrNotExist,
			wantErr:  "destination directory does not exist",
		},
		{
			name:        "directory over existing file",
			hostPath:    "/host/tree",
			target:      "/tmp/file",
			sourceIsDir: true,
			stat:        &pb.Stat{Mode: 0100644},
			wantErr:     "cannot copy directory over existing file",
		},
		{
			name:     "stat permission error",
			hostPath: "/host/file.txt",
			target:   "/tmp/file.txt",
			statErr:  os.ErrPermission,
			wantErr:  "stat destination",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveCopyInContainerPath(context.Background(), fakeGuestStatter{
				stat: tt.stat,
				err:  tt.statErr,
			}, tt.hostPath, tt.target, tt.sourceIsDir)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("resolveCopyInContainerPath error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveCopyInContainerPath: %v", err)
			}
			if got != tt.want {
				t.Fatalf("resolveCopyInContainerPath = %q, want %q", got, tt.want)
			}
		})
	}
}

type fakeGuestStatter struct {
	stat *pb.Stat
	err  error
}

func (s fakeGuestStatter) Stat(context.Context, string) (*pb.Stat, error) {
	return s.stat, s.err
}

func TestParseDNSNameservers(t *testing.T) {
	if _, err := parseDNSNameservers([]string{"1.1.1.1", "2606:4700:4700::1111"}); err != nil {
		t.Fatalf("parseDNSNameservers valid: %v", err)
	}
	if _, err := parseDNSNameservers([]string{"not-an-ip"}); err == nil {
		t.Fatalf("parseDNSNameservers invalid succeeded")
	}
}

func TestParseHostEntries(t *testing.T) {
	got, err := parseHostEntries([]string{"db:10.0.0.2", "v6:fd00::1"})
	if err != nil {
		t.Fatalf("parseHostEntries valid: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0].IpAddress != "10.0.0.2" || got[0].Hostnames[0] != "db" {
		t.Fatalf("first entry = %+v", got[0])
	}
	if got[1].IpAddress != "fd00::1" || got[1].Hostnames[0] != "v6" {
		t.Fatalf("second entry = %+v", got[1])
	}
	if _, err := parseHostEntries([]string{"missing-ip:"}); err == nil {
		t.Fatalf("parseHostEntries invalid succeeded")
	}
}

func TestParseSysctls(t *testing.T) {
	got, err := parseSysctls([]string{"net.ipv4.ip_forward=1", "kernel.domainname="})
	if err != nil {
		t.Fatalf("parseSysctls valid: %v", err)
	}
	if got["net.ipv4.ip_forward"] != "1" {
		t.Fatalf("ip_forward = %q, want 1", got["net.ipv4.ip_forward"])
	}
	if _, ok := got["kernel.domainname"]; !ok {
		t.Fatalf("kernel.domainname missing")
	}
	if _, err := parseSysctls([]string{"broken"}); err == nil {
		t.Fatalf("parseSysctls invalid succeeded")
	}
}

func TestValidateHostname(t *testing.T) {
	for _, name := range []string{"container", "web-1", "web-1.example.test"} {
		if err := validateHostname(name); err != nil {
			t.Fatalf("validateHostname(%q): %v", name, err)
		}
	}
	for _, name := range []string{"-bad", "bad-", "bad_name", "" + strings.Repeat("a", 64)} {
		if err := validateHostname(name); err == nil {
			t.Fatalf("validateHostname(%q) succeeded", name)
		}
	}
}

func TestParseRunNetwork(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    vzkit.NetworkMode
		wantErr bool
	}{
		{name: "default", input: "", want: vzkit.NetworkModeNAT},
		{name: "nat", input: "nat", want: vzkit.NetworkModeNAT},
		{name: "none", input: "none", want: vzkit.NetworkModeNone},
		{name: "host only", input: "host-only", want: vzkit.NetworkModeHostOnly},
		{name: "bridged", input: "bridged:en0", want: vzkit.NetworkModeBridged},
		{name: "invalid", input: "bogus", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseRunNetwork(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseRunNetwork(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if got.Mode != tt.want {
				t.Fatalf("parseRunNetwork(%q).Mode = %q, want %q", tt.input, got.Mode, tt.want)
			}
		})
	}
}

func TestParseOCIPlatform(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    OCIPlatform
		wantErr bool
	}{
		{name: "default", input: "", want: OCIPlatform{OS: "linux", Architecture: "arm64"}},
		{name: "arm64", input: "linux/arm64", want: OCIPlatform{OS: "linux", Architecture: "arm64"}},
		{name: "amd64", input: "linux/amd64", want: OCIPlatform{OS: "linux", Architecture: "amd64"}},
		{name: "bad os", input: "darwin/arm64", wantErr: true},
		{name: "bad arch", input: "linux/386", wantErr: true},
		{name: "bad shape", input: "linux", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseOCIPlatform(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseOCIPlatform(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if got != tt.want {
				t.Fatalf("parseOCIPlatform(%q) = %+v, want %+v", tt.input, got, tt.want)
			}
		})
	}
}

func TestNewContainerConfigKeepsOCIRuntimePath(t *testing.T) {
	cfg, err := newContainerConfig(&RunConfig{
		Image:      "alpine",
		Platform:   "linux/arm64",
		Network:    "nat",
		RootFS:     "dir",
		OCIRuntime: "/usr/bin/runc",
	})
	if err != nil {
		t.Fatalf("newContainerConfig: %v", err)
	}
	if got, want := cfg.OCIRuntime, "/usr/bin/runc"; got != want {
		t.Fatalf("OCIRuntime = %q, want %q", got, want)
	}
}

func TestSelectPlatformManifest(t *testing.T) {
	index := &OCIIndex{Manifests: []OCIIndexManifest{
		{Digest: "sha256:arm", Platform: &OCIPlatform{OS: "linux", Architecture: "arm64"}},
		{Digest: "sha256:amd", Platform: &OCIPlatform{OS: "linux", Architecture: "amd64"}},
	}}

	client := NewOCIClient(t.TempDir())
	client.SetPlatform(OCIPlatform{OS: "linux", Architecture: "amd64"})
	if got := client.selectPlatformManifest(index); got != "sha256:amd" {
		t.Fatalf("selectPlatformManifest amd64 = %q", got)
	}

	client.SetPlatform(OCIPlatform{OS: "linux", Architecture: "arm64"})
	if got := client.selectPlatformManifest(index); got != "sha256:arm" {
		t.Fatalf("selectPlatformManifest arm64 = %q", got)
	}
}

func TestIsContainerAlive(t *testing.T) {
	if !isContainerAlive(os.Getpid()) {
		t.Errorf("isContainerAlive(self) = false, want true")
	}
	tests := []struct {
		name string
		pid  int
	}{
		{"dead", 0x7FFFFFFE},
		{"zero", 0},
		{"negative", -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if isContainerAlive(tt.pid) {
				t.Errorf("isContainerAlive(%d) = true, want false", tt.pid)
			}
		})
	}
}

func TestShortDigest(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"sha256:0123456789abcdef0000", "0123456789ab"},
		{"sha256:abc", "abc"},
		{"deadbeefcafebabe", "deadbeefcafe"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := shortDigest(tt.in); got != tt.want {
			t.Errorf("shortDigest(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestListCachedImages(t *testing.T) {
	cacheDir := t.TempDir()

	// empty cache: no images dir yet
	imgs, err := listCachedImages(cacheDir)
	if err != nil {
		t.Fatalf("listCachedImages(empty) error = %v", err)
	}
	if len(imgs) != 0 {
		t.Fatalf("listCachedImages(empty) = %d images, want 0", len(imgs))
	}

	// seed two images
	seed := func(repo, osArch, configDigest string, layerSizes ...int64) {
		dir := filepath.Join(cacheDir, "images", repo, osArch)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		m := OCIManifest{Config: OCIDescriptor{Digest: configDigest}}
		for _, s := range layerSizes {
			m.Layers = append(m.Layers, OCIDescriptor{Size: s})
		}
		data, _ := json.Marshal(m)
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	seed("library/alpine", "linux-arm64", "sha256:aaaa1111bbbb2222", 100, 200)
	seed("library/busybox", "linux-arm64", "sha256:cccc3333", 50)

	imgs, err = listCachedImages(cacheDir)
	if err != nil {
		t.Fatalf("listCachedImages error = %v", err)
	}
	if len(imgs) != 2 {
		t.Fatalf("listCachedImages = %d images, want 2", len(imgs))
	}
	// sorted by repository
	if imgs[0].Repository != "library/alpine" || imgs[1].Repository != "library/busybox" {
		t.Errorf("not sorted: %q, %q", imgs[0].Repository, imgs[1].Repository)
	}
	if imgs[0].ImageID != "aaaa1111bbbb" {
		t.Errorf("ImageID = %q, want aaaa1111bbbb", imgs[0].ImageID)
	}
	if imgs[0].Size != 300 {
		t.Errorf("Size = %d, want 300", imgs[0].Size)
	}
	if imgs[0].OS != "linux" || imgs[0].Arch != "arm64" {
		t.Errorf("OS/Arch = %q/%q, want linux/arm64", imgs[0].OS, imgs[0].Arch)
	}
}
