//go:build linux

package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mdlayher/vsock"
	"github.com/tmc/vz-container/internal/cgroup"
	"github.com/tmc/vz-container/internal/tarcopy"
	pb "github.com/tmc/vz-container/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var dialHostVsock = func(port uint32) (net.Conn, error) {
	return vsock.Dial(vsock.Host, port, nil)
}

// SandboxServer implements the SandboxContext GRPC service.
type SandboxServer struct {
	pb.UnimplementedSandboxContextServer
	supervisor   *ProcessSupervisor
	proxyManager *VsockProxyManager
}

// NewSandboxServer creates a new SandboxServer.
func NewSandboxServer(supervisor *ProcessSupervisor) *SandboxServer {
	return &SandboxServer{
		supervisor:   supervisor,
		proxyManager: NewVsockProxyManager(),
	}
}

// ProcessSpec is a minimal OCI process spec for JSON parsing.
type ProcessSpec struct {
	Terminal bool             `json:"terminal"`
	Args     []string         `json:"args"`
	Env      []string         `json:"env"`
	Cwd      string           `json:"cwd"`
	User     *ProcessSpecUser `json:"user,omitempty"`
}

// ProcessSpecUser contains UID/GID for the process.
type ProcessSpecUser struct {
	UID uint32 `json:"uid"`
	GID uint32 `json:"gid"`
}

// CreateProcess creates a new process but does not start it.
func (s *SandboxServer) CreateProcess(ctx context.Context, req *pb.CreateProcessRequest) (*pb.CreateProcessResponse, error) {
	containerID := req.GetContainerID()
	log.Printf("CreateProcess: id=%s container=%s", req.Id, containerID)

	var spec ProcessSpec
	if len(req.Configuration) > 0 {
		if err := json.Unmarshal(req.Configuration, &spec); err != nil {
			return nil, fmt.Errorf("parse process spec: %w", err)
		}
	}

	proc := &ManagedProcess{
		ID:             req.Id,
		ContainerID:    containerID,
		Spec:           &spec,
		Terminal:       spec.Terminal,
		StdinPort:      req.GetStdin(),
		StdoutPort:     req.GetStdout(),
		StderrPort:     req.GetStderr(),
		OCIRuntimePath: req.GetOciRuntimePath(),
		Configuration:  req.Configuration,
	}

	if err := s.supervisor.AddProcess(proc); err != nil {
		return nil, fmt.Errorf("add process: %w", err)
	}
	return &pb.CreateProcessResponse{}, nil
}

// StartProcess starts a previously created process.
func (s *SandboxServer) StartProcess(ctx context.Context, req *pb.StartProcessRequest) (*pb.StartProcessResponse, error) {
	containerID := req.GetContainerID()
	log.Printf("StartProcess: id=%s container=%s", req.Id, containerID)

	pid, err := s.supervisor.StartProcess(containerID, req.Id)
	if err != nil {
		return nil, err
	}

	return &pb.StartProcessResponse{Pid: int32(pid)}, nil
}

// WaitProcess waits for a process to exit.
func (s *SandboxServer) WaitProcess(ctx context.Context, req *pb.WaitProcessRequest) (*pb.WaitProcessResponse, error) {
	containerID := req.GetContainerID()
	log.Printf("WaitProcess: id=%s container=%s", req.Id, containerID)

	exitCode, err := s.supervisor.WaitProcess(containerID, req.Id, 0)
	if err != nil {
		return nil, err
	}

	return &pb.WaitProcessResponse{ExitCode: int32(exitCode)}, nil
}

// KillProcess sends a signal to a process.
func (s *SandboxServer) KillProcess(ctx context.Context, req *pb.KillProcessRequest) (*pb.KillProcessResponse, error) {
	containerID := req.GetContainerID()
	log.Printf("KillProcess: id=%s container=%s signal=%d", req.Id, containerID, req.Signal)

	result, err := s.supervisor.KillProcess(containerID, req.Id, syscall.Signal(req.Signal))
	if err != nil {
		return nil, err
	}

	return &pb.KillProcessResponse{Result: int32(result)}, nil
}

// DeleteProcess removes a process from tracking.
func (s *SandboxServer) DeleteProcess(ctx context.Context, req *pb.DeleteProcessRequest) (*pb.DeleteProcessResponse, error) {
	containerID := req.GetContainerID()
	log.Printf("DeleteProcess: id=%s container=%s", req.Id, containerID)

	s.supervisor.DeleteProcess(containerID, req.Id)
	return &pb.DeleteProcessResponse{}, nil
}

