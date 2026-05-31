package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	osexec "os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/tmc/vz-container/internal/tarcopy"
	pb "github.com/tmc/vz-container/proto"
	"google.golang.org/protobuf/encoding/protojson"
)

// RunConfig holds configuration for running a container.
type RunConfig struct {
	Image       string
	Command     []string
	Ports       []string // host:container port mappings
	Volumes     []string // host:container:options volume mounts
	Env         []string // KEY=value environment variables
	DNS         []string // DNS nameservers
	AddHosts    []string // hostname:ip hosts entries
	Sysctls     []string // KEY=value sysctl settings
	Memory      uint64   // memory in MB
	CPUs        uint     // number of CPUs
	Name        string   // container name
	Hostname    string   // guest hostname
	Network     string   // VZ network mode
	Platform    string   // image platform (linux/arm64 or linux/amd64)
	RootFS      string   // rootfs mode: dir (default) or ext4
	OCIRuntime  string   // OCI runtime path inside the guest
	Detach      bool     // run in background
	TTY         bool     // allocate pseudo-TTY
	Interactive bool     // keep stdin open
}

func commandFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func cmdRun(ctx context.Context, args []string) error {
	fs := commandFlagSet("run")

	var cfg RunConfig
	var ports, volumes, envVars, dns, addHosts, sysctls multiFlag

	fs.Var(&ports, "p", "port mapping (host:container)")
	fs.Var(&volumes, "v", "volume mount (host:container[:ro])")
	fs.Var(&envVars, "e", "environment variable (KEY=value)")
	fs.Var(&dns, "dns", "DNS nameserver")
	fs.Var(&addHosts, "add-host", "add host entry (hostname:ip)")
	fs.Var(&sysctls, "sysctl", "sysctl setting (key=value)")
	fs.Uint64Var(&cfg.Memory, "m", 512, "memory in MB")
	fs.UintVar(&cfg.CPUs, "c", 1, "number of CPUs")
	fs.StringVar(&cfg.Name, "name", "", "container name")
	fs.StringVar(&cfg.Hostname, "hostname", "", "container hostname")
	fs.StringVar(&cfg.Network, "net", "nat", "network mode (nat,bridged:IFACE,host-only,vmnet,none)")
	fs.StringVar(&cfg.Network, "network", "nat", "network mode (alias for -net)")
	fs.StringVar(&cfg.Platform, "platform", "linux/arm64", "image platform (linux/arm64 or linux/amd64)")
	fs.StringVar(&cfg.RootFS, "rootfs", "dir", "rootfs mode: dir (virtiofs share) or ext4 (block device)")
	fs.StringVar(&cfg.OCIRuntime, "oci-runtime-path", "", "OCI runtime path inside the guest")
	fs.BoolVar(&cfg.Detach, "d", false, "run in background")
	fs.BoolVar(&cfg.TTY, "t", false, "allocate pseudo-TTY")
	fs.BoolVar(&cfg.Interactive, "i", false, "keep stdin open")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() < 1 {
		return fmt.Errorf("usage: vz-container run [flags] IMAGE [CMD...]")
	}

	cfg.Image = fs.Arg(0)
	cfg.Command = fs.Args()[1:]
	cfg.Ports = ports
	cfg.Volumes = volumes
	cfg.Env = envVars
	cfg.DNS = dns
	cfg.AddHosts = addHosts
	cfg.Sysctls = sysctls
	if _, err := newContainerConfig(&cfg); err != nil {
		return err
	}

	// Default command for interactive
	if len(cfg.Command) == 0 && cfg.Interactive {
		cfg.Command = []string{"/bin/sh"}
	}

	if cfg.Detach && os.Getenv("VZ_CONTAINER_DAEMON") != "1" {
		return startDetachedContainer()
	}

	return runContainer(ctx, &cfg)
}

func startDetachedContainer() error {
	containerID := generateID()
	containerDir := filepath.Join(dataDir, "containers", containerID)
	if err := os.MkdirAll(containerDir, 0755); err != nil {
		return fmt.Errorf("create container directory: %w", err)
	}

	logPath := filepath.Join(containerDir, "daemon.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("open daemon log: %w", err)
	}
	defer logFile.Close()

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return fmt.Errorf("open devnull: %w", err)
	}
	defer devNull.Close()

	cmd := osexec.Command(os.Args[0], os.Args[1:]...)
	cmd.Stdin = devNull
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = append(os.Environ(),
		"VZ_CONTAINER_DAEMON=1",
		"VZ_CONTAINER_ID="+containerID,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start detached owner: %w", err)
	}

	fmt.Printf("Container ID: %s\n", containerID)
	fmt.Printf("Daemon log: %s\n", logPath)
	return nil
}

