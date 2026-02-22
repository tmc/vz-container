//go:build linux

package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/creack/pty"
	"github.com/mdlayher/vsock"
)

const (
	// HostCID is the vsock CID for the host
	HostCID = 2 // VMADDR_CID_HOST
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

	// OCIRuntimePath is the path to vmexec (or compatible OCI runtime).
	// When set, the process is launched via vmexec with pipe synchronization
	// instead of direct exec.
	OCIRuntimePath string

	// Configuration is the raw OCI process spec JSON bytes.
	Configuration []byte

	cmd      *exec.Cmd
	pty      *os.File
	stdin    io.WriteCloser
	exitCh   chan int
	exitCode int
	exited   bool
	mu       sync.Mutex

	// Stdio connections (established during StartProcess by dialing host)
	stdinConn  net.Conn
	stdoutConn net.Conn
	stderrConn net.Conn
}

// ProcessSupervisor manages container processes and reaps zombies.
type ProcessSupervisor struct {
	processes map[string]*ManagedProcess // key: containerID/processID
	mu        sync.Mutex
}

// NewProcessSupervisor creates a new process supervisor.
func NewProcessSupervisor() *ProcessSupervisor {
	return &ProcessSupervisor{
		processes: make(map[string]*ManagedProcess),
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
	proc.exitCh = make(chan int, 1)
	s.processes[key] = proc
	return nil
}

// GetProcess gets a tracked process.
func (s *ProcessSupervisor) GetProcess(containerID, processID string) (*ManagedProcess, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := processKey(containerID, processID)
	proc, ok := s.processes[key]
	if !ok {
		return nil, fmt.Errorf("process not found: %s", key)
	}
	return proc, nil
}

// DeleteProcess removes a process from tracking.
func (s *ProcessSupervisor) DeleteProcess(containerID, processID string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := processKey(containerID, processID)
	delete(s.processes, key)
}

// StartProcess starts a process.
func (s *ProcessSupervisor) StartProcess(containerID, processID string) (int, error) {
	proc, err := s.GetProcess(containerID, processID)
	if err != nil {
		return 0, err
	}

	proc.mu.Lock()
	defer proc.mu.Unlock()

	// If an OCI runtime path is specified, launch via vmexec
	if proc.OCIRuntimePath != "" {
		return s.startViaVMExec(proc)
	}

	// Build command
	if proc.Spec == nil || len(proc.Spec.Args) == 0 {
		return 0, fmt.Errorf("no command specified")
	}

	// Check if rootfs is mounted and adjust paths
	// When running OCI containers, /dev/vda is mounted to /rootfs
	rootfsPath := "/rootfs"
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

	// Initialize SysProcAttr
	proc.cmd.SysProcAttr = &syscall.SysProcAttr{}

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
		// SysProcAttr was already initialized above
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

		// Relay stdio in background
		if proc.stdinConn != nil {
			go func() {
				io.Copy(stdin, proc.stdinConn)
				stdin.Close()
				proc.stdinConn.Close()
			}()
		}
		if proc.stdoutConn != nil {
			go func() {
				io.Copy(proc.stdoutConn, stdout)
				proc.stdoutConn.Close()
			}()
		}
		if proc.stderrConn != nil {
			go func() {
				io.Copy(proc.stderrConn, stderr)
				proc.stderrConn.Close()
			}()
		}
	}

	// Wait for exit in background
	go func() {
		err := proc.cmd.Wait()
		proc.mu.Lock()
		proc.exited = true
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				proc.exitCode = exitErr.ExitCode()
			} else {
				proc.exitCode = -1
			}
		} else {
			proc.exitCode = 0
		}
		proc.mu.Unlock()

		select {
		case proc.exitCh <- proc.exitCode:
		default:
		}
		log.Printf("Process %s/%s exited with code %d", proc.ContainerID, proc.ID, proc.exitCode)
	}()

	return proc.cmd.Process.Pid, nil
}

