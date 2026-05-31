//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/mdlayher/vsock"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"

	"github.com/tmc/vz-container/internal/cgroup"
)

const (
	// HostCID is the vsock CID for the host
	HostCID = 2 // VMADDR_CID_HOST

	ociRuntimeRoot = "/run/runc"
	vmexecAckPID   = "AckPid"
	vmexecAckTTY   = "AckConsole"
)

// ManagedProcess represents a process managed by the supervisor.
type ManagedProcess struct {
	ID          string
	ContainerID string
	Spec        *ProcessSpec
	Terminal    bool
	StdinPort   uint32
	StdoutPort  uint32
	StderrPort  uint32

	// OCIRuntimePath is the path to an external OCI runtime such as runc. It is
	// used only for the init process of a new OCI container.
	OCIRuntimePath string

	// VMExecPath is the path to the guest vmexec helper. It is used for the
	// default OCI init path and for exec processes in existing containers.
	VMExecPath string

	// Configuration is the raw OCI process spec JSON bytes.
	Configuration []byte
	FullOCI       bool
	RootPath      string
	Resources     *ResourceSpec
	CgroupsPath   string

	cmd      *exec.Cmd
	pty      *os.File
	stdin    io.WriteCloser
	pid      int
	exitCh   chan processExitStatus
	exitCode int
	exitedAt time.Time
	exited   bool
	mu       sync.Mutex

	// Stdio connections (established during StartProcess by dialing host)
	stdinConn  net.Conn
	stdoutConn net.Conn
	stderrConn net.Conn
}

// ProcessSupervisor manages container processes and reaps zombies.
type ProcessSupervisor struct {
	processes   map[string]*ManagedProcess // key: containerID/processID
	cgroups     map[string]*cgroup.Manager // key: containerID
	cgroupPaths map[string]string          // key: containerID
	ownedPIDs   map[int]struct{}           // pids reaped by their own exec.Cmd
	mu          sync.Mutex
}

// NewProcessSupervisor creates a new process supervisor.
func NewProcessSupervisor() *ProcessSupervisor {
	return &ProcessSupervisor{
		processes:   make(map[string]*ManagedProcess),
		cgroups:     make(map[string]*cgroup.Manager),
		cgroupPaths: make(map[string]string),
		ownedPIDs:   make(map[int]struct{}),
	}
}

// cgroupPath returns the cgroup path for a container, relative to the cgroup2
// mount root. It matches the path ContainerStatistics reads from.
func cgroupPath(containerID string) string {
	return "container/" + containerID
}

func processCgroupPath(containerID, configured string) string {
	if configured == "" {
		return cgroupPath(containerID)
	}
	clean := filepath.Clean("/" + configured)
	relative := strings.TrimPrefix(clean, string(filepath.Separator))
	if relative == "" || relative == "." {
		return cgroupPath(containerID)
	}
	return relative
}

func (p *ManagedProcess) cgroupPath() string {
	return processCgroupPath(p.ContainerID, p.CgroupsPath)
}

func (s *ProcessSupervisor) cgroupPath(containerID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if path := s.cgroupPaths[containerID]; path != "" {
		return path
	}
	return cgroupPath(containerID)
}

// ensureCgroup returns the per-container cgroup, creating it on first use. The
// cgroup is created lazily when a container's first process starts so that
// resource statistics (cpu, memory, io, pids) are reported by the kernel.
// A failure to set up the cgroup is not fatal: the process still runs, stats
// simply fall back to the supervisor's process count.
func (s *ProcessSupervisor) ensureCgroup(proc *ManagedProcess) *cgroup.Manager {
	s.mu.Lock()
	defer s.mu.Unlock()

	if mgr, ok := s.cgroups[proc.ContainerID]; ok {
		return mgr
	}
	path := proc.cgroupPath()
	mgr, err := cgroup.New(path)
	if err != nil {
		log.Printf("cgroup: create %s at %s: %v (stats will fall back)", proc.ContainerID, path, err)
		return nil
	}
	// Enable controllers on the parent hierarchy so the leaf can account them.
	if err := mgr.EnableControllers("cpu", "memory", "pids", "io"); err != nil {
		log.Printf("cgroup: enable controllers for %s: %v", proc.ContainerID, err)
	}
	s.cgroups[proc.ContainerID] = mgr
	s.cgroupPaths[proc.ContainerID] = path
	return mgr
}

// placeInCgroup adds a started process to its container cgroup. Errors are
// logged but not returned: cgroup placement is best-effort accounting, not a
// gate on running the process.
func (s *ProcessSupervisor) placeInCgroup(proc *ManagedProcess, pid int) {
	mgr := s.ensureCgroup(proc)
	if mgr == nil {
		return
	}
	if err := mgr.AddProcess(pid); err != nil {
		log.Printf("cgroup: add pid %d to %s: %v", pid, proc.ContainerID, err)
	}
}

func (s *ProcessSupervisor) applyResourceLimits(proc *ManagedProcess) {
	if proc.Resources == nil {
		return
	}
	mgr := s.ensureCgroup(proc)
	if mgr == nil {
		return
	}
	if proc.Resources.Memory != nil {
		if proc.Resources.Memory.Limit != nil {
			if err := mgr.SetMemoryMax(*proc.Resources.Memory.Limit); err != nil {
				log.Printf("cgroup: set memory max for %s: %v", proc.ContainerID, err)
			}
		}
		if proc.Resources.Memory.Swap != nil {
			if err := mgr.SetMemorySwapMax(*proc.Resources.Memory.Swap); err != nil {
				log.Printf("cgroup: set memory swap max for %s: %v", proc.ContainerID, err)
			}
		}
	}
	if proc.Resources.CPU != nil {
		quota := int64(0)
		period := int64(100000)
		if proc.Resources.CPU.Quota != nil {
			quota = *proc.Resources.CPU.Quota
		}
		if proc.Resources.CPU.Period != nil {
			period = *proc.Resources.CPU.Period
		}
		if err := mgr.SetCPUMax(quota, period); err != nil {
			log.Printf("cgroup: set cpu max for %s: %v", proc.ContainerID, err)
		}
	}
	if proc.Resources.Pids != nil && proc.Resources.Pids.Limit != nil {
		if err := mgr.SetPidsMax(*proc.Resources.Pids.Limit); err != nil {
			log.Printf("cgroup: set pids max for %s: %v", proc.ContainerID, err)
		}
	}
}