func cmdPull(ctx context.Context, args []string) error {
	fs := commandFlagSet("pull")
	var rootfsSizeMB int64
	var platformFlag string
	fs.Int64Var(&rootfsSizeMB, "size", 2048, "rootfs size in MB")
	fs.StringVar(&platformFlag, "platform", "linux/arm64", "image platform (linux/arm64 or linux/amd64)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() < 1 {
		return fmt.Errorf("usage: vz-container pull [flags] IMAGE")
	}

	imageRef := fs.Arg(0)
	logf("Pulling image: %s", imageRef)

	// Parse the image reference
	ref, err := parseImageRef(imageRef)
	if err != nil {
		return fmt.Errorf("invalid image reference: %w", err)
	}
	platform, err := parseOCIPlatform(platformFlag)
	if err != nil {
		return err
	}

	fmt.Printf("Pulling %s/%s:%s (%s/%s)\n", ref.Registry, ref.Repository, ref.Tag, platform.OS, platform.Architecture)

	// Create OCI client with cache directory
	cacheDir := filepath.Join(dataDir, "cache")
	ociClient := NewOCIClient(cacheDir)
	ociClient.SetPlatform(platform)

	// Pull the image
	fmt.Println("Fetching image layers...")
	pulledImage, err := ociClient.PullImage(ctx, ref)
	if err != nil {
		return fmt.Errorf("pull image: %w", err)
	}

	fmt.Printf("Image pulled: %d layers\n", len(pulledImage.LayerPaths))

	// Build rootfs (unpack layers)
	fmt.Println("Unpacking rootfs...")
	rootfsPath := filepath.Join(pulledImage.ImageDir, "rootfs")

	if err := BuildRootfs(ctx, pulledImage.LayerPaths, rootfsPath); err != nil {
		return fmt.Errorf("build rootfs: %w", err)
	}

	fmt.Printf("Image ready: %s\n", rootfsPath)
	fmt.Printf("  Repository: %s\n", ref.Repository)
	fmt.Printf("  Tag: %s\n", ref.Tag)
	fmt.Printf("  Architecture: %s/%s\n", pulledImage.Config.OS, pulledImage.Config.Architecture)

	return nil
}

func cmdImages(ctx context.Context, args []string) error {
	images, err := listCachedImages(filepath.Join(dataDir, "cache"))
	if err != nil {
		return fmt.Errorf("list images: %w", err)
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "REPOSITORY\tTAG\tIMAGE ID\tSIZE")
	for _, img := range images {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", img.Repository, img.Tag, img.ImageID, formatBytes(uint64(img.Size)))
	}
	return w.Flush()
}

// ImageInfo describes a cached OCI image for the images listing.
type ImageInfo struct {
	Repository string
	Tag        string
	OS         string
	Arch       string
	ImageID    string // short config digest (Docker convention)
	Size       int64  // sum of layer blob sizes
}

// listCachedImages reads the cached images under cacheDir/images, parsing each
// manifest.json for the image ID (config digest) and total layer size. The
// per-image directory layout is images/<repo...>/<os>-<arch>/manifest.json.
func listCachedImages(cacheDir string) ([]*ImageInfo, error) {
	imagesDir := filepath.Join(cacheDir, "images")
	var images []*ImageInfo
	err := filepath.WalkDir(imagesDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && p == imagesDir {
				return filepath.SkipAll // no images pulled yet
			}
			return err
		}
		if d.IsDir() || d.Name() != "manifest.json" {
			return nil
		}
		platformDir := filepath.Dir(p)       // .../<repo>/<os>-<arch>
		osArch := filepath.Base(platformDir) // <os>-<arch>
		repo := filepath.Dir(platformDir)    // .../<repo>
		rel, relErr := filepath.Rel(imagesDir, repo)
		if relErr != nil {
			rel = filepath.Base(repo)
		}
		info := &ImageInfo{Repository: filepath.ToSlash(rel), Tag: "latest"}
		if osName, arch, ok := strings.Cut(osArch, "-"); ok {
			info.OS, info.Arch = osName, arch
		}

		data, readErr := os.ReadFile(p)
		if readErr != nil {
			logf("Warning: read %s: %v", p, readErr)
			return nil
		}
		var m OCIManifest
		if err := json.Unmarshal(data, &m); err != nil {
			logf("Warning: parse %s: %v", p, err)
			return nil
		}
		info.ImageID = shortDigest(m.Config.Digest)
		for _, layer := range m.Layers {
			info.Size += layer.Size
		}
		images = append(images, info)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(images, func(i, j int) bool {
		if images[i].Repository != images[j].Repository {
			return images[i].Repository < images[j].Repository
		}
		return images[i].OS+images[i].Arch < images[j].OS+images[j].Arch
	})
	return images, nil
}

// shortDigest returns the leading hex of a sha256:-prefixed digest.
func shortDigest(digest string) string {
	hex := strings.TrimPrefix(digest, "sha256:")
	if len(hex) > 12 {
		return hex[:12]
	}
	return hex
}

// isContainerAlive reports whether pid names a live process. On Darwin
// os.FindProcess always succeeds, so liveness is probed with signal 0.
func isContainerAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func cmdPS(ctx context.Context, args []string) error {
	fs := commandFlagSet("ps")
	all := fs.Bool("a", false, "show all containers (including stopped)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	containersDir := filepath.Join(dataDir, "containers")

	if _, err := os.Stat(containersDir); os.IsNotExist(err) {
		fmt.Println("CONTAINER ID   IMAGE     COMMAND   STATUS    NAMES")
		return nil
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "CONTAINER ID\tIMAGE\tCOMMAND\tSTATUS\tNAMES")

	entries, err := os.ReadDir(containersDir)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		state := readContainerState(filepath.Join(containersDir, entry.Name()))

		// A container marked running whose owner process has died is actually
		// stopped; correct the recorded status so ps reflects reality.
		if state.Status == "running" && !isContainerAlive(state.PID) {
			state.Status = "stopped"
			if err := saveContainerStateToFile(state); err != nil {
				logf("Warning: could not persist stopped status for %s: %v", shortContainerID(state.ID), err)
			}
		}

		if !*all && state.Status != "running" {
			continue
		}

		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n",
			shortContainerID(state.ID),
			state.Image,
			truncate(strings.Join(state.Command, " "), 20),
			state.Status,
			state.Name,
		)
	}

	return w.Flush()
}

