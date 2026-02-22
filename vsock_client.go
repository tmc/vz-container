package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"time"

	vz "github.com/tmc/appledocs/generated/virtualization"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/tmc/vz-container/proto"
)

var _ = pb.SandboxContextClient(nil) // Keep import for future use

// getVMSocketDevices returns the socket devices from a VM.
func getVMSocketDevices(vm vz.VZVirtualMachine) []vz.VZSocketDevice {
	return vm.SocketDevices()
}

// VsockDialer creates a GRPC dialer that connects via VZ vsock.
type VsockDialer struct {
	device vz.VZVirtioSocketDevice
}

// NewVsockDialer creates a new vsock dialer for the given socket device.
func NewVsockDialer(device vz.VZVirtioSocketDevice) *VsockDialer {
	return &VsockDialer{device: device}
}

// DialContext connects to the guest vsock port.
func (d *VsockDialer) DialContext(ctx context.Context, addr string) (net.Conn, error) {
	// Parse port from address (format: "vsock:port")
	var port uint32 = 1024 // default GRPC port
	if _, err := fmt.Sscanf(addr, "vsock:%d", &port); err != nil {
		// Use default port
	}

	connCh := make(chan vz.VZVirtioSocketConnection, 1)
	errCh := make(chan error, 1)
	done := false

	// Connect using the VZ API
	d.device.ConnectToPortCompletionHandler(port, func(conn *vz.VZVirtioSocketConnection, err error) {
		if err != nil {
			errCh <- err
		} else if conn != nil && conn.ID != 0 {
			connCh <- *conn
		} else {
			errCh <- fmt.Errorf("nil connection returned")
		}
		done = true
	})

	// Pump run loop while waiting for connection
	for !done {
		runRunLoopOnce()
		select {
		case conn := <-connCh:
			fd := conn.FileDescriptor()
			return newFDConn(fd, conn), nil
		case err := <-errCh:
			return nil, err
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
			// Continue pumping run loop
		}
	}

	// Check channels one more time
	select {
	case conn := <-connCh:
		fd := conn.FileDescriptor()
		return newFDConn(fd, conn), nil
	case err := <-errCh:
		return nil, err
	default:
		return nil, fmt.Errorf("connection timed out")
	}
}

// fdConn wraps a file descriptor as a net.Conn.
type fdConn struct {
	fd   int
	file *os.File
	conn vz.VZVirtioSocketConnection
}

func newFDConn(fd int, conn vz.VZVirtioSocketConnection) *fdConn {
	// Duplicate the fd so we can wrap it in os.File
	file := os.NewFile(uintptr(fd), "vsock")
	return &fdConn{fd: fd, file: file, conn: conn}
}

func (c *fdConn) Read(b []byte) (int, error) {
	return c.file.Read(b)
}

func (c *fdConn) Write(b []byte) (int, error) {
	return c.file.Write(b)
}

func (c *fdConn) Close() error {
	c.conn.Close()
	return nil
}

func (c *fdConn) LocalAddr() net.Addr {
	return &vsockAddr{port: c.conn.SourcePort()}
}

func (c *fdConn) RemoteAddr() net.Addr {
	return &vsockAddr{port: c.conn.DestinationPort()}
}

func (c *fdConn) SetDeadline(t time.Time) error {
	return c.file.SetDeadline(t)
}

func (c *fdConn) SetReadDeadline(t time.Time) error {
	return c.file.SetReadDeadline(t)
}

func (c *fdConn) SetWriteDeadline(t time.Time) error {
	return c.file.SetWriteDeadline(t)
}

type vsockAddr struct {
	port uint32
}

func (a *vsockAddr) Network() string { return "vsock" }
func (a *vsockAddr) String() string  { return fmt.Sprintf("vsock:%d", a.port) }

// vsockTestResult stores the result of vsock connection attempt
var vsockTestResult struct {
	conn vz.VZVirtioSocketConnection
	err  error
	done bool
}

// TestVsockConnection tests vsock connectivity to the guest using pure purego.
func TestVsockConnection(ctx context.Context, vm vz.VZVirtualMachine, queue *VMDispatchQueue) error {
	// Delegate to the purego implementation
	return TestVsockConnectionPurego(vm, queue)
}

// getSocketDeviceFromVM extracts the VZVirtioSocketDevice from VM socket devices.
func getSocketDeviceFromVM(vm vz.VZVirtualMachine) (vz.VZVirtioSocketDevice, error) {
	socketDevices := getVMSocketDevices(vm)
	if len(socketDevices) == 0 {
		return vz.VZVirtioSocketDevice{}, fmt.Errorf("no socket devices found")
	}

	// The socket device is a VZVirtioSocketDevice
	device := vz.VZVirtioSocketDeviceFrom(socketDevices[0].ID)
	if device.ID == 0 {
		return vz.VZVirtioSocketDevice{}, fmt.Errorf("invalid socket device")
	}

	return device, nil
}

// ConnectToGuestGRPC establishes a GRPC connection to the guest via vsock.
func ConnectToGuestGRPC(ctx context.Context, vm vz.VZVirtualMachine) (*grpc.ClientConn, error) {
	device, err := getSocketDeviceFromVM(vm)
	if err != nil {
		return nil, err
	}

	dialer := NewVsockDialer(device)
	return grpc.DialContext(ctx, "vsock:1024",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(dialer.DialContext),
	)
}
