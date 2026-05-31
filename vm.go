package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/tmc/apple/foundation"
	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/apple/x/vzkit"
)

// ContainerVM represents a container running in a VZ virtual machine.
type ContainerVM struct {
	ID       string
	Config   *ContainerConfig
	VM       vz.VZVirtualMachine
	Queue    *VMDispatchQueue // dispatch queue for VM operations
	RootFS   string           // path to EXT4 rootfs image
	StateDir string           // container state directory
}

// VMConfig holds VM configuration parameters.
type VMConfig struct {
	CPUs          uint
	MemoryMB      uint64
	RootFS        string  // EXT4 disk image or directory for container rootfs
	Kernel        string  // Linux kernel path
	Initrd        string  // Initrd path
	Cmdline       string  // Kernel command line
	StateDir      string  // VM state directory for machine identity and firmware state
	Volumes       []Mount // Host volumes to mount
	Network       vzkit.NetworkConfig
	Rosetta       bool
	SerialToStdio bool   // Send serial console to stdio (for debugging)
	SerialLogPath string // Path to serial console log file (when not stdio)
}

// Mount represents a volume mount.
type Mount struct {
	Source   string // host path
	Target   string // container path
	ReadOnly bool
	Tag      string // optional virtiofs tag override (default: hostmountN)
}

// NewContainerVM creates a new container VM with the given configuration.
func NewContainerVM(id string, cfg *ContainerConfig, vmCfg *VMConfig) (*ContainerVM, error) {
	stateDir := filepath.Join(dataDir, "containers", id)
	if err := os.MkdirAll(stateDir, 0755); err != nil {
		return nil, fmt.Errorf("create state dir: %w", err)
	}

	cvm := &ContainerVM{
		ID:       id,
		Config:   cfg,
		RootFS:   vmCfg.RootFS,
		StateDir: stateDir,
	}

	vmCfg = cloneVMConfigWithStateDir(vmCfg, stateDir)
	vzConfig, err := buildContainerVMConfig(vmCfg)
	if err != nil {
		return nil, fmt.Errorf("build VM config: %w", err)
	}

	cvm.Queue = vzkit.NewQueue("com.vz-container." + id)

	if vzConfig.ID != 0 {
		vzConfig.Retain()
	}

	if err := vzkit.ValidateConfig(vzConfig); err != nil {
		return nil, fmt.Errorf("validate VM config: %w", err)
	}

	cvm.VM = vzkit.CreateVM(vzConfig, cvm.Queue)
	if cvm.VM.ID == 0 {
		return nil, fmt.Errorf("failed to create VM")
	}

	return cvm, nil
}

func cloneVMConfigWithStateDir(cfg *VMConfig, stateDir string) *VMConfig {
	next := *cfg
	if next.StateDir == "" {
		next.StateDir = stateDir
	}
	return &next
}

func vmConfigStateDir(cfg *VMConfig) (string, error) {
	if cfg.StateDir != "" {
		return cfg.StateDir, nil
	}
	return "", fmt.Errorf("vm state dir required")
}

