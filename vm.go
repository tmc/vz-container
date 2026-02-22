package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"github.com/tmc/appledocs/generated/foundation"
	vz "github.com/tmc/appledocs/generated/virtualization"
)

// ContainerVM represents a container running in a VZ virtual machine.
type ContainerVM struct {
	ID       string
	Config   *RunConfig
	VM       vz.VZVirtualMachine
	Queue    *VMDispatchQueue // dispatch queue for VM operations
	RootFS   string           // path to EXT4 rootfs image
	StateDir string           // container state directory
}

// VMConfig holds VM configuration parameters.
type VMConfig struct {
	CPUs          uint
	MemoryMB      uint64
	RootFS        string  // EXT4 disk image for container rootfs
	Kernel        string  // Linux kernel path
	Initrd        string  // Initrd path
	Cmdline       string  // Kernel command line
	Volumes       []Mount // Host volumes to mount
	SerialToStdio bool    // Send serial console to stdio (for debugging)
	SerialLogPath string  // Path to serial console log file (when not stdio)
}

// Mount represents a volume mount.
type Mount struct {
	Source   string // host path
	Target   string // container path
	ReadOnly bool
	Tag      string // optional virtiofs tag override (default: hostmountN)
}

// NewContainerVM creates a new container VM with the given configuration.
func NewContainerVM(id string, cfg *RunConfig, vmCfg *VMConfig) (*ContainerVM, error) {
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

	// Build VZ configuration
	vzConfig, err := buildContainerVMConfig(vmCfg)
	if err != nil {
		return nil, fmt.Errorf("build VM config: %w", err)
	}

	// Create dispatch queue for VM operations
	cvm.Queue = NewVMDispatchQueue("com.vz-container." + id)

	// Retain the config to prevent premature deallocation
	RetainVMConfig(vzConfig)

	// Validate configuration
	if err := ValidateVMConfiguration(vzConfig); err != nil {
		return nil, fmt.Errorf("validate VM config: %w", err)
	}

	// Create VM with queue
	cvm.VM = CreateVMWithQueue(vzConfig, cvm.Queue)
	if cvm.VM.ID == 0 {
		return nil, fmt.Errorf("failed to create VM")
	}

	return cvm, nil
}

