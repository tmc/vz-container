package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/apple/x/vzkit"

	pb "github.com/tmc/vz-container/proto"
)

// runContainer runs a container with the given configuration.
func runContainer(ctx context.Context, runCfg *RunConfig) error {
	cfg, err := newContainerConfig(runCfg)
	if err != nil {
		return err
	}

	// Generate container ID
	containerID := os.Getenv("VZ_CONTAINER_ID")
	if containerID == "" {
		containerID = generateID()
	}
	daemonOwner := os.Getenv("VZ_CONTAINER_DAEMON") == "1"
	logf("Creating container %s from image %s", shortContainerID(containerID), cfg.Image)

	// Parse image reference
	ref, err := parseImageRef(cfg.Image)
	if err != nil {
		return fmt.Errorf("parse image: %w", err)
	}
	platform := cfg.Platform

	// Find or pull image. The rootfs is (re)built whenever it is missing or
	// incomplete, so a crashed pull that left an imageDir without a finished
	// rootfs self-heals on the next run rather than failing.
	imageDir := filepath.Join(dataDir, "cache", "images", ref.Repository, platform.OS+"-"+platform.Architecture)
	rootfsPath := filepath.Join(imageDir, "rootfs")
	_, imageDirErr := os.Stat(imageDir)
	if os.IsNotExist(imageDirErr) || !rootfsComplete(rootfsPath) {
		if os.IsNotExist(imageDirErr) {
			fmt.Printf("Image %s not found locally, pulling...\n", cfg.Image)
		} else {
			fmt.Printf("Rootfs for %s missing or incomplete, rebuilding...\n", cfg.Image)
		}

		cacheDir := filepath.Join(dataDir, "cache")
		ociClient := NewOCIClient(cacheDir)
		ociClient.SetPlatform(platform)

		pulledImage, err := ociClient.PullImage(ctx, ref)
		if err != nil {
			return fmt.Errorf("pull image: %w", err)
		}

		fmt.Printf("Image pulled: %d layers\n", len(pulledImage.LayerPaths))
		imageDir = pulledImage.ImageDir
		rootfsPath = filepath.Join(imageDir, "rootfs")

		// BuildRootfs is idempotent and atomic, so this is a no-op when the
		// rootfs is already complete and a clean rebuild otherwise.
		fmt.Println("Unpacking rootfs...")
		if err := BuildRootfs(ctx, pulledImage.LayerPaths, rootfsPath); err != nil {
			return fmt.Errorf("build rootfs: %w", err)
		}
	}

	if _, err := os.Stat(rootfsPath); os.IsNotExist(err) {
		return fmt.Errorf("rootfs not found: %s", rootfsPath)
	}

	// Optionally materialize an ext4 block-device image from the directory
	// rootfs. The directory (virtiofs) path remains the default; ext4 is opt-in
	// via -rootfs ext4 and gives the guest /dev/vda with block semantics. The
	// image is cached next to the rootfs directory and reused across runs.
	if cfg.RootFSMode == "ext4" {
		ext4Path := filepath.Join(imageDir, "rootfs.ext4")
		if _, err := os.Stat(ext4Path); os.IsNotExist(err) {
			fmt.Println("Building ext4 rootfs image...")
			if err := BuildRootfsExt4(ctx, rootfsPath, ext4Path); err != nil {
				return fmt.Errorf("build ext4 rootfs: %w", err)
			}
		}
		rootfsPath = ext4Path
	}

	// Find kernel (using bundled microvm kernel)
	kernelPath := findKernel()
	if kernelPath == "" {
		return fmt.Errorf("no kernel found; run 'make kernel' (or scripts/bootstrap-kernel.sh) to fetch one, or place a kernel at %s/kernel/vmlinuz", dataDir)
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
		Network:  cfg.Network,
		Rosetta:  cfg.Rosetta,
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

	fmt.Printf("Container %s created\n", shortContainerID(containerID))

	// Start VM
	fmt.Println("Starting container...")
	if err := cvm.Start(ctx); err != nil {
		return fmt.Errorf("start container: %w", err)
	}

	var relay *AgentRelay
	agentSocket := ""
	ownsVM := !cfg.Detach || daemonOwner
	if ownsVM {
		socketPath := containerSocketPath(containerID, "agent")
		relay, err = StartAgentRelay(ctx, cvm.VM, cvm.Queue, socketPath)
		if err != nil {
			return fmt.Errorf("start agent relay: %w", err)
		}
		defer func() {
			if err := relay.Close(); err != nil {
				logf("Warning: could not close agent relay: %v", err)
			}
			if err := saveContainerStatus(cvm, "stopped"); err != nil {
				logf("Warning: could not save state: %v", err)
			}
		}()
		agentSocket = relay.Path
	}

	if err := saveContainerRunning(cvm, agentSocket, ""); err != nil {
		logf("Warning: could not save state: %v", err)
	}

	fmt.Printf("Container %s running\n", shortContainerID(containerID))

	if cfg.Detach && !daemonOwner {
		// Background mode - just return
		fmt.Printf("Container ID: %s\n", containerID)
		return nil
	}

	// Wait for vminitd to be ready
	fmt.Println("Waiting for vminitd...")

	// Connect to vminitd agent via GRPC over vsock
	agent, err := ConnectAgentReady(ctx, cvm.VM, cvm.Queue, 15*time.Second)
	if err != nil {
		return fmt.Errorf("connect to agent: %w", err)
	}
	defer agent.Close()

	fmt.Println("Connected to container agent")

	var control *ContainerControl
	if ownsVM {
		controlPath := containerSocketPath(containerID, "control")
		control, err = StartContainerControl(ctx, cvm.VM, cvm.Queue, agent, containerID, controlPath, cfg.OCIRuntime, cfg.Sysctls)
		if err != nil {
			return fmt.Errorf("start container control: %w", err)
		}
		defer control.Close()
		if err := saveContainerRunning(cvm, agentSocket, control.Path); err != nil {
			logf("Warning: could not save state: %v", err)
		}
	}

	if err := applyRunGuestConfig(ctx, agent, cfg); err != nil {
		return fmt.Errorf("configure guest: %w", err)
	}

	// Execute guest-side bind mounts for single file mounts
	if fileMountCtx.HasFileMounts() {
		logf("Setting up %d file bind mount(s)...", len(fileMountCtx.GuestBindMounts()))
		if err := agent.BindMountFiles(ctx, fileMountCtx.GuestBindMounts()); err != nil {
			return fmt.Errorf("bind mount files: %w", err)
		}
	}

	// Port forwarding bridges host ports to the container over the shared NAT
	// network. The dedicated-address modes give the container its own reachable
	// IP, so host-side port forwarding does not apply (validated at config time).
	if len(cfg.Ports) > 0 {
		if err := StartPortForwarding(ctx, agent, cfg.Ports, cfg.Network.Mode); err != nil {
			return fmt.Errorf("port forwarding: %w", err)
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

	// Foreground mode - wait for exit
	fmt.Println("Attached to container (Ctrl+C to detach)")
	return cvm.Wait(ctx)
}

func generateID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func containerSocketPath(containerID, name string) string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("vz-%s-%s.sock", shortContainerID(containerID), name))
}

func findKernel() string {
	// Search paths for kernel - prefer kata-vmlinux which is known to work
	paths := []string{
		filepath.Join(dataDir, "kernel", "kata-vmlinux"),
		"vmlinuz",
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

func parseRunNetwork(mode string) (vzkit.NetworkConfig, error) {
	if mode == "" {
		mode = "nat"
	}
	network, err := vzkit.ParseNetworkMode(mode)
	if err != nil {
		return vzkit.NetworkConfig{}, err
	}
	return network, nil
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

func buildCmdline(cfg *ContainerConfig, mounts []Mount) string {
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
	state := &ContainerState{
		ID:        cvm.ID,
		Name:      cvm.Config.Name,
		Image:     cvm.Config.Image,
		Command:   cvm.Config.Command,
		Status:    "created",
		CreatedAt: time.Now(),
		PID:       os.Getpid(),
	}
	if state.Name == "" {
		state.Name = cvm.ID
	}
	return saveContainerStateToFile(state)
}

func saveContainerStatus(cvm *ContainerVM, status string) error {
	state := readContainerState(cvm.StateDir)
	state.ID = cvm.ID
	if state.Name == "" {
		state.Name = cvm.ID
	}
	state.Status = status
	if status != "running" {
		state.AgentSocket = ""
		state.ControlSocket = ""
	}
	if status == "running" && state.StartedAt.IsZero() {
		state.StartedAt = time.Now()
	}
	return saveContainerStateToFile(state)
}

func saveContainerRunning(cvm *ContainerVM, agentSocket, controlSocket string) error {
	state := readContainerState(cvm.StateDir)
	state.ID = cvm.ID
	if state.Name == "" {
		state.Name = cvm.ID
	}
	state.Status = "running"
	state.AgentSocket = agentSocket
	state.ControlSocket = controlSocket
	if state.StartedAt.IsZero() {
		state.StartedAt = time.Now()
	}
	return saveContainerStateToFile(state)
}

func applyRunGuestConfig(ctx context.Context, agent *AgentClient, cfg *ContainerConfig) error {
	if len(cfg.DNS) > 0 {
		if err := agent.ConfigureDns(ctx, cfg.DNS, nil); err != nil {
			return fmt.Errorf("configure dns: %w", err)
		}
	}

	sysctls := make(map[string]string, len(cfg.Sysctls)+1)
	for k, v := range cfg.Sysctls {
		sysctls[k] = v
	}
	if cfg.Hostname != "" {
		sysctls["kernel.hostname"] = cfg.Hostname
	}
	if len(sysctls) > 0 {
		if err := agent.Sysctl(ctx, sysctls); err != nil {
			return fmt.Errorf("sysctl: %w", err)
		}
	}

	if cfg.Hostname != "" || len(cfg.AddHosts) > 0 {
		entries := []*pb.ConfigureHostsRequest_HostsEntry{
			{IpAddress: "127.0.0.1", Hostnames: []string{"localhost"}},
		}
		if cfg.Hostname != "" {
			entries = append(entries, &pb.ConfigureHostsRequest_HostsEntry{
				IpAddress: "127.0.1.1",
				Hostnames: []string{cfg.Hostname},
			})
		}
		hostEntries, err := parseHostEntries(cfg.AddHosts)
		if err != nil {
			return err
		}
		entries = append(entries, hostEntries...)
		if err := agent.ConfigureHosts(ctx, "/", entries, "vz-container"); err != nil {
			return fmt.Errorf("configure hosts: %w", err)
		}
	}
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
	UID            uint32   `json:"uid"`
	GID            uint32   `json:"gid"`
	Username       string   `json:"username,omitempty"`
	AdditionalGids []uint32 `json:"additionalGids,omitempty"`
}

// execInContainer executes a command in the container via GRPC.
func execInContainer(ctx context.Context, agent *AgentClient, vm vz.VZVirtualMachine, queue *VMDispatchQueue, containerID string, cfg *ContainerConfig) (int32, error) {
	processID := initialProcessID(containerID)

	// Allocate stdio ports for vsock communication
	ports := AllocateStdioPorts()
	logf("Allocated stdio ports: stdin=%d, stdout=%d, stderr=%d", ports.Stdin, ports.Stdout, ports.Stderr)

	specBytes, err := initialProcessConfig(containerID, cfg)
	if err != nil {
		return -1, err
	}

	// Create the process with stdio ports
	logf("Creating process %s with command: %v", processID[:8], cfg.Command)
	stdinPort := ports.Stdin
	stdoutPort := ports.Stdout
	stderrPort := ports.Stderr
	req := &pb.CreateProcessRequest{
		Id:            processID,
		ContainerID:   &containerID,
		Stdin:         &stdinPort,
		Stdout:        &stdoutPort,
		Stderr:        &stderrPort,
		Configuration: specBytes,
	}
	if cfg.OCIRuntime != "" {
		req.OciRuntimePath = &cfg.OCIRuntime
	}
	if err := agent.CreateProcess(ctx, req); err != nil {
		return -1, fmt.Errorf("create process: %w", err)
	}

	// Get the socket device
	socketDevices := vm.SocketDevices()
	if len(socketDevices) == 0 {
		return -1, fmt.Errorf("no socket devices on VM")
	}
	device := vz.VZVirtioSocketDeviceFromID(socketDevices[0].GetID())

	// Start process and connect stdio
	if err := ExecWithStdioTTY(ctx, agent, device, queue, containerID, processID, ports, cfg.TTY); err != nil {
		// ExecWithStdioTTY returns error if exit code != 0
		// Extract exit code from error message if present
		return -1, err
	}

	return 0, nil
}

func initialProcessID(containerID string) string {
	return containerID
}

func defaultEnv() []string {
	return []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"TERM=xterm",
		"HOME=/root",
	}
}