// buildContainerVMConfig builds a VZVirtualMachineConfiguration for a container.
//
// Unlike vzkit.BuildLinuxVMConfig (which requires a main disk image), container
// VMs may use a virtiofs-shared directory as rootfs instead of a block device.
// This function uses vzkit helpers for individual device creation while keeping
// container-specific logic for rootfs handling, serial routing, and volume tagging.
func buildContainerVMConfig(cfg *VMConfig) (vz.VZVirtualMachineConfiguration, error) {
	if cfg.Kernel == "" {
		return vz.VZVirtualMachineConfiguration{}, fmt.Errorf("kernel path required")
	}

	// Build volume mount list for vzkit
	var volumeMounts []vzkit.VolumeMount
	for i, mount := range cfg.Volumes {
		tag := mount.Tag
		if tag == "" {
			tag = fmt.Sprintf("hostmount%d", i)
		}
		volumeMounts = append(volumeMounts, vzkit.VolumeMount{
			HostPath: mount.Source,
			Tag:      tag,
			ReadOnly: mount.ReadOnly,
		})
	}

	// Determine rootfs mode (directory vs block device)
	var rootfsIsDir bool
	if cfg.RootFS != "" {
		info, err := os.Stat(cfg.RootFS)
		if err == nil && info.IsDir() {
			rootfsIsDir = true
			// Directory rootfs: add as virtiofs with "containerfs" tag
			volumeMounts = append([]vzkit.VolumeMount{{
				HostPath: cfg.RootFS,
				Tag:      "containerfs",
				ReadOnly: false,
			}}, volumeMounts...)
		}
	}

	cmdline := cfg.Cmdline
	if cmdline == "" {
		cmdline = "console=hvc0 rw quiet init=/init"
	}

	cpus := cfg.CPUs
	if cpus == 0 {
		cpus = 1
	}
	network := cfg.Network
	if network.Mode == "" {
		network = vzkit.NetworkConfig{Mode: vzkit.NetworkModeNAT}
	}
	stateDir, err := vmConfigStateDir(cfg)
	if err != nil {
		return vz.VZVirtualMachineConfiguration{}, err
	}

	// Use vzkit.BuildLinuxVMConfig when we have a block device rootfs
	if !rootfsIsDir && cfg.RootFS != "" {
		nestedVirtualization := false
		linuxCfg := vzkit.LinuxVMConfig{
			CPUs:                 cpus,
			DiskPath:             cfg.RootFS,
			KernelPath:           cfg.Kernel,
			InitrdPath:           cfg.Initrd,
			CmdLine:              cmdline,
			StateDir:             stateDir,
			NestedVirtualization: &nestedVirtualization,
			Volumes:              volumeMounts,
			Network:              network,
			Headless:             true,
		}

		config, err := vzkit.BuildLinuxVMConfig(linuxCfg)
		if err != nil {
			return config, fmt.Errorf("build linux VM config: %w", err)
		}

		// Override memory (vzkit uses GB; container uses MB with overhead)
		config.SetMemorySize(memoryWithOverhead(cfg.MemoryMB) * 1024 * 1024)

		// Override serial console routing
		overrideSerialConsole(&config, cfg)

		if cfg.Rosetta {
			if err := addRosettaSupport(&config); err != nil {
				return config, err
			}
		}

		return config, nil
	}

	// Directory rootfs (or no rootfs): build config manually using vzkit helpers
	config := vz.NewVZVirtualMachineConfiguration()

	config.SetCPUCount(cpus)
	config.SetMemorySize(memoryWithOverhead(cfg.MemoryMB) * 1024 * 1024)

	// Platform
	platformConfig := vz.NewVZGenericPlatformConfiguration()
	machineID, err := loadOrCreateContainerMachineID(stateDir)
	if err != nil {
		return config, err
	}
	platformConfig.SetMachineIdentifier(&machineID)
	config.SetPlatform(&platformConfig.VZPlatformConfiguration)

	// Boot loader (via vzkit-style direct creation)
	bl, err := createContainerBootLoader(cfg)
	if err != nil {
		return config, err
	}
	config.SetBootLoader(&bl.VZBootLoader)

	// VirtioFS volumes (using vzkit.CreateVirtioFSDevices)
	if len(volumeMounts) > 0 {
		fsDevices, err := vzkit.CreateVirtioFSDevices(volumeMounts)
		if err != nil {
			return config, fmt.Errorf("create volumes: %w", err)
		}
		var devConfigs []vz.VZDirectorySharingDeviceConfiguration
		for _, fc := range fsDevices {
			devConfigs = append(devConfigs, fc.VZDirectorySharingDeviceConfiguration)
		}
		config.SetDirectorySharingDevices(devConfigs)
	}

	// Network (via vzkit). NetworkModeNone deliberately leaves the VM without
	// any network device.
	if network.Mode != vzkit.NetworkModeNone {
		netDev, err := vzkit.CreateNetworkDevice(network)
		if err != nil {
			return config, fmt.Errorf("create network device: %w", err)
		}
		config.SetNetworkDevices([]vz.VZNetworkDeviceConfiguration{
			vz.VZNetworkDeviceConfigurationFromID(netDev.ID),
		})
	}

	// Entropy
	entropyConfig := vz.NewVZVirtioEntropyDeviceConfiguration()
	config.SetEntropyDevices([]vz.VZEntropyDeviceConfiguration{
		entropyConfig.VZEntropyDeviceConfiguration,
	})

	// Memory balloon
	balloonConfig := vz.NewVZVirtioTraditionalMemoryBalloonDeviceConfiguration()
	if balloonConfig.ID != 0 {
		config.SetMemoryBalloonDevices([]vz.VZMemoryBalloonDeviceConfiguration{
			balloonConfig.VZMemoryBalloonDeviceConfiguration,
		})
	}

	// Vsock
	vsockConfig := vz.NewVZVirtioSocketDeviceConfiguration()
	if vsockConfig.ID != 0 {
		config.SetSocketDevices([]vz.VZSocketDeviceConfiguration{
			vsockConfig.VZSocketDeviceConfiguration,
		})
	}

	// Serial console
	overrideSerialConsole(&config, cfg)

	if cfg.Rosetta {
		if err := addRosettaSupport(&config); err != nil {
			return vz.VZVirtualMachineConfiguration{}, err
		}
	}

	return config, nil
}