// buildContainerVMConfig builds a VZVirtualMachineConfiguration for a container.
func buildContainerVMConfig(cfg *VMConfig) (vz.VZVirtualMachineConfiguration, error) {
	config := vz.NewVZVirtualMachineConfiguration()

	// Virtio filesystem devices
	var fsDevices []vz.VZDirectorySharingDeviceConfiguration

	// CPU and memory
	cpus := cfg.CPUs
	if cpus == 0 {
		cpus = 1
	}
	config.SetCPUCount(cpus)
	config.SetMemorySize(memoryWithOverhead(cfg.MemoryMB) * 1024 * 1024)

	// Generic platform for Linux
	platformConfig := vz.NewVZGenericPlatformConfiguration()
	machineID := vz.NewVZGenericMachineIdentifier()
	platformConfig.SetMachineIdentifier(&machineID)
	platConfig := vz.VZPlatformConfigurationFrom(platformConfig.ID)
	config.SetPlatform(&platConfig)

	// Linux boot loader
	if cfg.Kernel == "" {
		return config, fmt.Errorf("kernel path required")
	}

	kernelURL := foundation.NewURLFileURLWithPath(cfg.Kernel)
	bootloader := vz.NewLinuxBootLoaderWithKernelURL(kernelURL)

	if cfg.Initrd != "" {
		initrdURL := foundation.NewURLFileURLWithPath(cfg.Initrd)
		bootloader.SetInitialRamdiskURL(initrdURL)
	}

	// Container-optimized command line
	cmdline := cfg.Cmdline
	if cmdline == "" {
		// Minimal command line for container workloads
		// vminitd handles mounting /dev/vda to /rootfs
		cmdline = "console=hvc0 rw quiet init=/init"
	}
	bootloader.SetCommandLine(cmdline)
	bl := vz.VZBootLoaderFrom(bootloader.ID)
	config.SetBootLoader(&bl)

	// Root filesystem (Directory or EXT4 Image)
	if cfg.RootFS != "" {
		info, err := os.Stat(cfg.RootFS)
		if err == nil && info.IsDir() {
			// Directory: Mount as VirtioFS tag "containerfs"
			shareConfig := CreateDirectoryShare(cfg.RootFS, false) // ReadWrite
			if shareConfig.ID != 0 {
				fsConfig := vz.NewVirtioFileSystemDeviceConfigurationWithTag("containerfs")
				dirShare := vz.VZDirectoryShareFrom(shareConfig.ID)
				fsConfig.SetShare(&dirShare)
				fsDevices = append(fsDevices, vz.VZDirectorySharingDeviceConfigurationFrom(fsConfig.ID))
			}
		} else {
			// File: Mount as Block Device
			rootURL := foundation.NewURLFileURLWithPath(cfg.RootFS)
			rootAttachment := CreateDiskAttachment(rootURL, false)
			if rootAttachment.ID != 0 {
				storageAttachment := vz.VZStorageDeviceAttachmentFrom(rootAttachment.ID)
				rootStorage := vz.NewVirtioBlockDeviceConfigurationWithAttachment(&storageAttachment)
				setStorageDevices(config, rootStorage)
			}
		}
	}

	// Virtio filesystem for host volume mounts
	for i, mount := range cfg.Volumes {
		shareConfig := CreateDirectoryShare(mount.Source, mount.ReadOnly)
		if shareConfig.ID != 0 {
			tag := mount.Tag
			if tag == "" {
				tag = fmt.Sprintf("hostmount%d", i)
			}
			fsConfig := vz.NewVirtioFileSystemDeviceConfigurationWithTag(tag)
			dirShare := vz.VZDirectoryShareFrom(shareConfig.ID)
			fsConfig.SetShare(&dirShare)
			fsDevices = append(fsDevices, vz.VZDirectorySharingDeviceConfigurationFrom(fsConfig.ID))
		}
	}
	if len(fsDevices) > 0 {
		config.SetDirectorySharingDevices(fsDevices)
	}

	// Rosetta 2 support
	// Check if Rosetta is supported (macOS 13+) and installed
	// Note: We use the helper from objc_helpers.go if available, or direct API
	// Since we are using generated bindings, we check availability static method if mapped
	// or just try to instantiate.

	// Check availability (best effort based on standard VZ API)
	// Bindings might expose VZLinuxRosettaDirectoryShareAvailability
	// For now, we'll try to create it and see if it works/id != 0

	rosettaShare := vz.NewVZLinuxRosettaDirectoryShare()
	if rosettaShare.ID != 0 {
		rosettaConfig := vz.NewVirtioFileSystemDeviceConfigurationWithTag("rosetta")
		rosettaDirShare := vz.VZDirectoryShareFrom(rosettaShare.ID)
		rosettaConfig.SetShare(&rosettaDirShare)
		fsDevices = append(fsDevices, vz.VZDirectorySharingDeviceConfigurationFrom(rosettaConfig.ID))
	}

	// Set all directory sharing devices at once
	if len(fsDevices) > 0 {
		config.SetDirectorySharingDevices(fsDevices)
	}

	// Vsock for host-guest communication
	vsockConfig := vz.NewVZVirtioSocketDeviceConfiguration()
	if vsockConfig.ID != 0 {
		setSocketDevices(config, vsockConfig)
	}

	// Serial console: route to stdio (debug) or log file (default).
	// Default routes to a log file so kernel boot messages don't
	// interleave with exec command output on stdout.
	if cfg.SerialToStdio {
		serialConfig := CreateSerialConsoleConfig()
		if serialConfig.ID != 0 {
			setSerialPorts(config, serialConfig)
		}
	} else {
		logPath := cfg.SerialLogPath
		if logPath == "" {
			logPath = filepath.Join(dataDir, "serial.log")
		}
		serialConfig := CreateFileSerialConsoleConfig(logPath)
		if serialConfig.ID != 0 {
			setSerialPorts(config, serialConfig)
		}
	}

	// Network
	natAttachment := vz.NewVZNATNetworkDeviceAttachment()
	networkConfig := vz.NewVZVirtioNetworkDeviceConfiguration()
	netAttachment := vz.VZNetworkDeviceAttachmentFrom(natAttachment.ID)
	networkConfig.SetAttachment(&netAttachment)
	macAddr := vz.GetVZMACAddressClass().RandomLocallyAdministeredAddress()
	if macAddr.ID != 0 {
		networkConfig.SetMACAddress(&macAddr)
	}
	setNetworkDevices(config, networkConfig)

	// Entropy device
	entropyConfig := vz.NewVZVirtioEntropyDeviceConfiguration()
	setEntropyDevices(config, entropyConfig)

	// Memory balloon for dynamic memory management
	balloonConfig := vz.NewVZVirtioTraditionalMemoryBalloonDeviceConfiguration()
	if balloonConfig.ID != 0 {
		setMemoryBalloonDevices(config, balloonConfig)
	}

	return config, nil
}