// ResizeProcess resizes the PTY of a terminal process.
func (s *SandboxServer) ResizeProcess(ctx context.Context, req *pb.ResizeProcessRequest) (*pb.ResizeProcessResponse, error) {
	containerID := req.GetContainerID()
	log.Printf("ResizeProcess: id=%s rows=%d cols=%d", req.Id, req.Rows, req.Columns)

	if err := s.supervisor.ResizeProcess(containerID, req.Id, int(req.Rows), int(req.Columns)); err != nil {
		return nil, err
	}

	return &pb.ResizeProcessResponse{}, nil
}

// CloseProcessStdin closes the stdin of a process.
func (s *SandboxServer) CloseProcessStdin(ctx context.Context, req *pb.CloseProcessStdinRequest) (*pb.CloseProcessStdinResponse, error) {
	containerID := req.GetContainerID()
	log.Printf("CloseProcessStdin: id=%s", req.Id)

	if err := s.supervisor.CloseProcessStdin(containerID, req.Id); err != nil {
		return nil, err
	}

	return &pb.CloseProcessStdinResponse{}, nil
}

// Mount mounts a filesystem.
func (s *SandboxServer) Mount(ctx context.Context, req *pb.MountRequest) (*pb.MountResponse, error) {
	log.Printf("Mount: %s -> %s (type=%s)", req.Source, req.Destination, req.Type)

	// Create target directory if needed
	if err := os.MkdirAll(req.Destination, 0755); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", req.Destination, err)
	}

	// Parse mount options
	var flags uintptr
	var data string
	for _, opt := range req.Options {
		switch opt {
		case "ro":
			flags |= syscall.MS_RDONLY
		case "noexec":
			flags |= syscall.MS_NOEXEC
		case "nosuid":
			flags |= syscall.MS_NOSUID
		case "nodev":
			flags |= syscall.MS_NODEV
		case "bind":
			flags |= syscall.MS_BIND
		default:
			if data != "" {
				data += ","
			}
			data += opt
		}
	}

	if err := syscall.Mount(req.Source, req.Destination, req.Type, flags, data); err != nil {
		return nil, fmt.Errorf("mount: %w", err)
	}

	return &pb.MountResponse{}, nil
}

// Umount unmounts a filesystem.
func (s *SandboxServer) Umount(ctx context.Context, req *pb.UmountRequest) (*pb.UmountResponse, error) {
	log.Printf("Umount: %s", req.Path)

	if err := unmountGuestPath(req.Path, int(req.Flags)); err != nil {
		return nil, fmt.Errorf("umount: %w", err)
	}

	return &pb.UmountResponse{}, nil
}

// Mkdir creates a directory.
func (s *SandboxServer) Mkdir(ctx context.Context, req *pb.MkdirRequest) (*pb.MkdirResponse, error) {
	log.Printf("Mkdir: %s (mode=%o all=%v)", req.Path, req.Perms, req.All)

	mode := os.FileMode(req.Perms)
	if mode == 0 {
		mode = 0755
	}

	var err error
	if req.All {
		err = os.MkdirAll(req.Path, mode)
	} else {
		err = os.Mkdir(req.Path, mode)
	}
	if err != nil {
		return nil, fmt.Errorf("mkdir: %w", err)
	}

	return &pb.MkdirResponse{}, nil
}

// WriteFile writes data to a file.
func (s *SandboxServer) WriteFile(ctx context.Context, req *pb.WriteFileRequest) (*pb.WriteFileResponse, error) {
	log.Printf("WriteFile: %s (mode=%o)", req.Path, req.Mode)

	if req.Flags != nil && req.Flags.CreateParentDirs {
		if err := os.MkdirAll(filepath.Dir(req.Path), 0755); err != nil {
			return nil, fmt.Errorf("mkdir parent: %w", err)
		}
	}

	flag := os.O_WRONLY
	if req.Flags != nil && req.Flags.CreateIfMissing {
		flag |= os.O_CREATE
	}
	if req.Flags != nil && req.Flags.Append {
		flag |= os.O_APPEND
	} else {
		flag |= os.O_TRUNC
	}

	mode := os.FileMode(req.Mode)
	if mode == 0 {
		mode = 0644
	}

	f, err := os.OpenFile(req.Path, flag, mode)
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	defer f.Close()

	if _, err := f.Write(req.Data); err != nil {
		return nil, fmt.Errorf("write: %w", err)
	}

	return &pb.WriteFileResponse{}, nil
}

