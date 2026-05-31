// agent.go - GRPC client for communicating with vminitd agent in guest VM.
//
// This establishes GRPC communication over vsock to send commands
// to the container runtime inside the VM.
package main

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"time"

	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/apple/x/vzkit"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/tmc/vz-container/proto"
)

// AgentClient wraps a GRPC connection to vminitd in the guest VM.
type AgentClient struct {
	conn       *grpc.ClientConn
	client     pb.SandboxContextClient
	vsock      net.Conn
	copyDevice vz.VZVirtioSocketDevice
	copyQueue  *VMDispatchQueue
	listenCopy func(uint32) (copyListener, error)
}

type copyListener interface {
	Accept() (net.Conn, error)
	Close() error
}

type hostCopyListener struct {
	*VsockListener
}

func (l hostCopyListener) Accept() (net.Conn, error) {
	return l.VsockListener.Accept()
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

	var copyDevice vz.VZVirtioSocketDevice
	if socketDevices := vm.SocketDevices(); len(socketDevices) > 0 {
		copyDevice = vz.VZVirtioSocketDeviceFromID(socketDevices[0].GetID())
	}

	agent := &AgentClient{
		conn:       grpcConn,
		client:     pb.NewSandboxContextClient(grpcConn),
		vsock:      vsockConn,
		copyDevice: copyDevice,
		copyQueue:  queue,
	}
	if err := agent.Sync(ctx); err != nil {
		agent.Close()
		return nil, fmt.Errorf("agent ready: %w", err)
	}
	return agent, nil
}

// DialAgentSocket connects to an agent relay Unix socket.
func DialAgentSocket(ctx context.Context, socketPath string) (*AgentClient, error) {
	grpcConn, err := grpc.DialContext(ctx, "unix:"+socketPath,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socketPath)
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("grpc dial: %w", err)
	}

	agent := &AgentClient{
		conn:   grpcConn,
		client: pb.NewSandboxContextClient(grpcConn),
	}
	if err := agent.Sync(ctx); err != nil {
		agent.Close()
		return nil, fmt.Errorf("agent ready: %w", err)
	}
	return agent, nil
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

func (a *AgentClient) canCopyViaVsock() bool {
	return a.listenCopy != nil || (a.copyQueue != nil && a.copyDevice.ID != 0)
}

func (a *AgentClient) newCopyListener(port uint32) (copyListener, error) {
	if a.listenCopy != nil {
		return a.listenCopy(port)
	}
	if a.copyQueue == nil || a.copyDevice.ID == 0 {
		return nil, errors.New("copy vsock listener unavailable")
	}
	l, err := NewVsockListener(a.copyDevice, port, a.copyQueue)
	if err != nil {
		return nil, err
	}
	return hostCopyListener{VsockListener: l}, nil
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
		ContainerID: &containerID,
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
		ContainerID: &containerID,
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
		ContainerID: &containerID,
		Signal:      signal,
	})
	return err
}

// DeleteProcess removes a process from the guest agent.
func (a *AgentClient) DeleteProcess(ctx context.Context, id, containerID string) error {
	_, err := a.client.DeleteProcess(ctx, &pb.DeleteProcessRequest{
		Id:          id,
		ContainerID: &containerID,
	})
	return err
}

// CloseProcessStdin closes stdin for a process in the guest agent.
func (a *AgentClient) CloseProcessStdin(ctx context.Context, id, containerID string) error {
	_, err := a.client.CloseProcessStdin(ctx, &pb.CloseProcessStdinRequest{
		Id:          id,
		ContainerID: &containerID,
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
		Location:      "/",
		Nameservers:   nameservers,
		SearchDomains: search,
	})
	return err
}

// ConfigureHosts writes host entries in the guest VM.
func (a *AgentClient) ConfigureHosts(ctx context.Context, location string, entries []*pb.ConfigureHostsRequest_HostsEntry, comment string) error {
	req := &pb.ConfigureHostsRequest{
		Location: location,
		Entries:  entries,
	}
	if comment != "" {
		req.Comment = &comment
	}
	_, err := a.client.ConfigureHosts(ctx, req)
	return err
}

// Sysctl applies sysctl settings in the guest VM.
func (a *AgentClient) Sysctl(ctx context.Context, settings map[string]string) error {
	_, err := a.client.Sysctl(ctx, &pb.SysctlRequest{Settings: settings})
	return err
}

