// agent.go - GRPC client for communicating with vminitd agent in guest VM.
//
// This establishes GRPC communication over vsock to send commands
// to the container runtime inside the VM.
package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/tmc/appledocs/generated/objc"
	vz "github.com/tmc/appledocs/generated/virtualization"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/tmc/vz-container/proto"
)

// AgentClient wraps a GRPC connection to vminitd in the guest VM.
type AgentClient struct {
	conn   *grpc.ClientConn
	client pb.SandboxContextClient
	vsock  *VsockConn
}

// VsockConn wraps a vsock file descriptor as net.Conn for GRPC.
type VsockConn struct {
	fd       int
	file     *os.File
	srcPort  uint32
	dstPort  uint32
	vzConn   vz.VZVirtioSocketConnection
	isClosed bool
}

// NewVsockConn creates a new VsockConn from a vsock file descriptor.
func NewVsockConn(fd int, srcPort, dstPort uint32, vzConn vz.VZVirtioSocketConnection) *VsockConn {
	return &VsockConn{
		fd:      fd,
		file:    os.NewFile(uintptr(fd), "vsock"),
		srcPort: srcPort,
		dstPort: dstPort,
		vzConn:  vzConn,
	}
}

func (c *VsockConn) Read(b []byte) (int, error) {
	n, err := c.file.Read(b)
	if n > 0 && verbose {
		logf("vsock read: %d bytes from port %d", n, c.dstPort)
	}
	return n, err
}

func (c *VsockConn) Write(b []byte) (int, error) {
	n, err := c.file.Write(b)
	if n > 0 && verbose {
		logf("vsock write: %d bytes to port %d", n, c.dstPort)
	}
	return n, err
}

func (c *VsockConn) Close() error {
	if c.isClosed {
		return nil
	}
	c.isClosed = true
	// Close the VZ connection to properly release resources
	if c.vzConn.ID != 0 {
		c.vzConn.Close()
	}
	return nil
}

func (c *VsockConn) LocalAddr() net.Addr {
	return &vsockNetAddr{port: c.srcPort}
}

func (c *VsockConn) RemoteAddr() net.Addr {
	return &vsockNetAddr{port: c.dstPort}
}

func (c *VsockConn) SetDeadline(t time.Time) error {
	return c.file.SetDeadline(t)
}

func (c *VsockConn) SetReadDeadline(t time.Time) error {
	return c.file.SetReadDeadline(t)
}

func (c *VsockConn) SetWriteDeadline(t time.Time) error {
	return c.file.SetWriteDeadline(t)
}

// vsockNetAddr implements net.Addr for vsock.
type vsockNetAddr struct {
	port uint32
}

func (a *vsockNetAddr) Network() string { return "vsock" }
func (a *vsockNetAddr) String() string  { return fmt.Sprintf("vsock:%d", a.port) }

// ConnectAgent connects to the vminitd agent in the guest VM via vsock.
func ConnectAgent(ctx context.Context, vm vz.VZVirtualMachine, queue *VMDispatchQueue) (*AgentClient, error) {
	// Get vsock device from VM
	socketDevices := getVMSocketDevices(vm)
	if len(socketDevices) == 0 {
		return nil, fmt.Errorf("no socket devices found on VM")
	}

	device := vz.VZVirtioSocketDeviceFrom(socketDevices[0].ID)
	if device.ID == 0 {
		return nil, fmt.Errorf("failed to get socket device")
	}

	// Connect to vminitd on port 1024
	vsockConn, err := connectVsock(ctx, device, 1024, queue)
	if err != nil {
		return nil, fmt.Errorf("vsock connect: %w", err)
	}

	// Create GRPC connection over vsock
	grpcConn, err := grpc.DialContext(ctx, "vsock:1024",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return vsockConn, nil
		}),
	)
	if err != nil {
		vsockConn.Close()
		return nil, fmt.Errorf("grpc dial: %w", err)
	}

	return &AgentClient{
		conn:   grpcConn,
		client: pb.NewSandboxContextClient(grpcConn),
		vsock:  vsockConn,
	}, nil
}