func cmdStop(ctx context.Context, args []string) error {
	fs := commandFlagSet("stop")
	timeout := fs.Int("t", 10, "timeout in seconds before force kill")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() < 1 {
		return fmt.Errorf("usage: vz-container stop [-t TIMEOUT] CONTAINER")
	}

	containerID := fs.Arg(0)
	logf("Stopping container: %s (timeout=%ds)", containerID, *timeout)

	// Find container by ID/name prefix
	container, err := findContainer(containerID)
	if err != nil {
		return err
	}

	fmt.Printf("Stopping container %s...\n", shortContainerID(container.ID))

	// Update state
	container.Status = "stopping"
	if err := saveContainerStateToFile(container); err != nil {
		logf("Warning: could not save state: %v", err)
	}

	// If we have a PID, send SIGTERM first, then SIGKILL after timeout
	if container.PID > 0 {
		// Send SIGTERM
		proc, err := os.FindProcess(container.PID)
		if err == nil {
			proc.Signal(os.Interrupt)

			// Wait for process to exit or timeout
			done := make(chan struct{})
			go func() {
				proc.Wait()
				close(done)
			}()

			select {
			case <-done:
				// Process exited gracefully
			case <-time.After(time.Duration(*timeout) * time.Second):
				// Force kill
				proc.Kill()
			}
		}
	}

	// Update state to stopped
	container.Status = "stopped"
	if err := saveContainerStateToFile(container); err != nil {
		logf("Warning: could not save state: %v", err)
	}

	fmt.Printf("Container %s stopped\n", shortContainerID(container.ID))
	return nil
}

func cmdRemove(ctx context.Context, args []string) error {
	fs := commandFlagSet("rm")
	force := fs.Bool("f", false, "force remove (stop if running)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() < 1 {
		return fmt.Errorf("usage: vz-container rm [-f] CONTAINER")
	}

	containerID := fs.Arg(0)
	logf("Removing container: %s (force=%v)", containerID, *force)

	// Find container by ID/name prefix
	container, err := findContainer(containerID)
	if err != nil {
		return err
	}

	// Check if running
	if container.Status == "running" {
		if !*force {
			return fmt.Errorf("container %s is running; use -f to force remove", shortContainerID(container.ID))
		}
		// Force stop
		if container.PID > 0 {
			if proc, err := os.FindProcess(container.PID); err == nil {
				proc.Kill()
			}
		}
	}

	fmt.Printf("Removing container %s...\n", shortContainerID(container.ID))

	// Remove container directory
	containerDir := filepath.Join(dataDir, "containers", container.ID)
	if err := os.RemoveAll(containerDir); err != nil {
		return fmt.Errorf("remove container directory: %w", err)
	}

	fmt.Printf("Container %s removed\n", shortContainerID(container.ID))
	return nil
}

// multiFlag allows a flag to be specified multiple times.
type multiFlag []string

func (f *multiFlag) String() string {
	return strings.Join(*f, ",")
}

func (f *multiFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

// ImageRef represents a parsed image reference.
type ImageRef struct {
	Registry   string
	Repository string
	Tag        string
	Digest     string
}

func parseImageRef(ref string) (*ImageRef, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, fmt.Errorf("empty image reference")
	}

	ir := &ImageRef{
		Registry: "docker.io",
		Tag:      "latest",
	}

	// Handle digest
	if idx := strings.Index(ref, "@"); idx != -1 {
		ir.Digest = ref[idx+1:]
		ref = ref[:idx]
		ir.Tag = "" // digest takes precedence
		if ir.Digest == "" {
			return nil, fmt.Errorf("empty image digest")
		}
	}

	// Handle tag
	if idx := strings.LastIndex(ref, ":"); idx != -1 {
		// Make sure it's not part of a port number
		afterColon := ref[idx+1:]
		if !strings.Contains(afterColon, "/") {
			if afterColon == "" {
				return nil, fmt.Errorf("empty image tag")
			}
			ir.Tag = afterColon
			ref = ref[:idx]
		}
	}

	// Handle registry
	if strings.Contains(ref, ".") || strings.Contains(ref, ":") {
		parts := strings.SplitN(ref, "/", 2)
		if len(parts) == 2 {
			ir.Registry = parts[0]
			ref = parts[1]
		}
	}

	// Handle library prefix for Docker Hub
	if ir.Registry == "docker.io" && !strings.Contains(ref, "/") {
		ref = "library/" + ref
	}

	ir.Repository = ref

	if ir.Repository == "" {
		return nil, fmt.Errorf("empty repository name")
	}
	if strings.HasPrefix(ir.Repository, "/") || strings.HasSuffix(ir.Repository, "/") {
		return nil, fmt.Errorf("invalid repository name: %q", ir.Repository)
	}
	if strings.Contains(ir.Repository, "//") {
		return nil, fmt.Errorf("invalid repository name: %q", ir.Repository)
	}

	return ir, nil
}

// ContainerState holds container state information.
type ContainerState struct {
	ID            string
	Name          string
	Image         string
	Command       []string
	Status        string
	CreatedAt     time.Time
	StartedAt     time.Time
	PID           int    // VM PID
	AgentSocket   string // host relay to the guest agent GRPC socket
	ControlSocket string // host owner control socket for exec
}