// Setenv sets an environment variable.
func (s *SandboxServer) Setenv(ctx context.Context, req *pb.SetenvRequest) (*pb.SetenvResponse, error) {
	value := req.GetValue()
	log.Printf("Setenv: %s=%s", req.Key, value)

	if err := os.Setenv(req.Key, value); err != nil {
		return nil, err
	}

	return &pb.SetenvResponse{}, nil
}

// Getenv gets an environment variable.
func (s *SandboxServer) Getenv(ctx context.Context, req *pb.GetenvRequest) (*pb.GetenvResponse, error) {
	val := os.Getenv(req.Key)
	return &pb.GetenvResponse{Value: &val}, nil
}

// Sysctl sets kernel parameters via /proc/sys.
func (s *SandboxServer) Sysctl(ctx context.Context, req *pb.SysctlRequest) (*pb.SysctlResponse, error) {
	log.Printf("Sysctl: %d settings", len(req.Settings))

	for key, value := range req.Settings {
		// Convert sysctl key to /proc/sys path
		// e.g., "net.ipv4.ip_forward" -> "/proc/sys/net/ipv4/ip_forward"
		path := "/proc/sys/" + key
		for i := 0; i < len(path); i++ {
			if path[i] == '.' {
				path = path[:i] + "/" + path[i+1:]
			}
		}

		if err := os.WriteFile(path, []byte(value), 0644); err != nil {
			return nil, fmt.Errorf("sysctl %s: %w", key, err)
		}
	}

	return &pb.SysctlResponse{}, nil
}

// SetTime sets the system time.
func (s *SandboxServer) SetTime(ctx context.Context, req *pb.SetTimeRequest) (*pb.SetTimeResponse, error) {
	log.Printf("SetTime: sec=%d usec=%d", req.Sec, req.Usec)

	tv := syscall.Timeval{
		Sec:  req.Sec,
		Usec: int64(req.Usec),
	}

	if err := syscall.Settimeofday(&tv); err != nil {
		return nil, fmt.Errorf("settimeofday: %w", err)
	}

	return &pb.SetTimeResponse{}, nil
}

// IpLinkSet configures a network interface.
func (s *SandboxServer) IpLinkSet(ctx context.Context, req *pb.IpLinkSetRequest) (*pb.IpLinkSetResponse, error) {
	mtu := req.GetMtu()
	iface := req.GetInterface()
	log.Printf("IpLinkSet: %s up=%v mtu=%d", iface, req.Up, mtu)

	if req.Up {
		if err := LinkSetUp(iface); err != nil {
			return nil, fmt.Errorf("link set up: %w", err)
		}
	}

	if mtu > 0 {
		if err := LinkSetMTU(iface, int(mtu)); err != nil {
			return nil, fmt.Errorf("link set mtu: %w", err)
		}
	}

	return &pb.IpLinkSetResponse{}, nil
}

// IpAddrAdd adds an IP address to an interface.
func (s *SandboxServer) IpAddrAdd(ctx context.Context, req *pb.IpAddrAddRequest) (*pb.IpAddrAddResponse, error) {
	iface := req.GetInterface()
	log.Printf("IpAddrAdd: %s %s", iface, req.Ipv4Address)

	if err := AddrAdd(iface, req.Ipv4Address); err != nil {
		return nil, fmt.Errorf("addr add: %w", err)
	}

	return &pb.IpAddrAddResponse{}, nil
}

// IpRouteAddDefault adds a default route.
func (s *SandboxServer) IpRouteAddDefault(ctx context.Context, req *pb.IpRouteAddDefaultRequest) (*pb.IpRouteAddDefaultResponse, error) {
	log.Printf("IpRouteAddDefault: interface=%s gateway=%s", req.GetInterface(), req.Ipv4Gateway)

	if err := RouteAddDefault(req.Ipv4Gateway); err != nil {
		return nil, fmt.Errorf("route add default: %w", err)
	}

	return &pb.IpRouteAddDefaultResponse{}, nil
}

// IpRouteAddLink adds a link-scoped route.
func (s *SandboxServer) IpRouteAddLink(ctx context.Context, req *pb.IpRouteAddLinkRequest) (*pb.IpRouteAddLinkResponse, error) {
	iface := req.GetInterface()
	log.Printf("IpRouteAddLink: interface=%s dst=%s src=%s", iface, req.DstIpv4Addr, req.SrcIpv4Addr)

	if err := RouteAddLink(iface, req.DstIpv4Addr, req.SrcIpv4Addr); err != nil {
		return nil, fmt.Errorf("route add link: %w", err)
	}
	return &pb.IpRouteAddLinkResponse{}, nil
}