// removeCgroup deletes a container's cgroup once it has no more tracked
// processes. Called from DeleteProcess.
func (s *ProcessSupervisor) removeCgroup(containerID string) {
	s.mu.Lock()
	mgr, ok := s.cgroups[containerID]
	if !ok {
		s.mu.Unlock()
		return
	}
	// Only remove once no tracked processes remain for the container.
	prefix := containerID + "/"
	for key := range s.processes {
		if strings.HasPrefix(key, prefix) {
			s.mu.Unlock()
			return
		}
	}
	delete(s.cgroups, containerID)
	delete(s.cgroupPaths, containerID)
	s.mu.Unlock()

	if err := mgr.Delete(); err != nil {
		log.Printf("cgroup: delete %s: %v", containerID, err)
	}
}

// processKey returns the key for a process.
func processKey(containerID, processID string) string {
	return containerID + "/" + processID
}

// AddProcess adds a process to tracking.
// Stdio connections are established in StartProcess when guest dials host.
func (s *ProcessSupervisor) AddProcess(proc *ManagedProcess) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := processKey(proc.ContainerID, proc.ID)
	if _, ok := s.processes[key]; ok {
		return processErrorf(codes.AlreadyExists, "process %s already exists", key)
	}
	if proc.FullOCI && !s.containerExistsLocked(proc.ContainerID) && proc.ID != proc.ContainerID {
		return processErrorf(codes.InvalidArgument, "init process id must match container id")
	}
	proc.exitCh = make(chan processExitStatus, 1)
	s.processes[key] = proc
	return nil
}

func (s *ProcessSupervisor) ContainerExists(containerID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.containerExistsLocked(containerID)
}

// GetProcess gets a tracked process.
func (s *ProcessSupervisor) GetProcess(containerID, processID string) (*ManagedProcess, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := processKey(containerID, processID)
	proc, ok := s.processes[key]
	if !ok {
		return nil, s.processLookupErrorLocked(containerID, processID)
	}
	return proc, nil
}

func (s *ProcessSupervisor) processLookupErrorLocked(containerID, processID string) error {
	if s.containerExistsLocked(containerID) {
		return processErrorf(codes.FailedPrecondition, "exec %s does not exist in container %s", processID, containerID)
	}
	return processErrorf(codes.NotFound, "container %s not found", containerID)
}

func (s *ProcessSupervisor) containerExistsLocked(containerID string) bool {
	prefix := containerID + "/"
	for key := range s.processes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	_, ok := s.cgroups[containerID]
	return ok
}

// DeleteProcess removes a process from tracking after ensuring it is no longer
// running and its stdio connections are closed. If the process is still alive
// it is sent SIGKILL. Once a container has no remaining tracked processes its
// cgroup is removed.
func (s *ProcessSupervisor) DeleteProcess(containerID, processID string) error {
	key := processKey(containerID, processID)

	s.mu.Lock()
	proc, ok := s.processes[key]
	if !ok {
		err := s.processLookupErrorLocked(containerID, processID)
		s.mu.Unlock()
		return err
	}
	delete(s.processes, key)
	s.mu.Unlock()

	// Kill the process if it is still running, then release its stdio.
	proc.mu.Lock()
	pid := proc.runningPIDLocked()
	running := pid != 0
	proc.mu.Unlock()

	if running && pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	proc.closeStdioConns()

	// Tear down the container cgroup once nothing references it anymore.
	s.removeCgroup(containerID)
	return nil
}

// CountProcesses returns the number of tracked processes for a container.
func (s *ProcessSupervisor) CountProcesses(containerID string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	var n uint64
	prefix := containerID + "/"
	for key, proc := range s.processes {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		proc.mu.Lock()
		exited := proc.exited
		proc.mu.Unlock()
		if !exited {
			n++
		}
	}
	return n
}

func (s *ProcessSupervisor) ContainerIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	processKeys := make([]string, 0, len(s.processes))
	for key := range s.processes {
		processKeys = append(processKeys, key)
	}
	cgroupIDs := make([]string, 0, len(s.cgroups))
	for id := range s.cgroups {
		cgroupIDs = append(cgroupIDs, id)
	}
	return containerIDsFromState(processKeys, cgroupIDs)
}

func (p *ManagedProcess) runningPIDLocked() int {
	if p.exited {
		return 0
	}
	if p.pid != 0 {
		return p.pid
	}
	if p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Pid
	}
	return 0
}

func (s *ProcessSupervisor) containerInitPID(containerID string) (int, error) {
	s.mu.Lock()
	initProc, ok := s.processes[processKey(containerID, containerID)]
	s.mu.Unlock()
	if !ok {
		return 0, processErrorf(codes.FailedPrecondition, "container %s init process not started", containerID)
	}

	initProc.mu.Lock()
	defer initProc.mu.Unlock()
	pid := initProc.runningPIDLocked()
	if pid == 0 {
		return 0, processErrorf(codes.FailedPrecondition, "container %s init process not started", containerID)
	}
	return pid, nil
}