// ContainerStatistics returns resource usage statistics for containers.
func (a *AgentClient) ContainerStatistics(ctx context.Context, ids []string, categories []pb.StatCategory) ([]*pb.ContainerStats, error) {
	resp, err := a.client.ContainerStatistics(ctx, &pb.ContainerStatisticsRequest{
		ContainerIds: ids,
		Categories:   categories,
	})
	if err != nil {
		return nil, err
	}
	return resp.Containers, nil
}

// SetWindowSize sets the terminal size for a process with a PTY.
func (a *AgentClient) SetWindowSize(ctx context.Context, processID, containerID string, rows, cols uint16) error {
	_, err := a.client.ResizeProcess(ctx, &pb.ResizeProcessRequest{
		Id:          processID,
		ContainerID: &containerID,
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

// Stat returns metadata for a path in the guest filesystem.
func (a *AgentClient) Stat(ctx context.Context, path string) (*pb.Stat, error) {
	resp, err := a.client.Stat(ctx, &pb.StatRequest{Path: path})
	if err != nil {
		return nil, err
	}
	if resp.GetError() != "" {
		return nil, errors.New(resp.GetError())
	}
	if resp.GetStat() == nil {
		return nil, errors.New("missing stat response")
	}
	return resp.GetStat(), nil
}

const agentCopyChunkSize = 1 << 20 // 1MB

type CopyOutInfo struct {
	TotalSize uint64
	Archive   bool
	Name      string
}

// CopyInOptions controls a CopyIn transfer.
type CopyInOptions struct {
	Mode          uint32 // file mode for raw-file copies (ignored for archives)
	CreateParents bool   // create missing parent directories
	Archive       bool   // data is an uncompressed tar stream to extract at path
	Compress      bool   // gzip the data stream in transit
}

// CopyIn copies data from the provided reader into a file in the guest.
func (a *AgentClient) CopyIn(ctx context.Context, path string, mode uint32, createParents bool, r io.Reader) error {
	return a.copyIn(ctx, path, CopyInOptions{Mode: mode, CreateParents: createParents}, r)
}

// CopyInArchive extracts an uncompressed tar stream into path in the guest.
func (a *AgentClient) CopyInArchive(ctx context.Context, path string, r io.Reader) error {
	return a.copyIn(ctx, path, CopyInOptions{Archive: true}, r)
}

// CopyInWith copies data into the guest with explicit options (e.g. compression).
func (a *AgentClient) CopyInWith(ctx context.Context, path string, opts CopyInOptions, r io.Reader) error {
	return a.copyIn(ctx, path, opts, r)
}

func (a *AgentClient) copyIn(ctx context.Context, path string, opts CopyInOptions, r io.Reader) error {
	if a.canCopyViaVsock() && (!opts.Compress || opts.Archive) {
		return a.copyInViaVsock(ctx, path, opts, r)
	}
	return a.copyInGRPC(ctx, path, opts, r)
}

func (a *AgentClient) copyInGRPC(ctx context.Context, path string, opts CopyInOptions, r io.Reader) error {
	stream, err := a.client.CopyIn(ctx)
	if err != nil {
		return fmt.Errorf("open stream: %w", err)
	}

	if err := stream.Send(&pb.CopyInChunk{
		Content: &pb.CopyInChunk_Init{
			Init: &pb.CopyInInit{
				Path:          path,
				Mode:          opts.Mode,
				CreateParents: opts.CreateParents,
				Archive:       opts.Archive,
				Compressed:    opts.Compress,
			},
		},
	}); err != nil {
		return fmt.Errorf("send init: %w", err)
	}

	// chunkWriter sends each Write as a CopyInChunk data message. gzip, when
	// enabled, wraps it so the guest sees a compressed byte stream.
	var w io.Writer = copyInChunkWriter{stream: stream}
	var gz *gzip.Writer
	if opts.Compress {
		var gzErr error
		if gz, gzErr = gzip.NewWriterLevel(w, gzip.BestSpeed); gzErr != nil {
			return fmt.Errorf("create gzip writer: %w", gzErr)
		}
		w = gz
	}

	if _, err := io.CopyBuffer(w, r, make([]byte, agentCopyChunkSize)); err != nil {
		return fmt.Errorf("send data: %w", err)
	}
	if gz != nil {
		if err := gz.Close(); err != nil {
			return fmt.Errorf("flush gzip: %w", err)
		}
	}

	if _, err := stream.CloseAndRecv(); err != nil {
		return fmt.Errorf("close: %w", err)
	}
	return nil
}

const copyConnectTimeout = 10 * time.Second

type copyMetadata struct {
	Archive   bool
	TotalSize uint64
}

func (a *AgentClient) copyInViaVsock(ctx context.Context, path string, opts CopyInOptions, r io.Reader) error {
	port := AllocateVsockPort()
	listener, err := a.newCopyListener(port)
	if err != nil {
		return fmt.Errorf("listen copy port %d: %w", port, err)
	}
	defer listener.Close()

	errc := make(chan error, 1)
	go func() {
		errc <- a.copyControl(ctx, &pb.CopyRequest{
			Direction:     pb.CopyRequest_COPY_IN,
			Path:          path,
			Mode:          opts.Mode,
			CreateParents: opts.CreateParents,
			VsockPort:     port,
			IsArchive:     opts.Archive,
		}, nil)
	}()

	conn, err := acceptCopyConn(ctx, listener)
	if err != nil {
		return err
	}

	var w io.Writer = conn
	var gz *gzip.Writer
	if opts.Archive {
		var gzErr error
		gz, gzErr = gzip.NewWriterLevel(w, gzip.BestSpeed)
		if gzErr != nil {
			conn.Close()
			return fmt.Errorf("create gzip writer: %w", gzErr)
		}
		w = gz
	}

	copyErr := copyBuffer(w, r)
	if gz != nil {
		if err := gz.Close(); copyErr == nil && err != nil {
			copyErr = fmt.Errorf("flush gzip: %w", err)
		}
	}
	closeErr := conn.Close()
	rpcErr := <-errc
	if copyErr != nil {
		return fmt.Errorf("send data: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close copy connection: %w", closeErr)
	}
	return rpcErr
}

func (a *AgentClient) copyControl(ctx context.Context, req *pb.CopyRequest, onMetadata func(copyMetadata)) error {
	stream, err := a.client.Copy(ctx, req)
	if err != nil {
		return fmt.Errorf("copy: %w", err)
	}
	sawComplete := false
	for {
		resp, err := stream.Recv()
		if err == io.EOF {
			if !sawComplete {
				return errors.New("copy: missing complete response")
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("copy recv: %w", err)
		}
		if resp.GetError() != "" {
			return errors.New(resp.GetError())
		}
		switch resp.GetStatus() {
		case pb.CopyResponse_METADATA:
			if onMetadata != nil {
				onMetadata(copyMetadata{
					Archive:   resp.GetIsArchive(),
					TotalSize: resp.GetTotalSize(),
				})
			}
		case pb.CopyResponse_COMPLETE:
			sawComplete = true
		default:
			return fmt.Errorf("copy: unknown status %v", resp.GetStatus())
		}
	}
}

func acceptCopyConn(ctx context.Context, listener copyListener) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, copyConnectTimeout)
	defer cancel()

	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		conn, err := listener.Accept()
		ch <- result{conn: conn, err: err}
	}()

	select {
	case r := <-ch:
		if r.err != nil {
			return nil, fmt.Errorf("accept copy connection: %w", r.err)
		}
		return r.conn, nil
	case <-ctx.Done():
		listener.Close()
		return nil, fmt.Errorf("accept copy connection: %w", ctx.Err())
	}
}

func copyBuffer(w io.Writer, r io.Reader) error {
	_, err := io.CopyBuffer(w, r, make([]byte, agentCopyChunkSize))
	return err
}

// copyInChunkWriter adapts the CopyIn gRPC stream to io.Writer.
type copyInChunkWriter struct {
	stream pb.SandboxContext_CopyInClient
}

func (w copyInChunkWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	// gRPC retains the message until sent; copy so the caller's buffer is free
	// to be reused by io.CopyBuffer on the next read.
	b := make([]byte, len(p))
	copy(b, p)
	if err := w.stream.Send(&pb.CopyInChunk{
		Content: &pb.CopyInChunk_Data{Data: b},
	}); err != nil {
		return 0, err
	}
	return len(p), nil
}

// CopyOut copies a file from the guest to the provided writer.
func (a *AgentClient) CopyOut(ctx context.Context, path string, w io.Writer) (uint64, error) {
	var total uint64
	err := a.CopyOutTo(ctx, path, func(info CopyOutInfo, r io.Reader) error {
		if info.Archive {
			return fmt.Errorf("copy out %s is an archive", path)
		}
		total = info.TotalSize
		if _, err := io.Copy(w, r); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		return nil
	})
	return total, err
}

// CopyOutTo streams a guest file or directory to fn.
func (a *AgentClient) CopyOutTo(ctx context.Context, path string, fn func(CopyOutInfo, io.Reader) error) error {
	return a.copyOutTo(ctx, path, false, fn)
}

// CopyOutToCompressed is CopyOutTo with gzip compression in transit; the data
// passed to fn is already decompressed.
func (a *AgentClient) CopyOutToCompressed(ctx context.Context, path string, fn func(CopyOutInfo, io.Reader) error) error {
	return a.copyOutTo(ctx, path, true, fn)
}

func (a *AgentClient) copyOutTo(ctx context.Context, path string, compress bool, fn func(CopyOutInfo, io.Reader) error) error {
	if a.canCopyViaVsock() && !compress {
		return a.copyOutViaVsock(ctx, path, fn)
	}
	return a.copyOutToGRPC(ctx, path, compress, fn)
}

func (a *AgentClient) copyOutToGRPC(ctx context.Context, path string, compress bool, fn func(CopyOutInfo, io.Reader) error) error {
	stream, err := a.client.CopyOut(ctx, &pb.CopyOutRequest{Path: path, Compressed: compress})
	if err != nil {
		return fmt.Errorf("open stream: %w", err)
	}

	chunk, err := stream.Recv()
	if err != nil {
		return fmt.Errorf("recv init: %w", err)
	}
	init := chunk.GetInit()
	if init == nil {
		return fmt.Errorf("first chunk must be CopyOutInit")
	}

	info := CopyOutInfo{
		TotalSize: init.GetTotalSize(),
		Archive:   init.GetArchive(),
		Name:      init.GetName(),
	}

	var r io.Reader = &copyOutReader{stream: stream}
	if init.GetCompressed() {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return fmt.Errorf("gzip reader: %w", err)
		}
		defer gz.Close()
		r = gz
	}
	if err := fn(info, r); err != nil {
		return err
	}
	return nil
}