// startViaVMExec launches a process via the vmexec OCI runtime binary.
// Communication uses pipe synchronization:
//
//	fd 3 (sync): read by vmexec, closed by vminitd to signal start
//	fd 4 (ack): written by vmexec to signal ready
//	fd 5 (error): written by vmexec on failure
//
// Caller must hold proc.mu.
func (s *ProcessSupervisor) startViaVMExec(proc *ManagedProcess) (int, error) {
	// Create a bundle directory with config.json
	bundlePath := fmt.Sprintf("/run/vmexec/%s/%s", proc.ContainerID, proc.ID)
	if err := os.MkdirAll(bundlePath, 0755); err != nil {
		return 0, fmt.Errorf("create bundle dir: %w", err)
	}

	// Write the OCI spec to config.json
	specPath := filepath.Join(bundlePath, "config.json")
	if err := os.WriteFile(specPath, proc.Configuration, 0644); err != nil {
		return 0, fmt.Errorf("write config.json: %w", err)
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
	proc.cmd = exec.Command(proc.OCIRuntimePath, "run", "--bundle-path="+bundlePath)
	proc.cmd.ExtraFiles = []*os.File{syncR, ackW, errW} // fd 3, 4, 5

	// Set up stdio (connect to host ports)
	if proc.Terminal {
		// For terminal mode, set up PTY before starting vmexec
		// TODO: PTY relay for vmexec
		proc.cmd.Stdin = os.Stdin
		proc.cmd.Stdout = os.Stdout
		proc.cmd.Stderr = os.Stderr
	}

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
	if proc.StderrPort != 0 {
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

	// Wire stdio to vsock connections
	if proc.stdinConn != nil {
		proc.cmd.Stdin = proc.stdinConn
	}
	if proc.stdoutConn != nil {
		proc.cmd.Stdout = proc.stdoutConn
	}
	if proc.stderrConn != nil {
		proc.cmd.Stderr = proc.stderrConn
	}

	// Start vmexec
	log.Printf("Starting vmexec: %s run --bundle-path=%s", proc.OCIRuntimePath, bundlePath)
	if err := proc.cmd.Start(); err != nil {
		return 0, fmt.Errorf("start vmexec: %w", err)
	}

	// Close child-side pipe ends
	syncR.Close()
	ackW.Close()
	errW.Close()

	// Wait for vmexec to signal ready (reads from ack pipe)
	ackBuf := make([]byte, 1)
	_, ackErr := ackR.Read(ackBuf)
	ackR.Close()

	// Check for error from vmexec
	errBuf := make([]byte, 4096)
	n, _ := errR.Read(errBuf)
	errR.Close()
	if n > 0 {
		return 0, fmt.Errorf("vmexec error: %s", string(errBuf[:n]))
	}

	if ackErr != nil {
		return 0, fmt.Errorf("vmexec ack: %w", ackErr)
	}

	// Signal vmexec to start (close sync pipe)
	syncW.Close()

	// Wait for exit in background
	go func() {
		err := proc.cmd.Wait()
		proc.mu.Lock()
		proc.exited = true
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				proc.exitCode = exitErr.ExitCode()
			} else {
				proc.exitCode = -1
			}
		} else {
			proc.exitCode = 0
		}
		proc.mu.Unlock()

		select {
		case proc.exitCh <- proc.exitCode:
		default:
		}

		// Clean up stdio connections
		if proc.stdinConn != nil {
			proc.stdinConn.Close()
		}
		if proc.stdoutConn != nil {
			proc.stdoutConn.Close()
		}
		if proc.stderrConn != nil {
			proc.stderrConn.Close()
		}

		// Clean up bundle directory
		os.RemoveAll(bundlePath)

		log.Printf("vmexec %s/%s exited with code %d", proc.ContainerID, proc.ID, proc.exitCode)
	}()

	return proc.cmd.Process.Pid, nil
}

// WaitProcess waits for a process to exit.
func (s *ProcessSupervisor) WaitProcess(containerID, processID string, timeoutSeconds int32) (int, error) {
	proc, err := s.GetProcess(containerID, processID)
	if err != nil {
		return 0, err
	}

	proc.mu.Lock()
	if proc.exited {
		code := proc.exitCode
		proc.mu.Unlock()
		return code, nil
	}
	proc.mu.Unlock()

	if timeoutSeconds > 0 {
		select {
		case code := <-proc.exitCh:
			return code, nil
		case <-time.After(time.Duration(timeoutSeconds) * time.Second):
			return 0, fmt.Errorf("timeout waiting for process")
		}
	}

	code := <-proc.exitCh
	return code, nil
}

// KillProcess sends a signal to a process.
func (s *ProcessSupervisor) KillProcess(containerID, processID string, sig syscall.Signal) (int, error) {
	proc, err := s.GetProcess(containerID, processID)
	if err != nil {
		return 0, err
	}

	proc.mu.Lock()
	defer proc.mu.Unlock()

	if proc.cmd == nil || proc.cmd.Process == nil {
		return 0, fmt.Errorf("process not started")
	}

	if err := proc.cmd.Process.Signal(sig); err != nil {
		return -1, err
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
		return fmt.Errorf("process has no pty")
	}

	return pty.Setsize(proc.pty, &pty.Winsize{
		Rows: uint16(rows),
		Cols: uint16(cols),
	})
}

