package main

import (
	"context"

	vz "github.com/tmc/apple/virtualization"

)

// getVMSocketDevices returns the socket devices from a VM.
func getVMSocketDevices(vm vz.VZVirtualMachine) []vz.VZSocketDevice {
	return vm.SocketDevices()
}

// TestVsockConnection tests vsock connectivity to the guest using pure purego.
func TestVsockConnection(ctx context.Context, vm vz.VZVirtualMachine, queue *VMDispatchQueue) error {
	return TestVsockConnectionPurego(vm, queue)
}