// ConfigureDns configures /etc/resolv.conf.
func (s *SandboxServer) ConfigureDns(ctx context.Context, req *pb.ConfigureDnsRequest) (*pb.ConfigureDnsResponse, error) {
	log.Printf("ConfigureDns: nameservers=%v search=%v", req.Nameservers, req.SearchDomains)

	var content string
	if req.Domain != nil {
		content += fmt.Sprintf("domain %s\n", *req.Domain)
	}
	for _, ns := range req.Nameservers {
		content += fmt.Sprintf("nameserver %s\n", ns)
	}
	if len(req.SearchDomains) > 0 {
		content += "search"
		for _, s := range req.SearchDomains {
			content += " " + s
		}
		content += "\n"
	}
	if len(req.Options) > 0 {
		content += "options"
		for _, o := range req.Options {
			content += " " + o
		}
		content += "\n"
	}

	location := req.Location
	if location == "" {
		location = "/"
	}
	etcDir := filepath.Join(location, "etc")
	if err := os.MkdirAll(etcDir, 0755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(etcDir, "resolv.conf"), []byte(content), 0644); err != nil {
		return nil, fmt.Errorf("write resolv.conf: %w", err)
	}

	return &pb.ConfigureDnsResponse{}, nil
}

// ConfigureHosts configures /etc/hosts.
func (s *SandboxServer) ConfigureHosts(ctx context.Context, req *pb.ConfigureHostsRequest) (*pb.ConfigureHostsResponse, error) {
	log.Printf("ConfigureHosts: %d entries", len(req.Entries))

	var content string
	if req.Comment != nil {
		content += fmt.Sprintf("# %s\n", *req.Comment)
	}
	for _, entry := range req.Entries {
		line := entry.IpAddress
		for _, h := range entry.Hostnames {
			line += " " + h
		}
		if entry.Comment != nil {
			line += " # " + *entry.Comment
		}
		content += line + "\n"
	}

	location := req.Location
	if location == "" {
		location = "/"
	}
	etcDir := filepath.Join(location, "etc")
	if err := os.MkdirAll(etcDir, 0755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(etcDir, "hosts"), []byte(content), 0644); err != nil {
		return nil, fmt.Errorf("write hosts: %w", err)
	}

	return &pb.ConfigureHostsResponse{}, nil
}

// Kill sends a signal to a process by PID.
func (s *SandboxServer) Kill(ctx context.Context, req *pb.KillRequest) (*pb.KillResponse, error) {
	log.Printf("Kill: pid=%d signal=%d", req.Pid, req.Signal)

	if err := syscall.Kill(int(req.Pid), syscall.Signal(req.Signal)); err != nil {
		return nil, fmt.Errorf("kill: %w", err)
	}

	return &pb.KillResponse{}, nil
}

// Sync flushes filesystem buffers.
func (s *SandboxServer) Sync(ctx context.Context, req *pb.SyncRequest) (*pb.SyncResponse, error) {
	log.Println("Sync")
	syscall.Sync()
	return &pb.SyncResponse{}, nil
}

// GetNetworkInterfaces returns the list of network interfaces.
func (s *SandboxServer) GetNetworkInterfaces(ctx context.Context, req *pb.GetNetworkInterfacesRequest) (*pb.GetNetworkInterfacesResponse, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("net.Interfaces: %w", err)
	}

	var result []*pb.NetworkInterface
	for _, iface := range ifaces {
		addrs, _ := iface.Addrs()
		var addrStrings []string
		for _, addr := range addrs {
			addrStrings = append(addrStrings, addr.String())
		}

		result = append(result, &pb.NetworkInterface{
			Name:      iface.Name,
			Index:     int32(iface.Index),
			Addresses: addrStrings,
		})
	}
	return &pb.GetNetworkInterfacesResponse{Interfaces: result}, nil
}

// Copy transfers a file or directory over a host vsock port.
func (s *SandboxServer) Copy(req *pb.CopyRequest, stream pb.SandboxContext_CopyServer) error {
	log.Printf("Copy: direction=%v path=%s port=%d archive=%v", req.Direction, req.Path, req.VsockPort, req.IsArchive)
	if req.VsockPort == 0 {
		return sendCopyError(stream, errors.New("missing vsock port"))
	}

	switch req.Direction {
	case pb.CopyRequest_COPY_IN:
		if err := s.copyInVsock(req); err != nil {
			return sendCopyError(stream, err)
		}
		return sendCopyComplete(stream)
	case pb.CopyRequest_COPY_OUT:
		if err := s.copyOutVsock(req, stream); err != nil {
			return sendCopyError(stream, err)
		}
		return sendCopyComplete(stream)
	default:
		return sendCopyError(stream, fmt.Errorf("unsupported copy direction %v", req.Direction))
	}
}