func readContainerState(dir string) *ContainerState {
	state := &ContainerState{
		ID:      filepath.Base(dir),
		Name:    filepath.Base(dir),
		Image:   "unknown",
		Command: []string{"/bin/sh"},
		Status:  "stopped",
	}

	// Try to read state from state.json
	statePath := filepath.Join(dir, "state.json")
	data, err := os.ReadFile(statePath)
	if err != nil {
		return state
	}

	if err := json.Unmarshal(data, state); err != nil {
		return state
	}

	return state
}

// findContainer finds a container by ID or name prefix.
func findContainer(idOrName string) (*ContainerState, error) {
	containersDir := filepath.Join(dataDir, "containers")

	entries, err := os.ReadDir(containersDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("container not found: %s", idOrName)
		}
		return nil, err
	}

	// Search for matching container
	var matches []*ContainerState
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		containerDir := filepath.Join(containersDir, entry.Name())
		state := readContainerState(containerDir)

		// Match by full ID, ID prefix, or name
		if state.ID == idOrName ||
			strings.HasPrefix(state.ID, idOrName) ||
			state.Name == idOrName {
			matches = append(matches, state)
		}
	}

	if len(matches) == 0 {
		return nil, fmt.Errorf("container not found: %s", idOrName)
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("multiple containers match: %s", idOrName)
	}

	return matches[0], nil
}

// saveContainerStateToFile saves container state to state.json.
func saveContainerStateToFile(state *ContainerState) error {
	containerDir := filepath.Join(dataDir, "containers", state.ID)
	if err := os.MkdirAll(containerDir, 0755); err != nil {
		return err
	}

	statePath := filepath.Join(containerDir, "state.json")
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(statePath, data, 0644)
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}

func shortContainerID(id string) string {
	if len(id) <= 12 {
		return id
	}
	return id[:12]
}

func requireContainerSocket(state *ContainerState, op, socket string) error {
	id := shortContainerID(state.ID)
	if socket == "" {
		return fmt.Errorf("%s requires a host control socket for container %s", op, id)
	}
	return nil
}

func dialContainerAgent(ctx context.Context, state *ContainerState, op string) (*AgentClient, error) {
	if err := requireContainerSocket(state, op, state.AgentSocket); err != nil {
		return nil, err
	}
	agent, err := DialAgentSocket(ctx, state.AgentSocket)
	if err != nil {
		return nil, fmt.Errorf("dial %s control socket: %w", op, err)
	}
	return agent, nil
}

var statCategoryNames = map[string]pb.StatCategory{
	"process":       pb.StatCategory_STAT_CATEGORY_PROCESS,
	"memory":        pb.StatCategory_STAT_CATEGORY_MEMORY,
	"cpu":           pb.StatCategory_STAT_CATEGORY_CPU,
	"blockio":       pb.StatCategory_STAT_CATEGORY_BLOCK_IO,
	"block-io":      pb.StatCategory_STAT_CATEGORY_BLOCK_IO,
	"block_io":      pb.StatCategory_STAT_CATEGORY_BLOCK_IO,
	"network":       pb.StatCategory_STAT_CATEGORY_NETWORK,
	"memoryevents":  pb.StatCategory_STAT_CATEGORY_MEMORY_EVENTS,
	"memory-events": pb.StatCategory_STAT_CATEGORY_MEMORY_EVENTS,
	"memory_events": pb.StatCategory_STAT_CATEGORY_MEMORY_EVENTS,
}

func parseStatCategories(s string) ([]pb.StatCategory, error) {
	if strings.TrimSpace(s) == "" || strings.EqualFold(strings.TrimSpace(s), "all") {
		return nil, nil
	}

	var categories []pb.StatCategory
	seen := make(map[pb.StatCategory]bool)
	for _, part := range strings.Split(s, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" {
			return nil, fmt.Errorf("empty stats category")
		}
		category, ok := statCategoryNames[name]
		if !ok {
			return nil, fmt.Errorf("unknown stats category: %s", part)
		}
		if !seen[category] {
			categories = append(categories, category)
			seen[category] = true
		}
	}
	return categories, nil
}

type cpDirection int

const (
	cpToContainer cpDirection = iota
	cpFromContainer
)

type cpSpec struct {
	Direction     cpDirection
	Container     string
	HostPath      string
	ContainerPath string
}

func parseCpSpec(src, dst string) (*cpSpec, error) {
	srcContainer, srcPath, srcOK, err := splitContainerPath(src)
	if err != nil {
		return nil, fmt.Errorf("source: %w", err)
	}
	dstContainer, dstPath, dstOK, err := splitContainerPath(dst)
	if err != nil {
		return nil, fmt.Errorf("destination: %w", err)
	}

	switch {
	case srcOK && dstOK:
		return nil, fmt.Errorf("copy between containers is not supported")
	case !srcOK && !dstOK:
		return nil, fmt.Errorf("one path must be CONTAINER:PATH")
	case srcOK:
		return &cpSpec{
			Direction:     cpFromContainer,
			Container:     srcContainer,
			HostPath:      dst,
			ContainerPath: srcPath,
		}, nil
	default:
		return &cpSpec{
			Direction:     cpToContainer,
			Container:     dstContainer,
			HostPath:      src,
			ContainerPath: dstPath,
		}, nil
	}
}

func splitContainerPath(s string) (container, path string, ok bool, err error) {
	i := strings.IndexByte(s, ':')
	if i < 0 {
		return "", "", false, nil
	}
	container, path = s[:i], s[i+1:]
	if container == "" || path == "" {
		return "", "", false, fmt.Errorf("invalid container path: %s", s)
	}
	return container, path, true, nil
}

