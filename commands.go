package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
)

// RunConfig holds configuration for running a container.
type RunConfig struct {
	Image       string
	Command     []string
	Ports       []string // host:container port mappings
	Volumes     []string // host:container:options volume mounts
	Env         []string // KEY=value environment variables
	Memory      uint64   // memory in MB
	CPUs        uint     // number of CPUs
	Name        string   // container name
	Detach      bool     // run in background
	TTY         bool     // allocate pseudo-TTY
	Interactive bool     // keep stdin open
}

func cmdRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)

	var cfg RunConfig
	var ports, volumes, envVars multiFlag

	fs.Var(&ports, "p", "port mapping (host:container)")
	fs.Var(&volumes, "v", "volume mount (host:container[:ro])")
	fs.Var(&envVars, "e", "environment variable (KEY=value)")
	fs.Uint64Var(&cfg.Memory, "m", 512, "memory in MB")
	fs.UintVar(&cfg.CPUs, "c", 1, "number of CPUs")
	fs.StringVar(&cfg.Name, "name", "", "container name")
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

	// Default command for interactive
	if len(cfg.Command) == 0 && cfg.Interactive {
		cfg.Command = []string{"/bin/sh"}
	}

	return runContainer(ctx, &cfg)
}

func cmdPull(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("pull", flag.ExitOnError)
	var rootfsSizeMB int64
	fs.Int64Var(&rootfsSizeMB, "size", 2048, "rootfs size in MB")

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

	fmt.Printf("Pulling %s/%s:%s\n", ref.Registry, ref.Repository, ref.Tag)

	// Create OCI client with cache directory
	cacheDir := filepath.Join(dataDir, "cache")
	ociClient := NewOCIClient(cacheDir)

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
	imagesDir := filepath.Join(dataDir, "images")

	// Create images directory if it doesn't exist
	if _, err := os.Stat(imagesDir); os.IsNotExist(err) {
		fmt.Println("REPOSITORY    TAG       IMAGE ID       SIZE")
		return nil
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "REPOSITORY\tTAG\tIMAGE ID\tSIZE")

	entries, err := os.ReadDir(imagesDir)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		// TODO: Read image metadata and display
		fmt.Fprintf(w, "%s\tlatest\t%s\t-\n", entry.Name(), entry.Name()[:12])
	}

	return w.Flush()
}

func cmdPS(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("ps", flag.ExitOnError)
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

		// TODO: Read container state and filter
		state := readContainerState(filepath.Join(containersDir, entry.Name()))

		if !*all && state.Status != "running" {
			continue
		}

		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n",
			entry.Name()[:12],
			state.Image,
			truncate(strings.Join(state.Command, " "), 20),
			state.Status,
			state.Name,
		)
	}

	return w.Flush()
}

func cmdStop(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("stop", flag.ExitOnError)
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

	fmt.Printf("Stopping container %s...\n", container.ID[:12])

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

	fmt.Printf("Container %s stopped\n", container.ID[:12])
	return nil
}

func cmdRemove(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("rm", flag.ExitOnError)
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
			return fmt.Errorf("container %s is running; use -f to force remove", container.ID[:12])
		}
		// Force stop
		if container.PID > 0 {
			if proc, err := os.FindProcess(container.PID); err == nil {
				proc.Kill()
			}
		}
	}

	fmt.Printf("Removing container %s...\n", container.ID[:12])

	// Remove container directory
	containerDir := filepath.Join(dataDir, "containers", container.ID)
	if err := os.RemoveAll(containerDir); err != nil {
		return fmt.Errorf("remove container directory: %w", err)
	}

	fmt.Printf("Container %s removed\n", container.ID[:12])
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
	ID        string
	Name      string
	Image     string
	Command   []string
	Status    string
	CreatedAt time.Time
	StartedAt time.Time
	PID       int // VM PID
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

// cmdExec executes a command in a running container.
func cmdExec(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("exec", flag.ExitOnError)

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

	// TODO: Find the container VM by ID and connect to its agent
	// For now, this is a placeholder that shows how it would work

	fmt.Printf("Executing %v in container %s...\\n", command, containerID[:12])
	fmt.Println("Note: Full exec requires finding the running container's vsock device")
	fmt.Println("Use 'vz-container boot -test-grpc' to test GRPC communication")

	return nil
}

// cmdBoot boots a VM directly from kernel/initrd (for testing).
func cmdBoot(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("boot", flag.ExitOnError)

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
		kernelPath = filepath.Join(dataDir, "kernel", "vmlinuz")
	}
	if initrdPath == "" {
		initrdPath = filepath.Join(dataDir, "kernel", "initrd.img")
	}

	// Check kernel exists
	if _, err := os.Stat(kernelPath); err != nil {
		return fmt.Errorf("kernel not found: %s", kernelPath)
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
	cfg := &RunConfig{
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
		fmt.Println("\nWaiting 2 seconds for vminitd to start...")
		time.Sleep(2 * time.Second)

		fmt.Println("\n--- Testing GRPC communication ---")
		agent, err := ConnectAgent(ctx, cvm.VM, cvm.Queue)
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
		fmt.Println("\nWaiting 2 seconds for vminitd to start...")
		time.Sleep(2 * time.Second)

		fmt.Println("\n--- Mounting virtiofs volumes ---")
		agent, err := ConnectAgent(ctx, cvm.VM, cvm.Queue)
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
			fmt.Println("\nWaiting 2 seconds for vminitd to start...")
			time.Sleep(2 * time.Second)
		}

		fmt.Printf("\n--- Executing command: %s ---\n", testExec)
		agent, err := ConnectAgent(ctx, cvm.VM, cvm.Queue)
		if err != nil {
			fmt.Printf("GRPC connect failed: %v\n", err)
		} else {
			defer agent.Close()
			fmt.Println("Connected to vminitd via GRPC!")

			// Parse command string into args
			cmdArgs := strings.Fields(testExec)

			// Execute command
			cfg := &RunConfig{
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