func (s *SandboxServer) copyInVsock(req *pb.CopyRequest) error {
	target := copyContainerPath(req.Path)
	conn, err := dialHostVsock(req.VsockPort)
	if err != nil {
		return fmt.Errorf("dial host copy port %d: %w", req.VsockPort, err)
	}
	defer conn.Close()

	var src io.Reader = conn
	if req.IsArchive {
		gz, err := gzip.NewReader(src)
		if err != nil {
			return fmt.Errorf("gzip reader: %w", err)
		}
		defer gz.Close()
		src = gz
	}
	return copyInToPath(target, req.Mode, req.CreateParents, req.IsArchive, src)
}

func (s *SandboxServer) copyOutVsock(req *pb.CopyRequest, stream pb.SandboxContext_CopyServer) error {
	source := copyContainerPath(req.Path)
	fi, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("stat %s: %w", source, err)
	}

	if fi.IsDir() {
		if err := stream.Send(&pb.CopyResponse{Status: pb.CopyResponse_METADATA, IsArchive: true}); err != nil {
			return fmt.Errorf("send metadata: %w", err)
		}
		conn, err := dialHostVsock(req.VsockPort)
		if err != nil {
			return fmt.Errorf("dial host copy port %d: %w", req.VsockPort, err)
		}
		gz := gzip.NewWriter(conn)
		copyErr := tarcopy.WriteDir(gz, source)
		closeGzipErr := gz.Close()
		closeConnErr := conn.Close()
		if copyErr != nil {
			return fmt.Errorf("write archive: %w", copyErr)
		}
		if closeGzipErr != nil {
			return fmt.Errorf("flush gzip: %w", closeGzipErr)
		}
		if closeConnErr != nil {
			return fmt.Errorf("close copy connection: %w", closeConnErr)
		}
		return nil
	}

	if err := stream.Send(&pb.CopyResponse{
		Status:    pb.CopyResponse_METADATA,
		TotalSize: uint64(fi.Size()),
	}); err != nil {
		return fmt.Errorf("send metadata: %w", err)
	}

	conn, err := dialHostVsock(req.VsockPort)
	if err != nil {
		return fmt.Errorf("dial host copy port %d: %w", req.VsockPort, err)
	}

	f, err := os.Open(source)
	if err != nil {
		conn.Close()
		return fmt.Errorf("open %s: %w", source, err)
	}
	_, copyErr := io.Copy(conn, f)
	closeFileErr := f.Close()
	closeConnErr := conn.Close()
	if copyErr != nil {
		return fmt.Errorf("send data: %w", copyErr)
	}
	if closeFileErr != nil {
		return fmt.Errorf("close %s: %w", source, closeFileErr)
	}
	if closeConnErr != nil {
		return fmt.Errorf("close copy connection: %w", closeConnErr)
	}
	return nil
}

func sendCopyComplete(stream pb.SandboxContext_CopyServer) error {
	return stream.Send(&pb.CopyResponse{Status: pb.CopyResponse_COMPLETE})
}

func sendCopyError(stream pb.SandboxContext_CopyServer, err error) error {
	if err == nil {
		return nil
	}
	if sendErr := stream.Send(&pb.CopyResponse{Error: err.Error()}); sendErr != nil {
		return fmt.Errorf("send copy error: %w", sendErr)
	}
	return nil
}

// CopyIn receives a file from the host via client streaming.
func (s *SandboxServer) CopyIn(stream pb.SandboxContext_CopyInServer) error {
	// First message must be init.
	chunk, err := stream.Recv()
	if err != nil {
		return fmt.Errorf("recv init: %w", err)
	}
	init := chunk.GetInit()
	if init == nil {
		return fmt.Errorf("first chunk must be CopyInInit")
	}

	target := copyContainerPath(init.Path)
	log.Printf("CopyIn: path=%s target=%s mode=%o create_parents=%v archive=%v compressed=%v", init.Path, target, init.Mode, init.CreateParents, init.Archive, init.Compressed)

	// Source of the (decompressed) payload bytes. gzip wraps the stream
	// transparently around either the tar archive or the raw file data.
	var src io.Reader = &copyInReader{stream: stream}
	if init.Compressed {
		gz, err := gzip.NewReader(src)
		if err != nil {
			return fmt.Errorf("gzip reader: %w", err)
		}
		defer gz.Close()
		src = gz
	}

	if err := copyInToPath(target, init.Mode, init.CreateParents, init.Archive, src); err != nil {
		return err
	}
	return stream.SendAndClose(&pb.CopyInResponse{})
}