// connectVsock establishes a vsock connection to the specified port.
func connectVsock(ctx context.Context, device vz.VZVirtioSocketDevice, port uint32, queue *VMDispatchQueue) (*VsockConn, error) {
	var result struct {
		fd      int
		srcPort uint32
		dstPort uint32
		vzConn  vz.VZVirtioSocketConnection
		err     error
		done    bool
	}

	// Execute on the VM's dispatch queue (required by VZ framework)
	queue.Sync(func() {
		block, cleanup := vz.NewVirtioSocketConnectionErrorBlock(func(conn *vz.VZVirtioSocketConnection, err error) {
			if err != nil {
				result.err = err
			} else if conn != nil && conn.ID != 0 {
				result.fd = conn.FileDescriptor()
				result.srcPort = conn.SourcePort()
				result.dstPort = conn.DestinationPort()
				result.vzConn = *conn
			} else {
				result.err = fmt.Errorf("nil connection returned")
			}
			result.done = true
		})
		defer cleanup()

		objc.Send[objc.ID](device.ID, objc.Sel("connectToPort:completionHandler:"), port, block)
	})

	// Wait for callback with timeout
	timeout := 10 * time.Second
	startTime := time.Now()

	for time.Since(startTime) < timeout && !result.done {
		runRunLoopOnce()
		time.Sleep(10 * time.Millisecond)
	}

	if !result.done {
		return nil, fmt.Errorf("connection timeout")
	}
	if result.err != nil {
		return nil, result.err
	}

	return NewVsockConn(result.fd, result.srcPort, result.dstPort, result.vzConn), nil
}

// Close closes the agent connection.
func (a *AgentClient) Close() error {
	if a.conn != nil {
		a.conn.Close()
	}
	if a.vsock != nil {
		a.vsock.Close()
	}
	return nil
}

// Client returns the underlying GRPC client.
func (a *AgentClient) Client() pb.SandboxContextClient {
	return a.client
}

// Mkdir creates a directory in the guest VM.
func (a *AgentClient) Mkdir(ctx context.Context, path string, mode uint32, recursive bool) error {
	_, err := a.client.Mkdir(ctx, &pb.MkdirRequest{
		Path:  path,
		Perms: mode,
		All:   recursive,
	})
	return err
}

// Sync flushes filesystem buffers in the guest VM.
func (a *AgentClient) Sync(ctx context.Context) error {
	_, err := a.client.Sync(ctx, &pb.SyncRequest{})
	return err
}

// CreateProcess creates a new process in the guest VM.
func (a *AgentClient) CreateProcess(ctx context.Context, req *pb.CreateProcessRequest) error {
	_, err := a.client.CreateProcess(ctx, req)
	return err
}

// StartProcess starts a previously created process.
func (a *AgentClient) StartProcess(ctx context.Context, id, containerID string) (int32, error) {
	resp, err := a.client.StartProcess(ctx, &pb.StartProcessRequest{
		Id:          id,
		ContainerId: &containerID,
	})
	if err != nil {
		return 0, err
	}
	return resp.Pid, nil
}

// WaitProcess waits for a process to exit.
func (a *AgentClient) WaitProcess(ctx context.Context, id, containerID string) (int32, error) {
	resp, err := a.client.WaitProcess(ctx, &pb.WaitProcessRequest{
		Id:          id,
		ContainerId: &containerID,
	})
	if err != nil {
		return -1, err
	}
	return resp.ExitCode, nil
}

// KillProcess sends a signal to a process.
func (a *AgentClient) KillProcess(ctx context.Context, id, containerID string, signal int32) error {
	_, err := a.client.KillProcess(ctx, &pb.KillProcessRequest{
		Id:          id,
		ContainerId: &containerID,
		Signal:      signal,
	})
	return err
}

// Mount mounts a filesystem in the guest VM.
func (a *AgentClient) Mount(ctx context.Context, source, target, fsType string, options []string) error {
	_, err := a.client.Mount(ctx, &pb.MountRequest{
		Type:        fsType,
		Source:      source,
		Destination: target,
		Options:     options,
	})
	return err
}

// Setenv sets an environment variable in the guest VM.
func (a *AgentClient) Setenv(ctx context.Context, key, value string) error {
	_, err := a.client.Setenv(ctx, &pb.SetenvRequest{
		Key:   key,
		Value: &value,
	})
	return err
}

// ConfigureDns sets DNS configuration in the guest VM.
func (a *AgentClient) ConfigureDns(ctx context.Context, nameservers, search []string) error {
	_, err := a.client.ConfigureDns(ctx, &pb.ConfigureDnsRequest{
		Nameservers:   nameservers,
		SearchDomains: search,
	})
	return err
}

// SetWindowSize sets the terminal size for a process with a PTY.
func (a *AgentClient) SetWindowSize(ctx context.Context, processID, containerID string, rows, cols uint16) error {
	_, err := a.client.ResizeProcess(ctx, &pb.ResizeProcessRequest{
		Id:          processID,
		ContainerId: &containerID,
		Rows:        uint32(rows),
		Columns:     uint32(cols),
	})
	return err
}