// StartProcess starts a process.
func (s *ProcessSupervisor) StartProcess(containerID, processID string) (int, error) {
	proc, err := s.GetProcess(containerID, processID)
	if err != nil {
		return 0, err
	}

	parentPID := 0
	if proc.VMExecPath != "" && proc.ID != proc.ContainerID {
		parentPID, err = s.containerInitPID(proc.ContainerID)
		if err != nil {
			return 0, err
		}
	}

	proc.mu.Lock()
	defer proc.mu.Unlock()

	s.applyResourceLimits(proc)

	if proc.OCIRuntimePath != "" {
		return s.startViaOCIRuntime(proc)
	}
	if proc.VMExecPath != "" {
		return s.startViaVMExec(proc, parentPID)
	}

	// Build command
	if proc.Spec == nil || len(proc.Spec.Args) == 0 {
		return 0, fmt.Errorf("no command specified")
	}

	// Check if the configured rootfs is mounted and adjust paths.
	rootfsPath := processRootfsPath(proc.RootPath)
	useRootfs := false
	if _, err := os.Stat(rootfsPath); err == nil {
		// Check if it's actually a mount point with content
		if _, err := os.Stat(rootfsPath + "/bin"); err == nil {
			useRootfs = true
		}
	}

	// Resolve command path
	cmdName := proc.Spec.Args[0]
	cmdArgs := proc.Spec.Args[1:]
	cmdDir := proc.Spec.Cwd

	var cmdPath string
	if filepath.IsAbs(cmdName) {
		cmdPath = cmdName
	} else {
		// Resolve relative to PATH in Env
		pathEnv := getEnv(proc.Spec.Env, "PATH")
		if pathEnv == "" {
			// Default PATH if not set
			pathEnv = "/bin:/usr/bin:/sbin:/usr/sbin"
		}

		found := false
		for _, dir := range filepath.SplitList(pathEnv) {
			candidate := filepath.Join(dir, cmdName)
			// Check if candidate exists (in rootfs or host)
			checkPath := candidate
			if useRootfs {
				checkPath = filepath.Join(rootfsPath, candidate)
			}
			if _, err := os.Lstat(checkPath); err == nil {
				cmdPath = candidate
				found = true
				break
			}
		}
		if !found {
			// Fallback to letting exec.Command fail, or try one more guess
			cmdPath = cmdName
		}
	}

	// When using rootfs, we chroot into it instead of prepending paths
	// This ensures symlinks within the container resolve correctly (e.g., /bin/ls -> /bin/busybox)
	proc.cmd = exec.Command(cmdPath, cmdArgs...)
	proc.cmd.Env = proc.Spec.Env

	// Initialize SysProcAttr. Start the process in its own process group so a
	// signal can be delivered to the whole group (the process and any children
	// it forks), not just the leader. The TTY branch below additionally sets
	// Setsid for controlling-terminal semantics.
	proc.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	// Set chroot if using rootfs
	if useRootfs {
		proc.cmd.SysProcAttr.Chroot = rootfsPath
		// Set working directory relative to the chroot
		if cmdDir != "" {
			proc.cmd.Dir = cmdDir
		} else {
			proc.cmd.Dir = "/"
		}
	} else if cmdDir != "" {
		proc.cmd.Dir = cmdDir
	}

	// Set UID/GID if specified
	if proc.Spec.User != nil {
		proc.cmd.SysProcAttr.Credential = &syscall.Credential{
			Uid: proc.Spec.User.UID,
			Gid: proc.Spec.User.GID,
		}
		if len(proc.Spec.User.Groups) > 0 {
			proc.cmd.SysProcAttr.Credential.Groups = proc.Spec.User.Groups
		}
	}

	// Set up stdio
	if proc.Terminal {
		// Use PTY for terminal mode
		// First create PTY and connect to host, then start process
		ptmx, tty, err := pty.Open()
		if err != nil {
			return 0, fmt.Errorf("open pty: %w", err)
		}
		proc.pty = ptmx

		// Set process to use the PTY slave
		proc.cmd.Stdin = tty
		proc.cmd.Stdout = tty
		proc.cmd.Stderr = tty
		// SysProcAttr was already initialized above. Setsid creates a new
		// session and process group (pgid == pid), which is incompatible with
		// Setpgid and already gives the whole-group signalling KillProcess
		// relies on, so clear Setpgid here.
		proc.cmd.SysProcAttr.Setpgid = false
		proc.cmd.SysProcAttr.Setctty = true
		proc.cmd.SysProcAttr.Setsid = true

		// Connect to host's listening ports BEFORE starting process
		var stdinConn, stdoutConn net.Conn
		var connWg sync.WaitGroup
		var connErr error
		var connErrMu sync.Mutex

		if proc.StdinPort != 0 {
			connWg.Add(1)
			go func() {
				defer connWg.Done()
				log.Printf("PTY connecting to host stdin port %d", proc.StdinPort)
				conn, err := vsock.Dial(HostCID, proc.StdinPort, nil)
				if err != nil {
					connErrMu.Lock()
					connErr = fmt.Errorf("dial PTY stdin: %w", err)
					connErrMu.Unlock()
					log.Printf("vsock dial PTY stdin: %v", err)
					return
				}
				stdinConn = conn
				log.Printf("PTY connected to stdin")
			}()
		}

		if proc.StdoutPort != 0 {
			connWg.Add(1)
			go func() {
				defer connWg.Done()
				log.Printf("PTY connecting to host stdout port %d", proc.StdoutPort)
				conn, err := vsock.Dial(HostCID, proc.StdoutPort, nil)
				if err != nil {
					connErrMu.Lock()
					connErr = fmt.Errorf("dial PTY stdout: %w", err)
					connErrMu.Unlock()
					log.Printf("vsock dial PTY stdout: %v", err)
					return
				}
				stdoutConn = conn
				log.Printf("PTY connected to stdout")
			}()
		}

		// Wait for connections with timeout
		done := make(chan struct{})
		go func() {
			connWg.Wait()
			close(done)
		}()

		select {
		case <-done:
			log.Printf("PTY stdio connections established")
		case <-time.After(10 * time.Second):
			ptmx.Close()
			tty.Close()
			return 0, fmt.Errorf("timeout connecting PTY to host stdio ports")
		}

		connErrMu.Lock()
		if connErr != nil {
			connErrMu.Unlock()
			ptmx.Close()
			tty.Close()
			return 0, connErr
		}
		connErrMu.Unlock()

		// Now start the process
		log.Printf("Starting PTY process (connections ready)")
		if err := proc.cmd.Start(); err != nil {
			ptmx.Close()
			tty.Close()
			if stdinConn != nil {
				stdinConn.Close()
			}
			if stdoutConn != nil {
				stdoutConn.Close()
			}
			return 0, fmt.Errorf("start PTY process: %w", err)
		}

		// Close the slave side in the parent
		tty.Close()

		// Relay PTY I/O in background
		if stdinConn != nil {
			go func() {
				io.Copy(ptmx, stdinConn)
				stdinConn.Close()
			}()
		}
		if stdoutConn != nil {
			go func() {
				io.Copy(stdoutConn, ptmx)
				stdoutConn.Close()
			}()
		}
	} else {
		// Use pipes for non-terminal mode
		stdin, err := proc.cmd.StdinPipe()
		if err != nil {
			return 0, fmt.Errorf("stdin pipe: %w", err)
		}
		proc.stdin = stdin

		stdout, err := proc.cmd.StdoutPipe()
		if err != nil {
			return 0, fmt.Errorf("stdout pipe: %w", err)
		}

		stderr, err := proc.cmd.StderrPipe()
		if err != nil {
			return 0, fmt.Errorf("stderr pipe: %w", err)
		}

		// Dial to host's listening ports (host listens, guest connects)
		// This matches apple/containerization's flow
		var connWg sync.WaitGroup
		var connErr error
		var connErrMu sync.Mutex

		// Connect to stdin port on host
		if proc.StdinPort != 0 {
			connWg.Add(1)
			go func() {
				defer connWg.Done()
				log.Printf("Connecting to host stdin port %d", proc.StdinPort)
				conn, err := vsock.Dial(HostCID, proc.StdinPort, nil)
				if err != nil {
					connErrMu.Lock()
					connErr = fmt.Errorf("dial stdin: %w", err)
					connErrMu.Unlock()
					log.Printf("vsock dial stdin: %v", err)
					return
				}
				log.Printf("Connected to stdin")
				proc.stdinConn = conn
			}()
		}

		// Connect to stdout port on host
		if proc.StdoutPort != 0 {
			connWg.Add(1)
			go func() {
				defer connWg.Done()
				log.Printf("Connecting to host stdout port %d", proc.StdoutPort)
				conn, err := vsock.Dial(HostCID, proc.StdoutPort, nil)
				if err != nil {
					connErrMu.Lock()
					connErr = fmt.Errorf("dial stdout: %w", err)
					connErrMu.Unlock()
					log.Printf("vsock dial stdout: %v", err)
					return
				}
				log.Printf("Connected to stdout")
				proc.stdoutConn = conn
			}()
		}

		// Connect to stderr port on host
		if proc.StderrPort != 0 {
			connWg.Add(1)
			go func() {
				defer connWg.Done()
				log.Printf("Connecting to host stderr port %d", proc.StderrPort)
				conn, err := vsock.Dial(HostCID, proc.StderrPort, nil)
				if err != nil {
					connErrMu.Lock()
					connErr = fmt.Errorf("dial stderr: %w", err)
					connErrMu.Unlock()
					log.Printf("vsock dial stderr: %v", err)
					return
				}
				log.Printf("Connected to stderr")
				proc.stderrConn = conn
			}()
		}

		// Wait for all connections (with timeout)
		done := make(chan struct{})
		go func() {
			connWg.Wait()
			close(done)
		}()

		select {
		case <-done:
			log.Printf("All stdio connections established")
		case <-time.After(10 * time.Second):
			log.Printf("Timeout waiting for stdio connections")
			return 0, fmt.Errorf("timeout dialing host stdio ports")
		}

		connErrMu.Lock()
		if connErr != nil {
			connErrMu.Unlock()
			return 0, connErr
		}
		connErrMu.Unlock()

		// Now start the process - all connections are ready
		log.Printf("Starting process (all connections ready)")
		if err := proc.cmd.Start(); err != nil {
			return 0, fmt.Errorf("start: %w", err)
		}

		// Relay stdio in background. Capture each connection into a local so the
		// relay does not race with closeStdioConns (which nils the fields once
		// the process exits).
		if c := proc.stdinConn; c != nil {
			go func() {
				io.Copy(stdin, c)
				stdin.Close()
				c.Close()
			}()
		}
		if c := proc.stdoutConn; c != nil {
			go func() {
				io.Copy(c, stdout)
				c.Close()
			}()
		}
		if c := proc.stderrConn; c != nil {
			go func() {
				io.Copy(c, stderr)
				c.Close()
			}()
		}
	}

	// Account the process in its container cgroup so stats report real usage,
	// and mark its pid as exec.Cmd-owned so the orphan reaper leaves it alone.
	pid := proc.cmd.Process.Pid
	proc.pid = pid
	s.placeInCgroup(proc, pid)
	s.trackPID(pid)

	// Wait for exit in background, then close stdio connections so the host
	// relay observes EOF instead of a half-open connection.
	go func() {
		err := proc.cmd.Wait()
		s.untrackPID(pid)
		proc.recordExit(err)
		proc.closeStdioConns()
		log.Printf("Process %s/%s exited with code %d", proc.ContainerID, proc.ID, proc.exitCode)
	}()

	return pid, nil
}