func copyInToPath(target string, modeBits uint32, createParents, archive bool, src io.Reader) error {
	if archive {
		if err := tarcopy.ExtractDir(target, src); err != nil {
			return fmt.Errorf("extract archive: %w", err)
		}
		return nil
	}

	if createParents {
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return fmt.Errorf("mkdir parent: %w", err)
		}
	}

	mode := os.FileMode(modeBits)
	if mode == 0 {
		mode = 0644
	}

	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("create %s: %w", target, err)
	}
	_, copyErr := io.Copy(f, src)
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("write: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close %s: %w", target, closeErr)
	}
	return nil
}

// CopyOut streams a file from the guest to the host.
func (s *SandboxServer) CopyOut(req *pb.CopyOutRequest, stream pb.SandboxContext_CopyOutServer) error {
	source := copyContainerPath(req.Path)
	log.Printf("CopyOut: path=%s source=%s compressed=%v", req.Path, source, req.Compressed)

	fi, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("stat %s: %w", source, err)
	}

	// dst is the (uncompressed) sink the payload is written to; gzip wraps the
	// stream transparently around either the tar archive or the raw file data.
	// The gzip writer must be closed to flush before the RPC returns.
	var dst io.Writer = &copyOutWriter{stream: stream}
	var gz *gzip.Writer
	if req.Compressed {
		gz = gzip.NewWriter(dst)
		dst = gz
	}

	if fi.IsDir() {
		if err := stream.Send(&pb.CopyOutChunk{
			Content: &pb.CopyOutChunk_Init{
				Init: &pb.CopyOutInit{
					Archive:    true,
					Name:       filepath.Base(req.Path),
					Compressed: req.Compressed,
				},
			},
		}); err != nil {
			return fmt.Errorf("send init: %w", err)
		}
		if err := tarcopy.WriteDir(dst, source); err != nil {
			return fmt.Errorf("write archive: %w", err)
		}
		if gz != nil {
			if err := gz.Close(); err != nil {
				return fmt.Errorf("flush gzip: %w", err)
			}
		}
		return nil
	}

	if err := stream.Send(&pb.CopyOutChunk{
		Content: &pb.CopyOutChunk_Init{
			Init: &pb.CopyOutInit{
				TotalSize:  uint64(fi.Size()),
				Name:       filepath.Base(req.Path),
				Compressed: req.Compressed,
			},
		},
	}); err != nil {
		return fmt.Errorf("send init: %w", err)
	}

	f, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("open %s: %w", source, err)
	}
	defer f.Close()

	if _, err := io.Copy(dst, f); err != nil {
		return fmt.Errorf("send data: %w", err)
	}
	if gz != nil {
		if err := gz.Close(); err != nil {
			return fmt.Errorf("flush gzip: %w", err)
		}
	}

	return nil
}

// Stat returns metadata for a path in the guest filesystem.
func (s *SandboxServer) Stat(ctx context.Context, req *pb.StatRequest) (*pb.StatResponse, error) {
	path := copyContainerPath(req.Path)
	log.Printf("Stat: path=%s target=%s", req.Path, path)

	fi, err := os.Stat(path)
	if err != nil {
		return &pb.StatResponse{Error: err.Error()}, nil
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return &pb.StatResponse{Error: fmt.Sprintf("stat %s: unsupported stat type %T", path, fi.Sys())}, nil
	}
	return &pb.StatResponse{Stat: statFromSys(st)}, nil
}

func statFromSys(st *syscall.Stat_t) *pb.Stat {
	return &pb.Stat{
		Dev:     uint64(st.Dev),
		Ino:     st.Ino,
		Mode:    st.Mode,
		Nlink:   uint64(st.Nlink),
		Uid:     st.Uid,
		Gid:     st.Gid,
		Rdev:    uint64(st.Rdev),
		Size:    st.Size,
		Blksize: int64(st.Blksize),
		Blocks:  st.Blocks,
		Atime:   timestampFromTimespec(st.Atim),
		Mtime:   timestampFromTimespec(st.Mtim),
		Ctime:   timestampFromTimespec(st.Ctim),
	}
}