func (a *AgentClient) copyOutViaVsock(ctx context.Context, path string, fn func(CopyOutInfo, io.Reader) error) error {
	port := AllocateVsockPort()
	listener, err := a.newCopyListener(port)
	if err != nil {
		return fmt.Errorf("listen copy port %d: %w", port, err)
	}
	defer listener.Close()

	metac := make(chan copyMetadata, 1)
	errc := make(chan error, 1)
	go func() {
		errc <- a.copyControl(ctx, &pb.CopyRequest{
			Direction: pb.CopyRequest_COPY_OUT,
			Path:      path,
			VsockPort: port,
		}, func(meta copyMetadata) {
			select {
			case metac <- meta:
			default:
			}
		})
	}()

	var meta copyMetadata
	select {
	case meta = <-metac:
	case err := <-errc:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}

	conn, err := acceptCopyConn(ctx, listener)
	if err != nil {
		return err
	}
	defer conn.Close()

	info := CopyOutInfo{
		TotalSize: meta.TotalSize,
		Archive:   meta.Archive,
		Name:      filepath.Base(path),
	}

	var r io.Reader = conn
	if meta.Archive {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return fmt.Errorf("gzip reader: %w", err)
		}
		defer gz.Close()
		r = gz
	}
	if err := fn(info, r); err != nil {
		return err
	}
	return <-errc
}

type copyOutReader struct {
	stream pb.SandboxContext_CopyOutClient
	buf    []byte
}

func (r *copyOutReader) Read(p []byte) (int, error) {
	for len(r.buf) == 0 {
		chunk, err := r.stream.Recv()
		if err == io.EOF {
			return 0, io.EOF
		}
		if err != nil {
			return 0, fmt.Errorf("recv data: %w", err)
		}
		r.buf = chunk.GetData()
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}
