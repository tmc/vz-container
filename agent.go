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
	"path/filepath"

	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/apple/x/vzkit"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/tmc/vz-container/proto"
)

// AgentClient wraps a GRPC connection to vminitd in the guest VM.
type AgentClient struct {
	conn   *grpc.ClientConn
	client pb.SandboxContextClient
	vsock  net.Conn
}

// ConnectAgent connects to the vminitd agent in the guest VM via vsock.
func ConnectAgent(ctx context.Context, vm vz.VZVirtualMachine, queue *VMDispatchQueue) (*AgentClient, error) {
	mgr, err := vzkit.NewVsockManager(vm)
	if err != nil {
		return nil, fmt.Errorf("vsock manager: %w", err)
	}

	// Dispatch vsock connections on the VM's queue (required by VZ framework)
	mgr.DispatchFunc = func(fn func()) {
		queue.Sync(fn)
	}

	// Connect to vminitd on port 1024
	vsockConn, err := mgr.Connect(1024)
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
func (a *AgentClient) MountVolumes(ctx context.Context, mounts []Mount) error {
	for i, m := range mounts {
		tag := m.Tag
		if tag == "" {
			tag = fmt.Sprintf("hostmount%d", i)
		}

		if err := a.Mkdir(ctx, m.Target, 0755, true); err != nil {
			return fmt.Errorf("mkdir %s: %w", m.Target, err)
		}

		var options []string
		if m.ReadOnly {
			options = append(options, "ro")
		}

		if err := a.Mount(ctx, tag, m.Target, "virtiofs", options); err != nil {
			return fmt.Errorf("mount %s -> %s: %w", tag, m.Target, err)
		}

		logf("Mounted virtiofs %s at %s", tag, m.Target)
	}
	return nil
}

// BindMountFiles creates bind mounts in the guest for single file mounts.
func (a *AgentClient) BindMountFiles(ctx context.Context, binds []GuestBindMount) error {
	for _, b := range binds {
		dir := filepath.Dir(b.Target)
		if err := a.Mkdir(ctx, dir, 0755, true); err != nil {
			return fmt.Errorf("mkdir %s: %w", dir, err)
		}

		if err := a.WriteFile(ctx, b.Target, nil, 0644, &pb.WriteFileRequest_WriteFileFlags{
			CreateIfMissing:  true,
			CreateParentDirs: true,
		}); err != nil {
			return fmt.Errorf("create %s: %w", b.Target, err)
		}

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
func (a *AgentClient) CopyOut(ctx context.Context, path string, w io.Writer) (uint64, error) {
	stream, err := a.client.CopyOut(ctx, &pb.CopyOutRequest{Path: path})
	if err != nil {
		return 0, fmt.Errorf("open stream: %w", err)
	}

	chunk, err := stream.Recv()
	if err != nil {
		return 0, fmt.Errorf("recv init: %w", err)
	}
	init := chunk.GetInit()
	if init == nil {
		return 0, fmt.Errorf("first chunk must be CopyOutInit")
	}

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