// Start starts the container VM.
func (cvm *ContainerVM) Start(ctx context.Context) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Retain VM to prevent premature deallocation
	RetainVM(cvm.VM)

	// Check if VM can start
	if !CanVMStartWithQueue(cvm.Queue, cvm.VM) {
		state := GetVMStateWithQueue(cvm.Queue, cvm.VM)
		return fmt.Errorf("VM cannot start in state: %s", stateString(state))
	}

	// Start VM
	errCh := make(chan error, 1)
	done := false
	StartVMWithQueue(cvm.Queue, cvm.VM, func(nsErr error) {
		errCh <- nsErr
		done = true
	})

	// Pump run loop while waiting for start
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
			// Continue pumping run loop
		}
	}

	return nil
}

// Stop stops the container VM. If the VM was never started (created state),
// it is cleaned up without attempting a stop request.
func (cvm *ContainerVM) Stop(ctx context.Context) error {
	state := GetVMStateWithQueue(cvm.Queue, cvm.VM)
	if state == vz.VZVirtualMachineStateStopped {
		return nil
	}

	if !CanVMStopWithQueue(cvm.Queue, cvm.VM) {
		// VM is in a state that cannot be stopped (e.g., created but not started).
		// Clean up state directory and return.
		os.RemoveAll(cvm.StateDir)
		return nil
	}

	errCh := make(chan error, 1)
	done := false
	StopVMWithQueue(cvm.Queue, cvm.VM, func(err error) {
		errCh <- err
		done = true
	})

	// Pump run loop while waiting for stop
	for !done {
		runRunLoopOnce()
		select {
		case err := <-errCh:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
			// Continue pumping run loop
		}
	}

	return nil
}

// Wait waits for the container VM to exit.
func (cvm *ContainerVM) Wait(ctx context.Context) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		// Pump run loop to process callbacks
		runRunLoopOnce()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			state := GetVMStateWithQueue(cvm.Queue, cvm.VM)
			if state == vz.VZVirtualMachineStateStopped {
				return nil
			}
			if state == vz.VZVirtualMachineStateError {
				return fmt.Errorf("VM error")
			}
		}
	}
}

// Helper functions for VZ configuration

func setStorageDevices(config vz.VZVirtualMachineConfiguration, device vz.VZVirtioBlockDeviceConfiguration) {
	config.SetStorageDevices([]vz.VZStorageDeviceConfiguration{
		vz.VZStorageDeviceConfigurationFrom(device.ID),
	})
}

func setNetworkDevices(config vz.VZVirtualMachineConfiguration, device vz.VZVirtioNetworkDeviceConfiguration) {
	config.SetNetworkDevices([]vz.VZNetworkDeviceConfiguration{
		vz.VZNetworkDeviceConfigurationFrom(device.ID),
	})
}

func setEntropyDevices(config vz.VZVirtualMachineConfiguration, device vz.VZVirtioEntropyDeviceConfiguration) {
	config.SetEntropyDevices([]vz.VZEntropyDeviceConfiguration{
		vz.VZEntropyDeviceConfigurationFrom(device.ID),
	})
}

func setSocketDevices(config vz.VZVirtualMachineConfiguration, device vz.VZVirtioSocketDeviceConfiguration) {
	config.SetSocketDevices([]vz.VZSocketDeviceConfiguration{
		vz.VZSocketDeviceConfigurationFrom(device.ID),
	})
}

func setSerialPorts(config vz.VZVirtualMachineConfiguration, device vz.VZVirtioConsoleDeviceSerialPortConfiguration) {
	config.SetSerialPorts([]vz.VZSerialPortConfiguration{
		vz.VZSerialPortConfigurationFrom(device.ID),
	})
}

func setMemoryBalloonDevices(config vz.VZVirtualMachineConfiguration, device vz.VZVirtioTraditionalMemoryBalloonDeviceConfiguration) {
	config.SetMemoryBalloonDevices([]vz.VZMemoryBalloonDeviceConfiguration{
		vz.VZMemoryBalloonDeviceConfigurationFrom(device.ID),
	})
}

// memoryWithOverhead adds overhead for the guest kernel, vminitd agent, and
// page tables. The VM needs more memory than the container requests because
// the kernel, init system, and filesystem caches consume some.
func memoryWithOverhead(requestedMB uint64) uint64 {
	const overheadMB = 128 // kernel + vminitd + page tables
	total := requestedMB + overheadMB
	// Clamp to reasonable physical limits (VZ framework minimum is 128MB)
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