func loadOrCreateContainerMachineID(stateDir string) (vz.VZGenericMachineIdentifier, error) {
	machineIDPath := filepath.Join(stateDir, "linux-machine.id")

	if data, err := os.ReadFile(machineIDPath); err == nil && len(data) > 0 {
		nsData := vzkit.NSDataFromBytes(data)
		if nsData.ID != 0 {
			machineID := vz.NewGenericMachineIdentifierWithDataRepresentation(nsData)
			if machineID.ID != 0 {
				return machineID, nil
			}
		}
	}

	machineID := vz.NewVZGenericMachineIdentifier()
	if machineID.ID == 0 {
		return vz.VZGenericMachineIdentifier{}, fmt.Errorf("create generic machine identifier")
	}

	dataRep := machineID.DataRepresentation()
	if dataRep.GetID() == 0 {
		return machineID, nil
	}
	nsData := foundation.NSDataFromID(dataRep.GetID())
	data := vzkit.NSDataToBytes(nsData)
	if len(data) == 0 {
		return machineID, nil
	}
	if err := os.MkdirAll(stateDir, 0755); err != nil {
		return vz.VZGenericMachineIdentifier{}, fmt.Errorf("create state dir: %w", err)
	}
	if err := os.WriteFile(machineIDPath, data, 0644); err != nil {
		return vz.VZGenericMachineIdentifier{}, fmt.Errorf("write machine id: %w", err)
	}

	return machineID, nil
}

// createContainerBootLoader creates a Linux boot loader for the container.
func createContainerBootLoader(cfg *VMConfig) (vz.VZLinuxBootLoader, error) {
	if err := checkLinuxKernelImage(cfg.Kernel); err != nil {
		return vz.VZLinuxBootLoader{}, err
	}

	kernelURL := newFileURL(cfg.Kernel)
	bl := vz.NewLinuxBootLoaderWithKernelURL(kernelURL)
	if bl.ID == 0 {
		return bl, fmt.Errorf("create Linux boot loader")
	}

	if cfg.Initrd != "" {
		initrdURL := newFileURL(cfg.Initrd)
		bl.SetInitialRamdiskURL(initrdURL)
	}

	cmdline := cfg.Cmdline
	if cmdline == "" {
		cmdline = "console=hvc0 rw quiet init=/init"
	}
	bl.SetCommandLine(cmdline)

	return bl, nil
}

func checkLinuxKernelImage(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open kernel: %w", err)
	}
	defer f.Close()

	var hdr [64]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return fmt.Errorf("read kernel: %w", err)
	}
	if n < 2 {
		return fmt.Errorf("kernel %s is too short", path)
	}
	if hdr[0] == 'M' && hdr[1] == 'Z' && (n < 0x3c || string(hdr[0x38:0x3c]) != "ARMd") {
		return fmt.Errorf("kernel %s appears to be an EFI/PE image; virtualization requires a raw Linux kernel Image", path)
	}
	return nil
}

