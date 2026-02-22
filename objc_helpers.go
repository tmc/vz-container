// objc_helpers.go - Objective-C helpers for VM operations.
//
// This file now delegates to vmkit for dispatch queue, VM lifecycle,
// storage, and serial console operations. Local wrappers and type
// aliases are kept for compatibility with existing callsites.
package main

import (
	"os"

	"github.com/tmc/appledocs/generated/foundation"
	vz "github.com/tmc/appledocs/generated/virtualization"
	"github.com/tmc/vzkit"
)

// VMDispatchQueue is an alias for vzkit.Queue.
// All existing callsites that accept *VMDispatchQueue continue to work.
type VMDispatchQueue = vzkit.Queue

// NewVMDispatchQueue creates a serial dispatch queue for VM operations.
func NewVMDispatchQueue(label string) *VMDispatchQueue {
	return vzkit.NewQueue(label)
}

// CreateVMWithQueue creates a VZVirtualMachine with a specific dispatch queue.
func CreateVMWithQueue(config vz.VZVirtualMachineConfiguration, queue *VMDispatchQueue) vz.VZVirtualMachine {
	return vzkit.CreateVM(config, queue)
}

// CreateDiskAttachment creates VZDiskImageStorageDeviceAttachment with proper error handling.
func CreateDiskAttachment(url foundation.NSURL, readOnly bool) vz.VZDiskImageStorageDeviceAttachment {
	rv, err := vz.NewDiskImageStorageDeviceAttachmentWithURLReadOnlyError(url, readOnly)
	if err != nil {
		logf("CreateDiskAttachment error: %v", err)
	}
	if rv.ID != 0 {
		rv.Retain()
	}
	return rv
}

// ValidateVMConfiguration validates a VM configuration and returns any error.
func ValidateVMConfiguration(config vz.VZVirtualMachineConfiguration) error {
	return vzkit.ValidateConfig(config)
}

// VMError represents a VM-related error.
type VMError struct {
	Message string
}

func (e *VMError) Error() string {
	return e.Message
}

// RetainVMConfig retains a VZVirtualMachineConfiguration.
func RetainVMConfig(config vz.VZVirtualMachineConfiguration) {
	if config.ID != 0 {
		config.Retain()
	}
}

// RetainVM retains a VZVirtualMachine.
func RetainVM(vm vz.VZVirtualMachine) {
	if vm.ID != 0 {
		vm.Retain()
	}
}

// GetVMStateWithQueue gets the VM state using the dispatch queue.
func GetVMStateWithQueue(queue *VMDispatchQueue, vm vz.VZVirtualMachine) vz.VZVirtualMachineState {
	return vzkit.VMState(queue, vm)
}

// CanVMStartWithQueue checks if the VM can start.
func CanVMStartWithQueue(queue *VMDispatchQueue, vm vz.VZVirtualMachine) bool {
	return vzkit.CanStart(queue, vm)
}

// CanVMStopWithQueue checks if the VM can stop.
func CanVMStopWithQueue(queue *VMDispatchQueue, vm vz.VZVirtualMachine) bool {
	return vzkit.CanStop(queue, vm)
}

// StartVMWithQueue starts the VM using the dispatch queue.
func StartVMWithQueue(queue *VMDispatchQueue, vm vz.VZVirtualMachine, completion func(error)) {
	vzkit.StartVM(queue, vm, completion)
}

// StopVMWithQueue stops the VM using the dispatch queue.
func StopVMWithQueue(queue *VMDispatchQueue, vm vz.VZVirtualMachine, completion func(error)) {
	vzkit.StopVM(queue, vm, completion)
}

// CreateFileHandleSerialPortAttachment creates a VZFileHandleSerialPortAttachment for stdio.
func CreateFileHandleSerialPortAttachment(readFd, writeFd int) vz.VZFileHandleSerialPortAttachment {
	readHandle := foundation.GetNSFileHandleClass().Alloc().InitWithFileDescriptor(readFd)
	readHandle.Retain()
	writeHandle := foundation.GetNSFileHandleClass().Alloc().InitWithFileDescriptor(writeFd)
	writeHandle.Retain()
	attachment := vz.GetVZFileHandleSerialPortAttachmentClass().Alloc().
		InitWithFileHandleForReadingFileHandleForWriting(readHandle, writeHandle)
	attachment.Retain()
	return attachment
}

// CreateStdioSerialPortAttachment creates a serial port attachment connected to stdin/stdout.
func CreateStdioSerialPortAttachment() vz.VZFileHandleSerialPortAttachment {
	return CreateFileHandleSerialPortAttachment(int(os.Stdin.Fd()), int(os.Stdout.Fd()))
}

// CreateSerialConsoleConfig creates a VZVirtioConsoleDeviceSerialPortConfiguration with stdio attachment.
func CreateSerialConsoleConfig() vz.VZVirtioConsoleDeviceSerialPortConfiguration {
	config, err := vzkit.CreateStdioSerialConsole()
	if err != nil {
		logf("CreateSerialConsoleConfig: %v", err)
		return vz.VZVirtioConsoleDeviceSerialPortConfiguration{}
	}
	return config
}

// CreateFileSerialConsoleConfig creates a serial console that writes to a log
// file and reads from /dev/null. This prevents kernel boot messages from
// interleaving with exec command output on stdout.
func CreateFileSerialConsoleConfig(logPath string) vz.VZVirtioConsoleDeviceSerialPortConfiguration {
	// Open /dev/null for reading (serial input)
	nullFile, err := os.Open(os.DevNull)
	if err != nil {
		logf("CreateFileSerialConsoleConfig: open devnull: %v", err)
		return vz.VZVirtioConsoleDeviceSerialPortConfiguration{}
	}

	// Open or create log file for writing (serial output)
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		nullFile.Close()
		logf("CreateFileSerialConsoleConfig: open log: %v", err)
		return vz.VZVirtioConsoleDeviceSerialPortConfiguration{}
	}

	config, err := vzkit.CreateSerialConsole(int(nullFile.Fd()), int(logFile.Fd()))
	if err != nil {
		nullFile.Close()
		logFile.Close()
		logf("CreateFileSerialConsoleConfig: %v", err)
		return vz.VZVirtioConsoleDeviceSerialPortConfiguration{}
	}
	// Note: files are intentionally not closed — the VZ framework holds the fds.
	return config
}

// CreateDirectoryShare creates a VZSingleDirectoryShare for virtiofs.
func CreateDirectoryShare(path string, readOnly bool) vz.VZSingleDirectoryShare {
	share, err := vzkit.CreateDirectoryShare(path, readOnly)
	if err != nil {
		logf("CreateDirectoryShare: %v", err)
		return vz.VZSingleDirectoryShare{}
	}
	return share
}