func parseDNSNameservers(values []string) ([]string, error) {
	for _, value := range values {
		if _, err := netip.ParseAddr(value); err != nil {
			return nil, fmt.Errorf("invalid DNS nameserver %q: %w", value, err)
		}
	}
	return values, nil
}

func parseHostEntries(values []string) ([]*pb.ConfigureHostsRequest_HostsEntry, error) {
	var entries []*pb.ConfigureHostsRequest_HostsEntry
	for _, value := range values {
		host, ip, ok := strings.Cut(value, ":")
		if !ok || host == "" || ip == "" {
			return nil, fmt.Errorf("invalid host entry %q (expected hostname:ip)", value)
		}
		if _, err := netip.ParseAddr(ip); err != nil {
			return nil, fmt.Errorf("invalid host entry IP %q: %w", ip, err)
		}
		entries = append(entries, &pb.ConfigureHostsRequest_HostsEntry{
			IpAddress: ip,
			Hostnames: []string{host},
		})
	}
	return entries, nil
}

func parseSysctls(values []string) (map[string]string, error) {
	settings := make(map[string]string, len(values))
	for _, value := range values {
		key, val, ok := strings.Cut(value, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("invalid sysctl %q (expected key=value)", value)
		}
		settings[key] = val
	}
	return settings, nil
}

func validateHostname(name string) error {
	if name == "" {
		return nil
	}
	if len(name) > 253 {
		return fmt.Errorf("hostname too long")
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 {
			return fmt.Errorf("invalid hostname: %s", name)
		}
		for i, r := range label {
			ok := r >= 'a' && r <= 'z' ||
				r >= 'A' && r <= 'Z' ||
				r >= '0' && r <= '9' ||
				r == '-'
			if !ok || (r == '-' && (i == 0 || i == len(label)-1)) {
				return fmt.Errorf("invalid hostname: %s", name)
			}
		}
	}
	return nil
}

// cmdExec executes a command in a running container.
func cmdExec(ctx context.Context, args []string) error {
	fs := commandFlagSet("exec")

	var tty bool
	var interactive bool
	var envVars multiFlag

	fs.BoolVar(&tty, "t", false, "allocate pseudo-TTY")
	fs.BoolVar(&interactive, "i", false, "keep stdin open")
	fs.Var(&envVars, "e", "environment variable (KEY=value)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() < 2 {
		return fmt.Errorf("usage: vz-container exec [flags] CONTAINER CMD [ARGS...]")
	}

	containerID := fs.Arg(0)
	command := fs.Args()[1:]

	logf("Executing in container %s: %v", containerID, command)

	container, err := findContainer(containerID)
	if err != nil {
		return err
	}
	if container.Status != "running" {
		return fmt.Errorf("container %s is not running", shortContainerID(container.ID))
	}

	_ = ctx
	_ = tty
	_ = interactive
	_ = envVars
	_ = command
	if err := requireContainerSocket(container, "exec", container.ControlSocket); err != nil {
		return err
	}
	return runExecControl(ctx, container, command, []string(envVars), tty, interactive)
}

// cmdStats prints resource statistics for running containers.
func cmdStats(ctx context.Context, args []string) error {
	fs := commandFlagSet("stats")
	categoriesFlag := fs.String("categories", "", "comma-separated categories (process,memory,cpu,blockio,network,memory-events)")
	jsonOutput := fs.Bool("json", false, "write JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: vz-container stats [flags] CONTAINER...")
	}

	categories, err := parseStatCategories(*categoriesFlag)
	if err != nil {
		return err
	}

	var allStats []*pb.ContainerStats
	var w *tabwriter.Writer
	if !*jsonOutput {
		w = tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
		fmt.Fprintln(w, "CONTAINER ID\tPIDS\tMEM USAGE\tCPU USEC\tNET RX\tNET TX")
	}
	for _, arg := range fs.Args() {
		state, err := findContainer(arg)
		if err != nil {
			return err
		}
		if state.Status != "running" {
			return fmt.Errorf("container %s is not running", shortContainerID(state.ID))
		}

		agent, err := dialContainerAgent(ctx, state, "stats")
		if err != nil {
			return err
		}
		stats, err := agent.ContainerStatistics(ctx, []string{state.ID}, categories)
		closeErr := agent.Close()
		if err != nil {
			return fmt.Errorf("stats %s: %w", shortContainerID(state.ID), err)
		}
		if closeErr != nil {
			return fmt.Errorf("close stats connection: %w", closeErr)
		}
		if len(stats) == 0 {
			return fmt.Errorf("stats %s: no data", shortContainerID(state.ID))
		}
		allStats = append(allStats, stats[0])
		if !*jsonOutput {
			printContainerStats(w, stats[0])
		}
	}

	if *jsonOutput {
		data, err := protojson.MarshalOptions{
			Multiline: true,
			Indent:    "  ",
		}.Marshal(&pb.ContainerStatisticsResponse{Containers: allStats})
		if err != nil {
			return fmt.Errorf("marshal stats: %w", err)
		}
		fmt.Println(string(data))
		return nil
	}
	return w.Flush()
}