// CloseProcessStdin closes stdin for a process.
func (s *ProcessSupervisor) CloseProcessStdin(containerID, processID string) error {
	proc, err := s.GetProcess(containerID, processID)
	if err != nil {
		return err
	}

	proc.mu.Lock()
	defer proc.mu.Unlock()

	if proc.stdin != nil {
		return proc.stdin.Close()
	}
	return nil
}

// ReapChildren handles SIGCHLD and reaps zombie processes.
func (s *ProcessSupervisor) ReapChildren() {
	sigCh := make(chan os.Signal, 32)
	// Note: signal.Notify for SIGCHLD doesn't work well in Go
	// Instead, we poll for zombies periodically
	go func() {
		for {
			var status syscall.WaitStatus
			pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil)
			if err != nil || pid <= 0 {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			log.Printf("Reaped zombie process: pid=%d status=%d", pid, status.ExitStatus())
		}
	}()
	<-sigCh // Block forever (never receives)
}

// relayStdinFromVsock relays stdin from vsock to a process.
// Guest LISTENS on stdin port, host connects to it.
func (s *ProcessSupervisor) relayStdinFromVsock(proc *ManagedProcess, stdin io.WriteCloser) {
	if proc.StdinPort == 0 {
		return
	}

	// Listen on the stdin port for host connection
	listener, err := vsock.Listen(proc.StdinPort, nil)
	if err != nil {
		log.Printf("vsock listen stdin port %d: %v", proc.StdinPort, err)
		return
	}
	defer listener.Close()

	log.Printf("Listening for stdin on port %d", proc.StdinPort)
	conn, err := listener.Accept()
	if err != nil {
		log.Printf("vsock accept stdin port %d: %v", proc.StdinPort, err)
		return
	}
	defer conn.Close()

	log.Printf("Host connected to stdin port %d", proc.StdinPort)
	io.Copy(stdin, conn)
	stdin.Close()
}

// relayToVsock relays output to a vsock port.
// Guest LISTENS on output port, host connects to read.
func (s *ProcessSupervisor) relayToVsock(port uint32, r io.Reader, name string) {
	if port == 0 {
		io.Copy(io.Discard, r)
		return
	}

	// Listen on the output port for host connection
	listener, err := vsock.Listen(port, nil)
	if err != nil {
		log.Printf("vsock listen %s port %d: %v", name, port, err)
		io.Copy(io.Discard, r)
		return
	}
	defer listener.Close()

	log.Printf("Listening for %s on port %d", name, port)
	conn, err := listener.Accept()
	if err != nil {
		log.Printf("vsock accept %s port %d: %v", name, port, err)
		io.Copy(io.Discard, r)
		return
	}
	defer conn.Close()

	log.Printf("Host connected to %s port %d", name, port)
	io.Copy(conn, r)
}

// relayPtyToVsock relays PTY I/O to vsock.
// Guest DIALS to host (host listens, guest connects - matches apple/containerization).
func (s *ProcessSupervisor) relayPtyToVsock(proc *ManagedProcess) {
	if proc.StdinPort == 0 || proc.StdoutPort == 0 {
		return
	}

	// Connect to host's listening ports
	var stdinConn, stdoutConn net.Conn
	var wg sync.WaitGroup
	var connErr error
	var connErrMu sync.Mutex

	wg.Add(2)

	go func() {
		defer wg.Done()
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

	go func() {
		defer wg.Done()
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

	wg.Wait()

	connErrMu.Lock()
	if connErr != nil {
		connErrMu.Unlock()
		if stdinConn != nil {
			stdinConn.Close()
		}
		if stdoutConn != nil {
			stdoutConn.Close()
		}
		log.Printf("PTY connection failed: %v", connErr)
		return
	}
	connErrMu.Unlock()

	log.Printf("PTY stdio connected, starting relay")

	// Relay stdin to PTY
	go func() {
		io.Copy(proc.pty, stdinConn)
		stdinConn.Close()
	}()

	// Relay PTY to stdout
	io.Copy(stdoutConn, proc.pty)
	stdoutConn.Close()
}

// Winsize matches the kernel's struct winsize for ioctl.
type Winsize struct {
	Rows   uint16
	Cols   uint16
	Xpixel uint16
	Ypixel uint16
}

// setWinsize sets the terminal window size.
func setWinsize(fd uintptr, ws *Winsize) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TIOCSWINSZ), uintptr(unsafe.Pointer(ws)))
	if errno != 0 {
		return errno
	}
	return nil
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
