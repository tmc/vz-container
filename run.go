package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	vz "github.com/tmc/appledocs/generated/virtualization"
	"os"
	"path/filepath"
	"strings"
	"time"

	pb "github.com/tmc/vz-container/proto"
)

// runContainer runs a container with the given configuration.
func runContainer(ctx context.Context, cfg *RunConfig) error {
	// Generate container ID
	containerID := generateID()
	logf("Creating container %s from image %s", containerID[:12], cfg.Image)

	// Parse image reference
	ref, err := parseImageRef(cfg.Image)
	if err != nil {
		return fmt.Errorf("parse image: %w", err)
	}

	// Find or pull image
	imageDir := filepath.Join(dataDir, "cache", "images", ref.Repository)
	if _, err := os.Stat(imageDir); os.IsNotExist(err) {
		fmt.Printf("Image %s not found locally, pulling...\n", cfg.Image)

		// Create OCI client
		cacheDir := filepath.Join(dataDir, "cache")
		ociClient := NewOCIClient(cacheDir)

		// Pull the image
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

		imageDir = pulledImage.ImageDir
	}

	// Find rootfs (directory)
	rootfsPath := filepath.Join(imageDir, "rootfs")
	if _, err := os.Stat(rootfsPath); os.IsNotExist(err) {
		return fmt.Errorf("rootfs not found: %s", rootfsPath)
	}

	// Find kernel (using bundled microvm kernel)
	kernelPath := findKernel()
	if kernelPath == "" {
		return fmt.Errorf("no kernel found; install a Linux kernel to %s/kernel/vmlinuz", dataDir)
	}

	// Find initrd (optional)
	initrdPath := findInitrd()

	// Parse volume mounts
	var mounts []Mount
	for _, v := range cfg.Volumes {
		m, err := parseVolumeMount(v)
		if err != nil {
			return fmt.Errorf("parse volume %s: %w", v, err)
		}
		mounts = append(mounts, m)
	}

	// Handle single file mounts: replace with temp dir + hardlink
	fileMountCtx := NewFileMountContext()
	defer fileMountCtx.CleanUp()

	mounts, err = fileMountCtx.Prepare(mounts)
	if err != nil {
		return fmt.Errorf("prepare file mounts: %w", err)
	}

	// Build VM configuration
	vmCfg := &VMConfig{
		CPUs:     cfg.CPUs,
		MemoryMB: cfg.Memory,
		RootFS:   rootfsPath,
		Kernel:   kernelPath,
		Initrd:   initrdPath,
		Cmdline:  buildCmdline(cfg, mounts),
		Volumes:  mounts,
	}

	// Create container VM
	cvm, err := NewContainerVM(containerID, cfg, vmCfg)
	if err != nil {
		return fmt.Errorf("create VM: %w", err)
	}

	// Save container state
	if err := saveContainerState(cvm); err != nil {
		logf("Warning: could not save state: %v", err)
	}

	fmt.Printf("Container %s created\n", containerID[:12])

	// Start VM
	fmt.Println("Starting container...")
	if err := cvm.Start(ctx); err != nil {
		return fmt.Errorf("start container: %w", err)
	}

	fmt.Printf("Container %s running\n", containerID[:12])

	if cfg.Detach {
		// Background mode - just return
		fmt.Printf("Container ID: %s\n", containerID)
		return nil
	}

	// Wait for vminitd to be ready
	fmt.Println("Waiting for vminitd...")
	time.Sleep(2 * time.Second)

	// Connect to vminitd agent via GRPC over vsock
	agent, err := ConnectAgent(ctx, cvm.VM, cvm.Queue)
	if err != nil {
		return fmt.Errorf("connect to agent: %w", err)
	}
	defer agent.Close()

	fmt.Println("Connected to container agent")

	// Execute guest-side bind mounts for single file mounts
	if fileMountCtx.HasFileMounts() {
		logf("Setting up %d file bind mount(s)...", len(fileMountCtx.GuestBindMounts()))
		if err := agent.BindMountFiles(ctx, fileMountCtx.GuestBindMounts()); err != nil {
			return fmt.Errorf("bind mount files: %w", err)
		}
	}

	// Execute command in container
	if len(cfg.Command) > 0 {
		exitCode, err := execInContainer(ctx, agent, cvm.VM, cvm.Queue, containerID, cfg)
		if err != nil {
			return fmt.Errorf("exec: %w", err)
		}
		if exitCode != 0 {
			return fmt.Errorf("command exited with code %d", exitCode)
		}
		return nil
	}

	// Start port forwarding
	if len(cfg.Ports) > 0 {
		if err := StartPortForwarding(ctx, agent, cfg.Ports); err != nil {
			logf("Warning: port forwarding failed: %v", err)
		}
	}

	// Foreground mode - wait for exit
	fmt.Println("Attached to container (Ctrl+C to detach)")
	return cvm.Wait(ctx)
}