// cmdCopy copies files between the host and a running container.
func cmdCopy(ctx context.Context, args []string) error {
	fs := commandFlagSet("cp")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: vz-container cp SRC DEST")
	}

	spec, err := parseCpSpec(fs.Arg(0), fs.Arg(1))
	if err != nil {
		return err
	}
	container, err := findContainer(spec.Container)
	if err != nil {
		return err
	}
	if container.Status != "running" {
		return fmt.Errorf("container %s is not running", shortContainerID(container.ID))
	}

	agent, err := dialContainerAgent(ctx, container, "cp")
	if err != nil {
		return err
	}
	defer agent.Close()

	switch spec.Direction {
	case cpToContainer:
		return copyIntoContainer(ctx, agent, container, spec)
	case cpFromContainer:
		if container.ControlSocket != "" {
			return copyFromContainerControl(ctx, container, spec)
		}
		return copyFromContainer(ctx, agent, spec)
	default:
		return fmt.Errorf("unknown copy direction")
	}
}

func printContainerStats(w *tabwriter.Writer, stats *pb.ContainerStats) {
	var pids uint64
	if stats.Process != nil {
		pids = stats.Process.Current
	}
	var mem string
	if stats.Memory != nil {
		mem = formatBytes(stats.Memory.UsageBytes)
	} else {
		mem = "-"
	}
	var cpu uint64
	if stats.Cpu != nil {
		cpu = stats.Cpu.UsageUsec
	}
	var rx, tx uint64
	for _, n := range stats.Networks {
		rx += n.ReceivedBytes
		tx += n.TransmittedBytes
	}
	fmt.Fprintf(w, "%s\t%d\t%s\t%d\t%s\t%s\n",
		shortContainerID(stats.ContainerId),
		pids,
		mem,
		cpu,
		formatBytes(rx),
		formatBytes(tx),
	)
}

func formatBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	value := float64(n)
	for _, suffix := range []string{"KiB", "MiB", "GiB", "TiB"} {
		value /= unit
		if value < unit {
			return fmt.Sprintf("%.1f%s", value, suffix)
		}
	}
	return fmt.Sprintf("%.1fPiB", value/unit)
}

func copyIntoContainer(ctx context.Context, agent *AgentClient, state *ContainerState, spec *cpSpec) error {
	info, err := os.Stat(spec.HostPath)
	if err != nil {
		return fmt.Errorf("stat source: %w", err)
	}

	target, err := resolveCopyInContainerPath(ctx, agent, spec.HostPath, spec.ContainerPath, info.IsDir())
	if err != nil {
		return err
	}
	if info.IsDir() {
		pr, pw := io.Pipe()
		go func() {
			pw.CloseWithError(tarcopy.WriteDir(pw, spec.HostPath))
		}()
		if err := copyInToGuest(ctx, agent, state, target, CopyInOptions{Archive: true}, pr); err != nil {
			pr.CloseWithError(err)
			return fmt.Errorf("copy archive in: %w", err)
		}
		return nil
	}

	f, err := os.Open(spec.HostPath)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer f.Close()

	return copyInToGuest(ctx, agent, state, target, CopyInOptions{
		Mode:          uint32(info.Mode().Perm()),
		CreateParents: true,
	}, f)
}

func copyInToGuest(ctx context.Context, agent *AgentClient, state *ContainerState, target string, opts CopyInOptions, r io.Reader) error {
	if state.ControlSocket != "" {
		return copyInControl(ctx, state, target, opts, r)
	}
	return agent.CopyInWith(ctx, target, opts, r)
}

type guestStatter interface {
	Stat(context.Context, string) (*pb.Stat, error)
}

func resolveCopyInContainerPath(ctx context.Context, statter guestStatter, hostPath, target string, sourceIsDir bool) (string, error) {
	st, err := statter.Stat(ctx, target)
	if err != nil {
		if !isGuestNotFound(err) {
			return "", fmt.Errorf("stat destination: %w", err)
		}
		if strings.HasSuffix(target, "/") && !sourceIsDir {
			return "", fmt.Errorf("destination directory does not exist: %s", target)
		}
		return target, nil
	}

	if isLinuxDir(st.GetMode()) {
		return path.Join(target, filepath.Base(hostPath)), nil
	}
	if sourceIsDir {
		return "", fmt.Errorf("cannot copy directory over existing file: %s", target)
	}
	return target, nil
}

func isGuestNotFound(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such file") ||
		strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "not found")
}

const (
	linuxSIFMT  = 0170000
	linuxSIFDIR = 0040000
)

func isLinuxDir(mode uint32) bool {
	return mode&linuxSIFMT == linuxSIFDIR
}

func copyFromContainer(ctx context.Context, agent *AgentClient, spec *cpSpec) error {
	handle := func(info CopyOutInfo, r io.Reader) error {
		return writeCopyOut(spec, info, r)
	}
	return agent.CopyOutTo(ctx, spec.ContainerPath, handle)
}

func copyInControl(ctx context.Context, state *ContainerState, target string, opts CopyInOptions, r io.Reader) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", state.ControlSocket)
	if err != nil {
		return fmt.Errorf("dial cp control socket: %w", err)
	}
	defer conn.Close()

	req := execControlRequest{
		Op:            "copy-in",
		ContainerID:   state.ID,
		Path:          target,
		Mode:          opts.Mode,
		CreateParents: opts.CreateParents,
		Archive:       opts.Archive,
	}
	if err := json.NewEncoder(conn).Encode(&req); err != nil {
		return fmt.Errorf("send cp request: %w", err)
	}
	if _, err := io.Copy(conn, r); err != nil {
		return fmt.Errorf("send cp data: %w", err)
	}
	if unixConn, ok := conn.(*net.UnixConn); ok {
		if err := unixConn.CloseWrite(); err != nil {
			return fmt.Errorf("close cp input: %w", err)
		}
	}
	return readControlDone(conn, "cp")
}

