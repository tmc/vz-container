//go:build darwin

package main

import (
	"fmt"
	"sync"
	"time"

	"github.com/tmc/appledocs/generated/objc"
	vz "github.com/tmc/appledocs/generated/virtualization"
)

// PuregoVsockResult holds the result of a vsock connection attempt.
type PuregoVsockResult struct {
	FD      int
	SrcPort uint32
	DstPort uint32
	Err     error
	Done    bool
	mu      sync.Mutex
}

// ConnectToVsockPortPurego connects to a vsock port using pure purego (no CGO).
// queueHandle is the dispatch_queue_t the VM was created with.
func ConnectToVsockPortPurego(device vz.VZVirtioSocketDevice, port uint32, queue *VMDispatchQueue) (fd, srcPort, dstPort int, err error) {
	result := &PuregoVsockResult{}

	// Schedule the connect call on the VM's dispatch queue
	// This is required by the VZ framework
	queue.Sync(func() {
		// Create the completion handler block
		block, cleanup := vz.NewVirtioSocketConnectionErrorBlock(func(conn *vz.VZVirtioSocketConnection, err error) {
			result.mu.Lock()
			defer result.mu.Unlock()

			if err != nil {
				result.Err = err
			} else if conn != nil && conn.ID != 0 {
				result.FD = conn.FileDescriptor()
				result.SrcPort = conn.SourcePort()
				result.DstPort = conn.DestinationPort()
			} else {
				result.Err = fmt.Errorf("nil connection returned")
			}
			result.Done = true
		})
		defer cleanup()

		// Call connectToPort:completionHandler: directly
		objc.Send[objc.ID](device.ID, objc.Sel("connectToPort:completionHandler:"), port, block)
	})

	// Wait for the callback with timeout
	timeout := 10 * time.Second
	startTime := time.Now()

	for time.Since(startTime) < timeout {
		result.mu.Lock()
		done := result.Done
		result.mu.Unlock()

		if done {
			break
		}

		// Pump run loop to allow callbacks to fire
		runRunLoopOnce()
		time.Sleep(10 * time.Millisecond)
	}

	result.mu.Lock()
	defer result.mu.Unlock()

	if !result.Done {
		return -1, 0, 0, fmt.Errorf("connection timeout")
	}

	if result.Err != nil {
		return -1, 0, 0, result.Err
	}

	return result.FD, int(result.SrcPort), int(result.DstPort), nil
}

// TestVsockConnectionPurego tests vsock connectivity using pure purego.
func TestVsockConnectionPurego(vm vz.VZVirtualMachine, queue *VMDispatchQueue) error {
	fmt.Println("\n--- Testing vsock connection (purego) ---")

	// Get socket devices from VM
	socketDevices := getVMSocketDevices(vm)
	if len(socketDevices) == 0 {
		return fmt.Errorf("no socket devices found on VM")
	}

	fmt.Printf("Found %d socket device(s)\n", len(socketDevices))

	// Get the first socket device and cast to VZVirtioSocketDevice
	socketDevice := vz.VZVirtioSocketDeviceFrom(socketDevices[0].ID)
	if socketDevice.ID == 0 {
		return fmt.Errorf("failed to get socket device")
	}

	fmt.Printf("Socket device ID: %x\n", socketDevice.ID)

	// Test vsock connection using pure purego
	fmt.Println("Testing vsock connection to port 1024 (via purego)...")

	fd, srcPort, dstPort, err := ConnectToVsockPortPurego(socketDevice, 1024, queue)
	if err != nil {
		return fmt.Errorf("vsock connect: %w", err)
	}

	fmt.Printf("Connected! FD=%d, source=%d, dest=%d\n", fd, srcPort, dstPort)
	fmt.Println("vsock connection test successful!")

	return nil
}