// overrideSerialConsole configures serial console routing.
// Default routes to a log file so kernel messages don't interleave with exec output.
func overrideSerialConsole(config *vz.VZVirtualMachineConfiguration, cfg *VMConfig) {
	if cfg.SerialToStdio {
		serialConfig, err := vzkit.CreateStdioSerialConsole()
		if err == nil && serialConfig.ID != 0 {
			config.SetSerialPorts([]vz.VZSerialPortConfiguration{
				serialConfig.VZSerialPortConfiguration,
			})
		}
		return
	}

	logPath := cfg.SerialLogPath
	if logPath == "" {
		logPath = filepath.Join(dataDir, "serial.log")
	}
	serialConfig := CreateFileSerialConsoleConfig(logPath)
	if serialConfig.ID != 0 {
		config.SetSerialPorts([]vz.VZSerialPortConfiguration{
			serialConfig.VZSerialPortConfiguration,
		})
	}
}

// addRosettaSupport adds Rosetta 2 directory share if available.
func addRosettaSupport(config *vz.VZVirtualMachineConfiguration) error {
	if !vzkit.RosettaAvailable() {
		return fmt.Errorf("rosetta requested but unavailable")
	}
	if err := vzkit.AddRosettaSupport(*config); err != nil {
		return fmt.Errorf("add rosetta support: %w", err)
	}
	return nil
}

// Start starts the container VM.
func (cvm *ContainerVM) Start(ctx context.Context) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	vzkit.Retain(cvm.VM)

	if !vzkit.CanStart(cvm.Queue, cvm.VM) {
		state := vzkit.VMState(cvm.Queue, cvm.VM)
		return fmt.Errorf("VM cannot start in state: %s", stateString(state))
	}

	errCh := make(chan error, 1)
	done := false
	vzkit.StartVM(cvm.Queue, cvm.VM, func(nsErr error) {
		errCh <- nsErr
		done = true
	})

	for !done {
		runRunLoopOnce()
		select {
		case err := <-errCh:
			if err != nil {
				return fmt.Errorf("start VM: %w", err)
			}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}

	return nil
}

// Stop stops the container VM.
func (cvm *ContainerVM) Stop(ctx context.Context) error {
	state := vzkit.VMState(cvm.Queue, cvm.VM)
	if state == vz.VZVirtualMachineStateStopped {
		return nil
	}

	if !vzkit.CanStop(cvm.Queue, cvm.VM) {
		os.RemoveAll(cvm.StateDir)
		return nil
	}

	errCh := make(chan error, 1)
	done := false
	vzkit.StopVM(cvm.Queue, cvm.VM, func(err error) {
		errCh <- err
		done = true
	})

	for !done {
		runRunLoopOnce()
		select {
		case err := <-errCh:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}

	return nil
}

// Wait waits for the container VM to exit.
func (cvm *ContainerVM) Wait(ctx context.Context) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		runRunLoopOnce()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			state := vzkit.VMState(cvm.Queue, cvm.VM)
			if state == vz.VZVirtualMachineStateStopped {
				return nil
			}
			if state == vz.VZVirtualMachineStateError {
				return fmt.Errorf("VM error")
			}
		}
	}
}

// memoryWithOverhead adds overhead for the guest kernel, vminitd agent, and
// page tables.
func memoryWithOverhead(requestedMB uint64) uint64 {
	const overheadMB = 128
	total := requestedMB + overheadMB
	if total < 128 {
		total = 128
	}
	return total
}

func stateString(state vz.VZVirtualMachineState) string {
	switch state {
	case vz.VZVirtualMachineStateStopped:
		return "stopped"
	case vz.VZVirtualMachineStateRunning:
		return "running"
	case vz.VZVirtualMachineStatePaused:
		return "paused"
	case vz.VZVirtualMachineStateError:
		return "error"
	case vz.VZVirtualMachineStateStarting:
		return "starting"
	case vz.VZVirtualMachineStateStopping:
		return "stopping"
	default:
		return fmt.Sprintf("unknown(%d)", state)
	}
}