func copyFromContainerControl(ctx context.Context, state *ContainerState, spec *cpSpec) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", state.ControlSocket)
	if err != nil {
		return fmt.Errorf("dial cp control socket: %w", err)
	}
	defer conn.Close()

	req := execControlRequest{
		Op:          "copy-out",
		ContainerID: state.ID,
		Path:        spec.ContainerPath,
	}
	if err := json.NewEncoder(conn).Encode(&req); err != nil {
		return fmt.Errorf("send cp request: %w", err)
	}

	var info CopyOutInfo
	var data bytes.Buffer
	for {
		typ, frame, err := readExecFrame(conn)
		if err != nil {
			return fmt.Errorf("read cp frame: %w", err)
		}
		switch typ {
		case execFrameCopyInfo:
			if err := json.Unmarshal(frame, &info); err != nil {
				return fmt.Errorf("parse cp info: %w", err)
			}
		case execFrameStdout:
			data.Write(frame)
		case execFrameError:
			return fmt.Errorf("cp: %s", string(frame))
		case execFrameExit:
			return writeCopyOut(spec, info, bytes.NewReader(data.Bytes()))
		}
	}
}

func readControlDone(r io.Reader, op string) error {
	for {
		typ, data, err := readExecFrame(r)
		if err != nil {
			return fmt.Errorf("read %s frame: %w", op, err)
		}
		switch typ {
		case execFrameError:
			return fmt.Errorf("%s: %s", op, string(data))
		case execFrameExit:
			return nil
		}
	}
}

func writeCopyOut(spec *cpSpec, info CopyOutInfo, r io.Reader) error {
	target := spec.HostPath
	name := info.Name
	if name == "" {
		name = path.Base(spec.ContainerPath)
	}
	if dst, err := os.Stat(target); err == nil && dst.IsDir() {
		target = filepath.Join(target, name)
	}
	if info.Archive {
		if err := tarcopy.ExtractDir(target, r); err != nil {
			return fmt.Errorf("extract archive: %w", err)
		}
		return nil
	}

	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return fmt.Errorf("open destination: %w", err)
	}
	_, copyErr := io.Copy(f, r)
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("copy out: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close destination: %w", closeErr)
	}
	return nil
}