// recordExit stores the process exit code from cmd.Wait's error and signals
// waiters. Safe to call once per process.
func (p *ManagedProcess) recordExit(waitErr error) {
	status := processExitStatusFromWaitErr(waitErr, time.Now())
	p.recordExitStatus(status)
}

func (p *ManagedProcess) recordExitStatus(status processExitStatus) {
	p.mu.Lock()
	p.exited = true
	p.exitCode = status.ExitCode
	p.exitedAt = status.ExitedAt
	p.mu.Unlock()

	select {
	case p.exitCh <- status:
	default:
	}
}

// closeStdioConns closes any vsock stdio connections established for the
// process. Closing is idempotent at the net.Conn level.
func (p *ManagedProcess) closeStdioConns() {
	p.mu.Lock()
	conns := []net.Conn{p.stdinConn, p.stdoutConn, p.stderrConn}
	p.stdinConn, p.stdoutConn, p.stderrConn = nil, nil, nil
	pty := p.pty
	p.pty = nil
	p.mu.Unlock()

	for _, c := range conns {
		if c != nil {
			c.Close()
		}
	}
	if pty != nil {
		pty.Close()
	}
}

func vmexecProcessJSON(config []byte, fullOCI bool) ([]byte, error) {
	if !fullOCI {
		return config, nil
	}
	var spec struct {
		Process json.RawMessage `json:"process"`
	}
	if err := json.Unmarshal(config, &spec); err != nil {
		return nil, fmt.Errorf("parse OCI config: %w", err)
	}
	if len(spec.Process) == 0 || string(spec.Process) == "null" {
		return nil, fmt.Errorf("OCI config missing process")
	}
	return spec.Process, nil
}