// MountVolumes mounts virtiofs shares in the guest VM.
// Tags follow the pattern "hostmount0", "hostmount1", etc., unless
// overridden by the mount's Tag field.
func (a *AgentClient) MountVolumes(ctx context.Context, mounts []Mount) error {
	for i, m := range mounts {
		tag := m.Tag
		if tag == "" {
			tag = fmt.Sprintf("hostmount%d", i)
		}

		// Create target directory
		if err := a.Mkdir(ctx, m.Target, 0755, true); err != nil {
			return fmt.Errorf("mkdir %s: %w", m.Target, err)
		}

		// Build mount options
		var options []string
		if m.ReadOnly {
			options = append(options, "ro")
		}

		// Mount virtiofs
		if err := a.Mount(ctx, tag, m.Target, "virtiofs", options); err != nil {
			return fmt.Errorf("mount %s -> %s: %w", tag, m.Target, err)
		}

		logf("Mounted virtiofs %s at %s", tag, m.Target)
	}
	return nil
}

// BindMountFiles creates bind mounts in the guest for single file mounts.
// After the holding directories are mounted via virtiofs, this creates
// the final bind mounts from holding dir files to their target paths.
func (a *AgentClient) BindMountFiles(ctx context.Context, binds []GuestBindMount) error {
	for _, b := range binds {
		// Create parent directory of the target
		dir := filepath.Dir(b.Target)
		if err := a.Mkdir(ctx, dir, 0755, true); err != nil {
			return fmt.Errorf("mkdir %s: %w", dir, err)
		}

		// Create the target file (touch) so bind mount has a target
		if err := a.WriteFile(ctx, b.Target, nil, 0644, &pb.WriteFileRequest_WriteFileFlags{
			CreateIfMissing:  true,
			CreateParentDirs: true,
		}); err != nil {
			return fmt.Errorf("create %s: %w", b.Target, err)
		}

		// Bind mount from holding dir to target
		var options []string
		options = append(options, "bind")
		if b.ReadOnly {
			options = append(options, "ro")
		}
		if err := a.Mount(ctx, b.Source, b.Target, "none", options); err != nil {
			return fmt.Errorf("bind mount %s -> %s: %w", b.Source, b.Target, err)
		}

		logf("Bind mounted file %s at %s", b.Source, b.Target)
	}
	return nil
}

// GetNetworkInterfaces gets the list of network interfaces.
func (a *AgentClient) GetNetworkInterfaces(ctx context.Context) (*pb.GetNetworkInterfacesResponse, error) {
	return a.client.GetNetworkInterfaces(ctx, &pb.GetNetworkInterfacesRequest{})
}

// WriteFile writes data to a file in the guest VM.
func (a *AgentClient) WriteFile(ctx context.Context, path string, data []byte, mode uint32, flags *pb.WriteFileRequest_WriteFileFlags) error {
	_, err := a.client.WriteFile(ctx, &pb.WriteFileRequest{
		Path:  path,
		Data:  data,
		Mode:  mode,
		Flags: flags,
	})
	return err
}

const agentCopyChunkSize = 1 << 20 // 1MB

// CopyIn copies data from the provided reader into a file in the guest.
func (a *AgentClient) CopyIn(ctx context.Context, path string, mode uint32, createParents bool, r io.Reader) error {
	stream, err := a.client.CopyIn(ctx)
	if err != nil {
		return fmt.Errorf("open stream: %w", err)
	}

	// Send init chunk.
	if err := stream.Send(&pb.CopyInChunk{
		Content: &pb.CopyInChunk_Init{
			Init: &pb.CopyInInit{
				Path:          path,
				Mode:          mode,
				CreateParents: createParents,
			},
		},
	}); err != nil {
		return fmt.Errorf("send init: %w", err)
	}

	// Stream data.
	buf := make([]byte, agentCopyChunkSize)
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			if err := stream.Send(&pb.CopyInChunk{
				Content: &pb.CopyInChunk_Data{Data: buf[:n]},
			}); err != nil {
				return fmt.Errorf("send data: %w", err)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return fmt.Errorf("read: %w", readErr)
		}
	}

	if _, err := stream.CloseAndRecv(); err != nil {
		return fmt.Errorf("close: %w", err)
	}
	return nil
}

// CopyOut copies a file from the guest to the provided writer.
// Returns the total file size as reported by the guest.
func (a *AgentClient) CopyOut(ctx context.Context, path string, w io.Writer) (uint64, error) {
	stream, err := a.client.CopyOut(ctx, &pb.CopyOutRequest{Path: path})
	if err != nil {
		return 0, fmt.Errorf("open stream: %w", err)
	}

	// First chunk should be init.
	chunk, err := stream.Recv()
	if err != nil {
		return 0, fmt.Errorf("recv init: %w", err)
	}
	init := chunk.GetInit()
	if init == nil {
		return 0, fmt.Errorf("first chunk must be CopyOutInit")
	}

	// Stream data.
	for {
		chunk, err = stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("recv data: %w", err)
		}
		data := chunk.GetData()
		if len(data) > 0 {
			if _, err := w.Write(data); err != nil {
				return 0, fmt.Errorf("write: %w", err)
			}
		}
	}

	return init.TotalSize, nil
}