// cmdBoot boots a VM directly from kernel/initrd (for testing).
func cmdBoot(ctx context.Context, args []string) error {
	fs := commandFlagSet("boot")

	var kernelPath, initrdPath, cmdline string
	var memory uint64
	var cpus uint
	var testVsock bool
	var testGrpc bool
	var testExec string
	var testTTY bool
	var serialStdio bool
	var volumes multiFlag

	fs.StringVar(&kernelPath, "kernel", "", "path to kernel (default: $dataDir/kernel/vmlinuz)")
	fs.StringVar(&initrdPath, "initrd", "", "path to initrd (default: $dataDir/kernel/initrd.img)")
	fs.StringVar(&cmdline, "cmdline", "", "kernel command line")
	fs.Uint64Var(&memory, "m", 512, "memory in MB")
	fs.UintVar(&cpus, "c", 1, "number of CPUs")
	fs.Var(&volumes, "v", "volume mount (host:container[:ro])")
	fs.BoolVar(&testVsock, "test-vsock", false, "test vsock connection to guest")
	fs.BoolVar(&testGrpc, "test-grpc", false, "test GRPC communication with vminitd")
	fs.StringVar(&testExec, "test-exec", "", "test exec command (e.g., '/bin/ls -la')")
	fs.BoolVar(&testTTY, "test-tty", false, "use PTY/terminal mode with test-exec")
	fs.BoolVar(&serialStdio, "serial-stdio", false, "send serial console to stdio (for debugging kernel boot)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	// Default kernel/initrd paths
	if kernelPath == "" {
		kernelPath = findKernel()
		if kernelPath == "" {
			return fmt.Errorf("no kernel found; install a Linux kernel to %s/kernel/vmlinuz", dataDir)
		}
	}
	if initrdPath == "" {
		initrdPath = findInitrd()
	}

	// Check kernel exists
	if _, err := os.Stat(kernelPath); err != nil {
		return fmt.Errorf("kernel not found: %s", kernelPath)
	}
	if initrdPath != "" {
		if _, err := os.Stat(initrdPath); err != nil {
			return fmt.Errorf("initrd not found: %s", initrdPath)
		}
	}

	// Default cmdline for initrd boot
	if cmdline == "" {
		cmdline = "console=hvc0 rdinit=/init"
	}

	// Parse volume mounts
	var mounts []Mount
	for _, v := range volumes {
		m, err := parseVolumeMount(v)
		if err != nil {
			return fmt.Errorf("parse volume %s: %w", v, err)
		}
		mounts = append(mounts, m)
	}

	// Handle single file mounts: replace with temp dir + hardlink
	fileMountCtx := NewFileMountContext()
	defer fileMountCtx.CleanUp()

	mounts, err := fileMountCtx.Prepare(mounts)
	if err != nil {
		return fmt.Errorf("prepare file mounts: %w", err)
	}

	fmt.Printf("Booting VM:\n")
	fmt.Printf("  Kernel: %s\n", kernelPath)
	fmt.Printf("  Initrd: %s\n", initrdPath)
	fmt.Printf("  Cmdline: %s\n", cmdline)
	fmt.Printf("  Memory: %d MB\n", memory)
	fmt.Printf("  CPUs: %d\n", cpus)
	if len(mounts) > 0 {
		fmt.Printf("  Volumes:\n")
		for i, m := range mounts {
			ro := ""
			if m.ReadOnly {
				ro = " (ro)"
			}
			fmt.Printf("    [%d] %s -> %s%s\n", i, m.Source, m.Target, ro)
		}
	}
	fmt.Println()

	// Build VM config
	cfg := &ContainerConfig{
		Memory: memory,
		CPUs:   cpus,
	}
	vmCfg := &VMConfig{
		CPUs:          cpus,
		MemoryMB:      memory,
		Kernel:        kernelPath,
		Initrd:        initrdPath,
		Cmdline:       cmdline,
		Volumes:       mounts,
		SerialToStdio: serialStdio,
	}

	// Create and start VM
	cvm, err := NewContainerVM("boot-test", cfg, vmCfg)
	if err != nil {
		return fmt.Errorf("create VM: %w", err)
	}

	fmt.Println("Starting VM...")
	if err := cvm.Start(ctx); err != nil {
		return fmt.Errorf("start VM: %w", err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := cvm.Stop(stopCtx); err != nil {
			logf("stop VM: %v", err)
		}
	}()

	fmt.Println("VM started! Serial output should appear below.")
	fmt.Println("Press Ctrl+C to stop.")
	fmt.Println("---")

	// If test-vsock is enabled, wait a bit for vminitd to start then test
	if testVsock {
		fmt.Println("\nWaiting 2 seconds for vminitd to start...")
		time.Sleep(2 * time.Second)

		// Test vsock connection (uses pure purego, no CGO)
		if err := TestVsockConnection(ctx, cvm.VM, cvm.Queue); err != nil {
			fmt.Printf("vsock test failed: %v\n", err)
		}
	}

	// If test-grpc is enabled, test GRPC communication with vminitd
	if testGrpc {
		fmt.Println("\nWaiting for vminitd to start...")

		fmt.Println("\n--- Testing GRPC communication ---")
		agent, err := ConnectAgentReady(ctx, cvm.VM, cvm.Queue, 15*time.Second)
		if err != nil {
			fmt.Printf("GRPC connect failed: %v\n", err)
		} else {
			defer agent.Close()
			fmt.Println("Connected to vminitd via GRPC!")

			// Test Sync RPC (simplest operation)
			fmt.Print("Testing Sync RPC... ")
			if err := agent.Sync(ctx); err != nil {
				fmt.Printf("failed: %v\n", err)
			} else {
				fmt.Println("OK")
			}

			// Test Mkdir RPC
			fmt.Print("Testing Mkdir RPC (/tmp/grpc-test)... ")
			if err := agent.Mkdir(ctx, "/tmp/grpc-test", 0755, true); err != nil {
				fmt.Printf("failed: %v\n", err)
			} else {
				fmt.Println("OK")
			}

			fmt.Println("GRPC test complete!")
		}
	}

	// Mount volumes if specified
	if len(mounts) > 0 {
		fmt.Println("\nWaiting for vminitd to start...")

		fmt.Println("\n--- Mounting virtiofs volumes ---")
		agent, err := ConnectAgentReady(ctx, cvm.VM, cvm.Queue, 15*time.Second)
		if err != nil {
			fmt.Printf("GRPC connect failed: %v\n", err)
		} else {
			if err := agent.MountVolumes(ctx, mounts); err != nil {
				fmt.Printf("Mount volumes failed: %v\n", err)
			} else {
				fmt.Println("All volumes mounted successfully!")
			}

			// Execute guest-side bind mounts for single file mounts
			if fileMountCtx.HasFileMounts() {
				logf("Setting up %d file bind mount(s)...", len(fileMountCtx.GuestBindMounts()))
				if err := agent.BindMountFiles(ctx, fileMountCtx.GuestBindMounts()); err != nil {
					fmt.Printf("File bind mount failed: %v\n", err)
				} else {
					fmt.Printf("%d file bind mount(s) set up successfully!\n", len(fileMountCtx.GuestBindMounts()))
				}
			}

			agent.Close()
		}
	}

	// If test-exec is enabled, execute a command in the guest
	if testExec != "" {
		if len(mounts) == 0 {
			// Only wait if we haven't already waited for mounts
			fmt.Println("\nWaiting for vminitd to start...")
		}

		fmt.Printf("\n--- Executing command: %s ---\n", testExec)
		agent, err := ConnectAgentReady(ctx, cvm.VM, cvm.Queue, 15*time.Second)
		if err != nil {
			fmt.Printf("GRPC connect failed: %v\n", err)
		} else {
			defer agent.Close()
			fmt.Println("Connected to vminitd via GRPC!")

			// Parse command string into args
			cmdArgs := strings.Fields(testExec)

			// Execute command
			cfg := &ContainerConfig{
				Command: cmdArgs,
				TTY:     testTTY,
			}
			exitCode, err := execInContainer(ctx, agent, cvm.VM, cvm.Queue, "boot-test", cfg)
			if err != nil {
				fmt.Printf("Exec failed: %v\n", err)
			} else {
				fmt.Printf("Command exited with code %d\n", exitCode)
			}
		}
	}

	// Wait for VM
	return cvm.Wait(ctx)
}