func writeVMExecSpec(bundlePath string, proc *ManagedProcess, parentPID int) ([]string, error) {
	if proc.ID == proc.ContainerID {
		specPath := filepath.Join(bundlePath, "config.json")
		if err := os.WriteFile(specPath, proc.Configuration, 0644); err != nil {
			return nil, fmt.Errorf("write config.json: %w", err)
		}
		return []string{"run", "--bundle-path", bundlePath}, nil
	}
	if parentPID == 0 {
		return nil, processErrorf(codes.FailedPrecondition, "container %s init process not started", proc.ContainerID)
	}
	processJSON, err := vmexecProcessJSON(proc.Configuration, proc.FullOCI)
	if err != nil {
		return nil, err
	}
	processPath := filepath.Join(bundlePath, "process.json")
	if err := os.WriteFile(processPath, processJSON, 0644); err != nil {
		return nil, fmt.Errorf("write process.json: %w", err)
	}
	return []string{
		"exec",
		"--parent-pid", strconv.Itoa(parentPID),
		"--process-path", processPath,
	}, nil
}

func ociRuntimeBundlePath(containerID string) string {
	return filepath.Join("/run/container", containerID)
}

func writeOCIRuntimeBundle(bundlePath string, proc *ManagedProcess) error {
	if err := os.MkdirAll(bundlePath, 0755); err != nil {
		return fmt.Errorf("create bundle dir: %w", err)
	}
	specPath := filepath.Join(bundlePath, "config.json")
	if err := os.WriteFile(specPath, proc.Configuration, 0644); err != nil {
		return fmt.Errorf("write config.json: %w", err)
	}
	return nil
}

func readPidFile(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("read pid file: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid pid file %s", path)
	}
	return pid, nil
}

func readVMExecPID(r io.Reader) (int, error) {
	return readVMExecInt32(r, "pid")
}

func readVMExecTTYFD(r io.Reader) (int, error) {
	return readVMExecInt32(r, "tty fd")
}

func readVMExecInt32(r io.Reader, name string) (int, error) {
	var data [4]byte
	if _, err := io.ReadFull(r, data[:]); err != nil {
		return 0, fmt.Errorf("read vmexec %s: %w", name, err)
	}
	n := int(int32(binary.NativeEndian.Uint32(data[:])))
	if n <= 0 {
		return 0, fmt.Errorf("invalid vmexec %s %d", name, n)
	}
	return n, nil
}

func ackVMExecPID(w io.Writer) error {
	if _, err := io.WriteString(w, vmexecAckPID); err != nil {
		return fmt.Errorf("ack vmexec pid: %w", err)
	}
	return nil
}

func ackVMExecTTY(w io.Writer) error {
	if _, err := io.WriteString(w, vmexecAckTTY); err != nil {
		return fmt.Errorf("ack vmexec tty: %w", err)
	}
	return nil
}

func openProcessFD(pid, targetFD int) (*os.File, error) {
	pidfd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, fmt.Errorf("pidfd open %d: %w", pid, err)
	}
	defer unix.Close(pidfd)

	fd, err := unix.PidfdGetfd(pidfd, targetFD, 0)
	if err != nil {
		return nil, fmt.Errorf("pidfd getfd %d: %w", targetFD, err)
	}
	return os.NewFile(uintptr(fd), "vmexec-tty"), nil
}

func readVMExecError(r io.Reader) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("read vmexec error: %w", err)
	}
	msg := strings.TrimSpace(string(data))
	if msg != "" {
		return fmt.Errorf("vmexec error: %s", msg)
	}
	return nil
}

func runtimeOutputError(action string, output []byte, err error) error {
	msg := strings.TrimSpace(string(output))
	if msg == "" {
		return fmt.Errorf("%s: %w", action, err)
	}
	return fmt.Errorf("%s: %w: %s", action, err, msg)
}