func timestampFromTimespec(ts syscall.Timespec) *timestamppb.Timestamp {
	return timestamppb.New(time.Unix(ts.Sec, ts.Nsec))
}

func copyContainerPath(name string) string {
	return copyPathInRoot(name, rootfsMounted())
}

func copyPathInRoot(name string, mounted bool) string {
	if !mounted || !filepath.IsAbs(name) {
		return name
	}
	clean := filepath.Clean(name)
	if clean == string(filepath.Separator) {
		return "/rootfs"
	}
	return filepath.Join("/rootfs", strings.TrimPrefix(clean, string(filepath.Separator)))
}

func rootfsMounted() bool {
	if _, err := os.Stat("/rootfs/bin"); err != nil {
		return false
	}
	return true
}

type copyInReader struct {
	stream pb.SandboxContext_CopyInServer
	buf    []byte
}

func (r *copyInReader) Read(p []byte) (int, error) {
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

type copyOutWriter struct {
	stream pb.SandboxContext_CopyOutServer
}

func (w *copyOutWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := w.stream.Send(&pb.CopyOutChunk{
		Content: &pb.CopyOutChunk_Data{Data: p},
	}); err != nil {
		return 0, fmt.Errorf("send data: %w", err)
	}
	return len(p), nil
}

// ContainerStatistics returns resource usage statistics for containers.
func (s *SandboxServer) ContainerStatistics(ctx context.Context, req *pb.ContainerStatisticsRequest) (*pb.ContainerStatisticsResponse, error) {
	log.Printf("ContainerStatistics: containers=%v categories=%v", req.ContainerIds, req.Categories)

	// Build category set for filtering.
	wantAll := len(req.Categories) == 0
	cats := make(map[pb.StatCategory]bool, len(req.Categories))
	for _, c := range req.Categories {
		cats[c] = true
	}
	want := func(c pb.StatCategory) bool {
		return wantAll || cats[c]
	}

	// Pre-read network stats once (shared across all containers).
	var netStats []NetDevStats
	if want(pb.StatCategory_STAT_CATEGORY_NETWORK) {
		netStats, _ = ReadNetworkStats()
	}

	var results []*pb.ContainerStats
	for _, id := range req.ContainerIds {
		cs := &pb.ContainerStats{ContainerId: id}
		if want(pb.StatCategory_STAT_CATEGORY_PROCESS) {
			cs.Process = &pb.ProcessStats{
				Current: s.supervisor.CountProcesses(id),
			}
		}

		cgPath := "container/" + id
		mgr, err := cgroup.Open(cgPath)
		if err != nil {
			log.Printf("ContainerStatistics: cgroup unavailable for %s: %v", id, err)
			results = append(results, cs)
			continue
		}

		if want(pb.StatCategory_STAT_CATEGORY_PROCESS) {
			ps, _ := mgr.ReadProcessStats()
			if ps.Current != 0 || ps.Limit != 0 {
				cs.Process = &pb.ProcessStats{
					Current: ps.Current,
					Limit:   ps.Limit,
				}
			}
		}

		if want(pb.StatCategory_STAT_CATEGORY_MEMORY) {
			ms, _ := mgr.ReadMemoryStats()
			cs.Memory = &pb.MemoryStats{
				UsageBytes:       ms.UsageBytes,
				LimitBytes:       ms.LimitBytes,
				SwapUsageBytes:   ms.SwapUsageBytes,
				SwapLimitBytes:   ms.SwapLimitBytes,
				CacheBytes:       ms.CacheBytes,
				KernelStackBytes: ms.KernelStackBytes,
				SlabBytes:        ms.SlabBytes,
				PageFaults:       ms.PageFaults,
				MajorPageFaults:  ms.MajorPageFaults,
				InactiveFile:     ms.InactiveFile,
				Anon:             ms.Anon,
			}
		}

		if want(pb.StatCategory_STAT_CATEGORY_CPU) {
			cpuS, _ := mgr.ReadCPUStats()
			cs.Cpu = &pb.CPUStats{
				UsageUsec:         cpuS.UsageUsec,
				UserUsec:          cpuS.UserUsec,
				SystemUsec:        cpuS.SystemUsec,
				ThrottlingPeriods: cpuS.ThrottlingPeriods,
				ThrottledPeriods:  cpuS.ThrottledPeriods,
				ThrottledTimeUsec: cpuS.ThrottledTimeUsec,
			}
		}

		if want(pb.StatCategory_STAT_CATEGORY_BLOCK_IO) {
			bio, _ := mgr.ReadBlockIOStats()
			var entries []*pb.BlockIOEntry
			for _, d := range bio.Devices {
				entries = append(entries, &pb.BlockIOEntry{
					Major:           d.Major,
					Minor:           d.Minor,
					ReadBytes:       d.ReadBytes,
					WriteBytes:      d.WriteBytes,
					ReadOperations:  d.ReadOperations,
					WriteOperations: d.WriteOperations,
				})
			}
			cs.BlockIo = &pb.BlockIOStats{Devices: entries}
		}

		if want(pb.StatCategory_STAT_CATEGORY_NETWORK) {
			for _, ns := range netStats {
				cs.Networks = append(cs.Networks, &pb.NetworkStats{
					Interface:          ns.Name,
					ReceivedPackets:    ns.ReceivedPackets,
					TransmittedPackets: ns.TransmittedPackets,
					ReceivedBytes:      ns.ReceivedBytes,
					TransmittedBytes:   ns.TransmittedBytes,
					ReceivedErrors:     ns.ReceivedErrors,
					TransmittedErrors:  ns.TransmittedErrors,
				})
			}
		}

		if want(pb.StatCategory_STAT_CATEGORY_MEMORY_EVENTS) {
			me, _ := mgr.ReadMemoryEvents()
			cs.MemoryEvents = &pb.MemoryEventStats{
				Low:          me.Low,
				High:         me.High,
				Max:          me.Max,
				Oom:          me.OOM,
				OomKill:      me.OOMKill,
				OomGroupKill: me.OOMGroupKill,
			}
		}

		results = append(results, cs)
	}

	return &pb.ContainerStatisticsResponse{Containers: results}, nil
}

// ProxyVsock starts a vsock proxy between a unix socket and a vsock port.
func (s *SandboxServer) ProxyVsock(ctx context.Context, req *pb.ProxyVsockRequest) (*pb.ProxyVsockResponse, error) {
	log.Printf("ProxyVsock: id=%s action=%v port=%d path=%s", req.Id, req.Action, req.VsockPort, req.GuestPath)

	var err error
	switch req.Action {
	case pb.ProxyVsockRequest_INTO:
		perms := req.GetGuestSocketPermissions()
		err = s.proxyManager.StartInto(req.Id, req.GuestPath, req.VsockPort, perms)
	case pb.ProxyVsockRequest_OUT_OF:
		err = s.proxyManager.StartOutOf(req.Id, req.GuestPath, req.VsockPort)
	default:
		return nil, fmt.Errorf("unknown proxy action: %v", req.Action)
	}
	if err != nil {
		return nil, fmt.Errorf("proxy vsock: %w", err)
	}
	return &pb.ProxyVsockResponse{}, nil
}

// StopVsockProxy stops a running vsock proxy.
func (s *SandboxServer) StopVsockProxy(ctx context.Context, req *pb.StopVsockProxyRequest) (*pb.StopVsockProxyResponse, error) {
	log.Printf("StopVsockProxy: id=%s", req.Id)

	if err := s.proxyManager.Stop(req.Id); err != nil {
		return nil, fmt.Errorf("stop proxy: %w", err)
	}
	return &pb.StopVsockProxyResponse{}, nil
}

// SetupEmulator registers a binary format emulator (e.g. Rosetta) via
// /proc/sys/fs/binfmt_misc. This enables transparent execution of
// foreign-architecture binaries inside the container.
func (s *SandboxServer) SetupEmulator(ctx context.Context, req *pb.SetupEmulatorRequest) (*pb.SetupEmulatorResponse, error) {
	log.Printf("SetupEmulator: name=%s type=%s binary=%s", req.Name, req.Type, req.BinaryPath)

	// Register via binfmt_misc
	// Format: :name:type:offset:magic:mask:interpreter:flags
	entry := fmt.Sprintf(":%s:%s:%s:%s:%s:%s:%s",
		req.Name,
		req.Type,
		req.Offset,
		req.Magic,
		req.Mask,
		req.BinaryPath,
		req.Flags,
	)

	registerPath := "/proc/sys/fs/binfmt_misc/register"
	if err := os.WriteFile(registerPath, []byte(entry), 0644); err != nil {
		return nil, fmt.Errorf("register binfmt_misc: %w", err)
	}

	return &pb.SetupEmulatorResponse{}, nil
}