func generateID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func findKernel() string {
	// Search paths for kernel - prefer kata-vmlinux which is known to work
	paths := []string{
		"vmlinuz",
		filepath.Join(dataDir, "kernel", "kata-vmlinux"),
		filepath.Join(dataDir, "kernel", "vmlinuz"),
		filepath.Join(dataDir, "kernel", "bzImage"),
		"/boot/vmlinuz",
		"/usr/share/vz-container/vmlinuz",
	}

	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func findInitrd() string {
	// Search paths for initrd
	paths := []string{
		"initrd.img",
		filepath.Join(dataDir, "kernel", "initrd.img"),
		filepath.Join(dataDir, "kernel", "initramfs.img"),
		"/usr/share/vz-container/initrd.img",
	}

	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func parseVolumeMount(spec string) (Mount, error) {
	// Format: host:container[:ro]
	parts := splitVolumeSpec(spec)
	if len(parts) < 2 || len(parts) > 3 {
		return Mount{}, fmt.Errorf("invalid volume spec: %s", spec)
	}

	m := Mount{
		Source: parts[0],
		Target: parts[1],
	}
	if m.Source == "" || m.Target == "" {
		return Mount{}, fmt.Errorf("invalid volume spec: %s", spec)
	}

	if len(parts) == 3 {
		switch strings.ToLower(parts[2]) {
		case "ro":
			m.ReadOnly = true
		case "rw", "":
		default:
			return Mount{}, fmt.Errorf("invalid volume option %q (expected ro or rw)", parts[2])
		}
	}

	// Validate source exists
	if _, err := os.Stat(m.Source); err != nil {
		return Mount{}, fmt.Errorf("source path does not exist: %s", m.Source)
	}

	return m, nil
}

func splitVolumeSpec(spec string) []string {
	// Handle Windows-style paths with drive letters
	// For now, simple colon split
	var parts []string
	start := 0
	for i := 0; i < len(spec); i++ {
		if spec[i] == ':' {
			parts = append(parts, spec[start:i])
			start = i + 1
		}
	}
	if start < len(spec) {
		parts = append(parts, spec[start:])
	}
	return parts
}

func buildCmdline(cfg *RunConfig, mounts []Mount) string {
	// Build kernel command line for container
	// Note: We don't set root=/dev/vda because vminitd handles mounting
	// the container rootfs to /rootfs. The kernel boots from initrd and
	// stays there while vminitd runs as PID 1.
	cmdline := "console=hvc0 rw quiet init=/init"

	// Pass volume mounts via kernel command line
	// Format: mount=tag:target
	for i, vol := range mounts {
		tag := vol.Tag
		if tag == "" {
			tag = fmt.Sprintf("hostmount%d", i)
		}
		cmdline += fmt.Sprintf(" mount=%s:%s", tag, vol.Target)
	}

	return cmdline
}

func saveContainerState(cvm *ContainerVM) error {
	// TODO: Save state to state.json
	statePath := filepath.Join(cvm.StateDir, "state.json")
	_ = statePath
	return nil
}

// OCIProcess represents a minimal OCI process spec.
type OCIProcess struct {
	Terminal bool     `json:"terminal"`
	User     OCIUser  `json:"user"`
	Args     []string `json:"args"`
	Env      []string `json:"env"`
	Cwd      string   `json:"cwd"`
}

// OCIUser represents a minimal OCI user spec.
type OCIUser struct {
	UID uint32 `json:"uid"`
	GID uint32 `json:"gid"`
}

// execInContainer executes a command in the container via GRPC.
func execInContainer(ctx context.Context, agent *AgentClient, vm vz.VZVirtualMachine, queue *VMDispatchQueue, containerID string, cfg *RunConfig) (int32, error) {
	processID := generateID()[:16]

	// Allocate stdio ports for vsock communication
	ports := AllocateStdioPorts()
	logf("Allocated stdio ports: stdin=%d, stdout=%d, stderr=%d", ports.Stdin, ports.Stdout, ports.Stderr)

	// Build OCI process spec
	process := OCIProcess{
		Terminal: cfg.TTY,
		User:     OCIUser{UID: 0, GID: 0},
		Args:     cfg.Command,
		Env:      append(defaultEnv(), cfg.Env...),
		Cwd:      "/",
	}

	specBytes, err := json.Marshal(process)
	if err != nil {
		return -1, fmt.Errorf("marshal process spec: %w", err)
	}

	// Create the process with stdio ports
	logf("Creating process %s with command: %v", processID[:8], cfg.Command)
	stdinPort := ports.Stdin
	stdoutPort := ports.Stdout
	stderrPort := ports.Stderr
	if err := agent.CreateProcess(ctx, &pb.CreateProcessRequest{
		Id:            processID,
		ContainerId:   &containerID,
		Stdin:         &stdinPort,
		Stdout:        &stdoutPort,
		Stderr:        &stderrPort,
		Configuration: specBytes,
	}); err != nil {
		return -1, fmt.Errorf("create process: %w", err)
	}

	// Get the socket device
	socketDevices := getVMSocketDevices(vm)
	if len(socketDevices) == 0 {
		return -1, fmt.Errorf("no socket devices on VM")
	}
	device := vz.VZVirtioSocketDeviceFrom(socketDevices[0].ID)

	// Start process and connect stdio
	if err := ExecWithStdioTTY(ctx, agent, device, queue, containerID, processID, ports, cfg.TTY); err != nil {
		// ExecWithStdioTTY returns error if exit code != 0
		// Extract exit code from error message if present
		return -1, err
	}

	return 0, nil
}

func defaultEnv() []string {
	return []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"TERM=xterm",
		"HOME=/root",
	}
}