func (s *ProcessSupervisor) startViaOCIRuntime(proc *ManagedProcess) (int, error) {
	if proc.ID != proc.ContainerID {
		return 0, processErrorf(codes.InvalidArgument, "OCI runtime can only start container init processes")
	}

	bundlePath := ociRuntimeBundlePath(proc.ContainerID)
	if err := writeOCIRuntimeBundle(bundlePath, proc); err != nil {
		return 0, err
	}

	if err := s.connectRuntimeStdio(proc); err != nil {
		return 0, err
	}

	var consoleListener *net.UnixListener
	var consolePath string
	var consoleCh chan consoleResult
	if proc.Terminal {
		var err error
		consoleListener, consolePath, err = listenRuntimeConsole(bundlePath)
		if err != nil {
			return 0, err
		}
		defer consoleListener.Close()
		consoleCh = make(chan consoleResult, 1)
		go func() {
			file, err := receiveRuntimeConsole(consoleListener)
			consoleCh <- consoleResult{file: file, err: err}
		}()
	}

	pidFile := filepath.Join(bundlePath, "runc-pid")
	args := []string{
		"--root", ociRuntimeRoot,
		"create",
		"--pid-file", pidFile,
	}
	if consolePath != "" {
		args = append(args, "--console-socket", consolePath)
	}
	args = append(args,
		"--bundle", bundlePath,
		proc.ContainerID,
	)
	createCmd := exec.Command(proc.OCIRuntimePath, args...)
	if !proc.Terminal && proc.stdinConn != nil {
		createCmd.Stdin = proc.stdinConn
	}
	var createOutput bytes.Buffer
	if !proc.Terminal && proc.stdoutConn != nil {
		createCmd.Stdout = proc.stdoutConn
	} else {
		createCmd.Stdout = &createOutput
	}
	if !proc.Terminal && proc.stderrConn != nil {
		createCmd.Stderr = proc.stderrConn
	} else {
		createCmd.Stderr = &createOutput
	}

	log.Printf("Starting OCI runtime: %s %s", proc.OCIRuntimePath, strings.Join(args, " "))
	if err := createCmd.Run(); err != nil {
		return 0, runtimeOutputError("create OCI container", createOutput.Bytes(), err)
	}
	if proc.Terminal {
		res := <-consoleCh
		if res.err != nil {
			return 0, res.err
		}
		proc.pty = res.file
	}
	pid, err := readPidFile(pidFile)
	if err != nil {
		return 0, err
	}

	startArgs := []string{"--root", ociRuntimeRoot, "start", proc.ContainerID}
	startCmd := exec.Command(proc.OCIRuntimePath, startArgs...)
	var startOutput bytes.Buffer
	startCmd.Stdout = &startOutput
	startCmd.Stderr = &startOutput
	log.Printf("Starting OCI container: %s %s", proc.OCIRuntimePath, strings.Join(startArgs, " "))
	if err := startCmd.Run(); err != nil {
		return 0, runtimeOutputError("start OCI container", startOutput.Bytes(), err)
	}
	if proc.Terminal {
		relayRuntimeTTY(proc)
	}

	proc.pid = pid
	s.placeInCgroup(proc, pid)
	s.trackPID(pid)
	go s.waitRuntimeProcess(proc, pid)
	return pid, nil
}

func (s *ProcessSupervisor) connectRuntimeStdio(proc *ManagedProcess) error {
	var connWg sync.WaitGroup
	var connErr error
	var connErrMu sync.Mutex

	dial := func(name string, port uint32, save func(net.Conn)) {
		if port == 0 {
			return
		}
		connWg.Add(1)
		go func() {
			defer connWg.Done()
			conn, err := vsock.Dial(HostCID, port, nil)
			if err != nil {
				connErrMu.Lock()
				connErr = fmt.Errorf("dial %s: %w", name, err)
				connErrMu.Unlock()
				return
			}
			save(conn)
		}()
	}
	dial("stdin", proc.StdinPort, func(conn net.Conn) { proc.stdinConn = conn })
	dial("stdout", proc.StdoutPort, func(conn net.Conn) { proc.stdoutConn = conn })
	if !proc.Terminal {
		dial("stderr", proc.StderrPort, func(conn net.Conn) { proc.stderrConn = conn })
	}

	done := make(chan struct{})
	go func() {
		connWg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		return fmt.Errorf("timeout connecting to host stdio ports")
	}
	connErrMu.Lock()
	defer connErrMu.Unlock()
	return connErr
}

type consoleResult struct {
	file *os.File
	err  error
}

func listenRuntimeConsole(bundlePath string) (*net.UnixListener, string, error) {
	path := filepath.Join(bundlePath, "console.sock")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, "", fmt.Errorf("remove console socket: %w", err)
	}
	addr := &net.UnixAddr{Name: path, Net: "unix"}
	listener, err := net.ListenUnix("unix", addr)
	if err != nil {
		return nil, "", fmt.Errorf("listen console socket: %w", err)
	}
	return listener, path, nil
}

func receiveRuntimeConsole(listener *net.UnixListener) (*os.File, error) {
	if err := listener.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return nil, fmt.Errorf("set console deadline: %w", err)
	}
	conn, err := listener.AcceptUnix()
	if err != nil {
		return nil, fmt.Errorf("accept console socket: %w", err)
	}
	defer conn.Close()

	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return nil, fmt.Errorf("set console read deadline: %w", err)
	}

	buf := make([]byte, 1)
	oob := make([]byte, unix.CmsgSpace(4))
	_, oobn, _, _, err := conn.ReadMsgUnix(buf, oob)
	if err != nil {
		return nil, fmt.Errorf("receive console fd: %w", err)
	}
	msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return nil, fmt.Errorf("parse console control message: %w", err)
	}
	for _, msg := range msgs {
		fds, err := unix.ParseUnixRights(&msg)
		if err != nil {
			continue
		}
		if len(fds) == 0 {
			continue
		}
		for _, fd := range fds[1:] {
			unix.Close(fd)
		}
		return os.NewFile(uintptr(fds[0]), "runc-console"), nil
	}
	return nil, fmt.Errorf("console socket did not include fd")
}

func relayRuntimeTTY(proc *ManagedProcess) {
	ptmx := proc.pty
	if ptmx == nil {
		return
	}
	if c := proc.stdinConn; c != nil {
		go func() {
			io.Copy(ptmx, c)
			c.Close()
		}()
	}
	if c := proc.stdoutConn; c != nil {
		go func() {
			io.Copy(c, ptmx)
			c.Close()
		}()
	}
}

func (s *ProcessSupervisor) waitRuntimeProcess(proc *ManagedProcess, pid int) {
	var waitStatus syscall.WaitStatus
	_, err := syscall.Wait4(pid, &waitStatus, 0, nil)
	s.untrackPID(pid)
	if err != nil {
		proc.recordExitStatus(processExitStatus{ExitCode: -1, ExitedAt: time.Now()})
	} else {
		proc.recordExitStatus(processExitStatusFromWaitStatus(waitStatus, time.Now()))
	}
	proc.closeStdioConns()

	deleteCmd := exec.Command(proc.OCIRuntimePath, "--root", ociRuntimeRoot, "delete", "--force", proc.ContainerID)
	if output, err := deleteCmd.CombinedOutput(); err != nil {
		log.Printf("delete OCI container %s: %v: %s", proc.ContainerID, err, strings.TrimSpace(string(output)))
	}
	log.Printf("OCI runtime %s/%s exited with code %d", proc.ContainerID, proc.ID, proc.exitCode)
}

// startViaVMExec launches a process via the vmexec OCI runtime binary.
// Communication uses pipe synchronization:
//
//	fd 3 (sync): written by vmexec with the child pid
//	fd 4 (ack): read by vmexec for child pid acknowledgement
//	fd 5 (error): written by vmexec on failure
//
// Caller must hold proc.mu.
func (s *ProcessSupervisor) startViaVMExec(proc *ManagedProcess, parentPID int) (int, error) {
	// Create a bundle directory with config.json
	bundlePath := fmt.Sprintf("/run/vmexec/%s/%s", proc.ContainerID, proc.ID)
	if err := os.MkdirAll(bundlePath, 0755); err != nil {
		return 0, fmt.Errorf("create bundle dir: %w", err)
	}

	args, err := writeVMExecSpec(bundlePath, proc, parentPID)
	if err != nil {
		return 0, err
	}

	// Create synchronization pipes
	syncR, syncW, err := os.Pipe()
	if err != nil {
		return 0, fmt.Errorf("create sync pipe: %w", err)
	}
	ackR, ackW, err := os.Pipe()
	if err != nil {
		syncR.Close()
		syncW.Close()
		return 0, fmt.Errorf("create ack pipe: %w", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		syncR.Close()
		syncW.Close()
		ackR.Close()
		ackW.Close()
		return 0, fmt.Errorf("create error pipe: %w", err)
	}

	// Build vmexec command
	proc.cmd = exec.Command(proc.VMExecPath, args...)
	proc.cmd.ExtraFiles = []*os.File{syncW, ackR, errW} // fd 3, 4, 5

	// Connect to host's listening ports for stdio
	var connWg sync.WaitGroup
	var connErr error
	var connErrMu sync.Mutex

	if proc.StdinPort != 0 {
		connWg.Add(1)
		go func() {
			defer connWg.Done()
			conn, err := vsock.Dial(HostCID, proc.StdinPort, nil)
			if err != nil {
				connErrMu.Lock()
				connErr = fmt.Errorf("dial stdin: %w", err)
				connErrMu.Unlock()
				return
			}
			proc.stdinConn = conn
		}()
	}
	if proc.StdoutPort != 0 {
		connWg.Add(1)
		go func() {
			defer connWg.Done()
			conn, err := vsock.Dial(HostCID, proc.StdoutPort, nil)
			if err != nil {
				connErrMu.Lock()
				connErr = fmt.Errorf("dial stdout: %w", err)
				connErrMu.Unlock()
				return
			}
			proc.stdoutConn = conn
		}()
	}
	if !proc.Terminal && proc.StderrPort != 0 {
		connWg.Add(1)
		go func() {
			defer connWg.Done()
			conn, err := vsock.Dial(HostCID, proc.StderrPort, nil)
			if err != nil {
				connErrMu.Lock()
				connErr = fmt.Errorf("dial stderr: %w", err)
				connErrMu.Unlock()
				return
			}
			proc.stderrConn = conn
		}()
	}

	done := make(chan struct{})
	go func() {
		connWg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		return 0, fmt.Errorf("timeout connecting to host stdio ports")
	}
	connErrMu.Lock()
	if connErr != nil {
		connErrMu.Unlock()
		return 0, connErr
	}
	connErrMu.Unlock()

	if !proc.Terminal {
		// Wire stdio to vsock connections.
		if proc.stdinConn != nil {
			proc.cmd.Stdin = proc.stdinConn
		}
		if proc.stdoutConn != nil {
			proc.cmd.Stdout = proc.stdoutConn
		}
		if proc.stderrConn != nil {
			proc.cmd.Stderr = proc.stderrConn
		}
	}

	// Start vmexec
	log.Printf("Starting vmexec: %s %s", proc.VMExecPath, strings.Join(args, " "))
	if err := proc.cmd.Start(); err != nil {
		syncR.Close()
		syncW.Close()
		ackR.Close()
		ackW.Close()
		errR.Close()
		errW.Close()
		return 0, fmt.Errorf("start vmexec: %w", err)
	}

	// Close child-side pipe ends
	syncW.Close()
	ackR.Close()
	errW.Close()

	processPID, pidErr := readVMExecPID(syncR)
	if pidErr != nil {
		ackW.Close()
		syncR.Close()
		errR.Close()
		return 0, pidErr
	}

	s.placeInCgroup(proc, processPID)

	if err := ackVMExecPID(ackW); err != nil {
		ackW.Close()
		syncR.Close()
		errR.Close()
		return 0, err
	}

	if proc.Terminal {
		ttyFD, err := readVMExecTTYFD(syncR)
		if err != nil {
			ackW.Close()
			syncR.Close()
			errR.Close()
			return 0, err
		}
		proc.pty, err = openProcessFD(processPID, ttyFD)
		if err != nil {
			ackW.Close()
			syncR.Close()
			errR.Close()
			return 0, err
		}
		if err := ackVMExecTTY(ackW); err != nil {
			ackW.Close()
			syncR.Close()
			errR.Close()
			return 0, err
		}
	}
	syncR.Close()
	ackW.Close()

	err = readVMExecError(errR)
	errR.Close()
	if err != nil {
		return 0, err
	}

	if proc.Terminal {
		ptmx := proc.pty
		if c := proc.stdinConn; c != nil {
			go func() {
				io.Copy(ptmx, c)
				c.Close()
			}()
		}
		if c := proc.stdoutConn; c != nil {
			go func() {
				io.Copy(c, ptmx)
				c.Close()
			}()
		}
	}

	helperPID := proc.cmd.Process.Pid
	proc.pid = processPID
	s.trackPID(helperPID)

	// Wait for exit in background.
	go func() {
		err := proc.cmd.Wait()
		s.untrackPID(helperPID)
		proc.recordExit(err)
		proc.closeStdioConns()
		os.RemoveAll(bundlePath)
		log.Printf("vmexec %s/%s exited with code %d", proc.ContainerID, proc.ID, proc.exitCode)
	}()

	return processPID, nil
}

// WaitProcess waits for a process to exit.
func (s *ProcessSupervisor) WaitProcess(containerID, processID string, timeoutSeconds int32) (processExitStatus, error) {
	proc, err := s.GetProcess(containerID, processID)
	if err != nil {
		return processExitStatus{}, err
	}

	proc.mu.Lock()
	if proc.exited {
		status := processExitStatus{
			ExitCode: proc.exitCode,
			ExitedAt: proc.exitedAt,
		}
		proc.mu.Unlock()
		return status, nil
	}
	proc.mu.Unlock()

	if timeoutSeconds > 0 {
		select {
		case status := <-proc.exitCh:
			return status, nil
		case <-time.After(time.Duration(timeoutSeconds) * time.Second):
			return processExitStatus{}, fmt.Errorf("timeout waiting for process")
		}
	}

	status := <-proc.exitCh
	return status, nil
}

// KillProcess sends a signal to a process. Because processes are started in
// their own process group (Setpgid), the signal is delivered to the whole group
// so children forked by the process are signalled too. If group delivery fails
// (e.g. the process already exited), it falls back to signalling the leader.
func (s *ProcessSupervisor) KillProcess(containerID, processID string, sig syscall.Signal) (int, error) {
	proc, err := s.GetProcess(containerID, processID)
	if err != nil {
		return 0, err
	}

	proc.mu.Lock()
	defer proc.mu.Unlock()

	pid := proc.runningPIDLocked()
	if pid == 0 {
		return 0, processErrorf(codes.FailedPrecondition, "process %s/%s not started", containerID, processID)
	}

	if err := syscall.Kill(-pid, sig); err != nil {
		// Fall back to the leader if the group is gone (e.g. ESRCH).
		if err := syscall.Kill(pid, sig); err != nil {
			return -1, err
		}
	}
	return 0, nil
}

// ResizeProcess resizes the PTY of a terminal process.
func (s *ProcessSupervisor) ResizeProcess(containerID, processID string, rows, cols int) error {
	proc, err := s.GetProcess(containerID, processID)
	if err != nil {
		return err
	}

	proc.mu.Lock()
	defer proc.mu.Unlock()

	if proc.pty == nil {
		return processErrorf(codes.Unimplemented, "resize not supported")
	}

	return pty.Setsize(proc.pty, &pty.Winsize{
		Rows: uint16(rows),
		Cols: uint16(cols),
	})
}

// CloseProcessStdin closes stdin for a process. For pipe-based (non-TTY)
// processes this closes the stdin pipe; for TTY processes there is no separate
// stdin handle, so the host's stdin relay goroutine closing the vsock
// connection is what signals EOF. Closing the stdin vsock connection here makes
// that explicit and works for both modes.
func (s *ProcessSupervisor) CloseProcessStdin(containerID, processID string) error {
	proc, err := s.GetProcess(containerID, processID)
	if err != nil {
		return err
	}

	proc.mu.Lock()
	defer proc.mu.Unlock()

	if proc.stdin != nil {
		if err := proc.stdin.Close(); err != nil {
			return err
		}
		proc.stdin = nil
	}
	if proc.stdinConn != nil {
		proc.stdinConn.Close()
		proc.stdinConn = nil
	}
	return nil
}

// trackPID records a pid as owned by an exec.Cmd so the orphan reaper leaves it
// for cmd.Wait. untrackPID is the inverse, called once the process has been
// waited on.
func (s *ProcessSupervisor) trackPID(pid int) {
	s.mu.Lock()
	s.ownedPIDs[pid] = struct{}{}
	s.mu.Unlock()
}

func (s *ProcessSupervisor) untrackPID(pid int) {
	s.mu.Lock()
	delete(s.ownedPIDs, pid)
	s.mu.Unlock()
}

func (s *ProcessSupervisor) ownsPID(pid int) bool {
	s.mu.Lock()
	_, ok := s.ownedPIDs[pid]
	s.mu.Unlock()
	return ok
}

// ReapChildren reaps orphaned zombie processes re-parented to vminitd (PID 1).
//
// It must NOT reap processes owned by an exec.Cmd: Go's os/exec relies on its
// own wait4 in cmd.Wait, and a competing wait4(-1) that wins the race makes
// cmd.Wait fail with "no child processes" and yields a bogus exit code. To
// avoid that, each ready child is first inspected with WNOWAIT (which leaves it
// reapable); only children NOT tracked as exec.Cmd-owned are actually reaped.
func (s *ProcessSupervisor) ReapChildren() {
	for {
		var status syscall.WaitStatus
		// Peek at the next exited child without consuming it.
		pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG|syscall.WNOWAIT, nil)
		if err != nil || pid <= 0 {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if s.ownsPID(pid) {
			// Owned by an exec.Cmd; let cmd.Wait reap it. Yield briefly so we
			// don't spin while cmd.Wait runs.
			time.Sleep(10 * time.Millisecond)
			continue
		}
		// Orphan: actually reap it now.
		var reaped syscall.WaitStatus
		if _, err := syscall.Wait4(pid, &reaped, syscall.WNOHANG, nil); err == nil {
			log.Printf("Reaped orphan process: pid=%d status=%d", pid, reaped.ExitStatus())
		}
	}
}

// getEnv retrieves the value of an environment variable from a slice.
func getEnv(env []string, key string) string {
	prefix := key + "="
	for _, e := range env {
		if len(e) >= len(prefix) && e[:len(prefix)] == prefix {
			return e[len(prefix):]
		}
	}
	return ""
}
