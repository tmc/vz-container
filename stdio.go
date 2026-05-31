//go:build darwin

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	vz "github.com/tmc/apple/virtualization"
)

// StdioPorts holds allocated vsock ports for process stdio.
type StdioPorts struct {
	Stdin  uint32
	Stdout uint32
	Stderr uint32
}

// Port allocator for stdio vsock ports.
// Starts at 0x10000001 to avoid collision with GRPC port (1024).
var nextStdioPort uint32 = 0x10000001

// AllocateVsockPort allocates one host vsock port.
func AllocateVsockPort() uint32 {
	return atomic.AddUint32(&nextStdioPort, 1) - 1
}

// AllocateStdioPorts allocates three consecutive ports for stdin/stdout/stderr.
func AllocateStdioPorts() StdioPorts {
	base := atomic.AddUint32(&nextStdioPort, 3) - 3
	return StdioPorts{
		Stdin:  base,
		Stdout: base + 1,
		Stderr: base + 2,
	}
}

// StdioStreams holds connected stdio streams for a process.
type StdioStreams struct {
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Stderr io.ReadCloser
	conns  []*VsockConn
}

// Close closes all stdio streams.
func (s *StdioStreams) Close() error {
	for _, c := range s.conns {
		if c != nil {
			c.Close()
		}
	}
	return nil
}

// ListenStdioPorts creates listeners for stdio ports on the host.
// Guest will connect to these ports during StartProcess.
// Returns listeners for stdin, stdout, and stderr.
func ListenStdioPorts(ctx context.Context, device vz.VZVirtioSocketDevice, queue *VMDispatchQueue, ports StdioPorts) (*StdioListeners, error) {
	listeners := &StdioListeners{
		device: device,
		queue:  queue,
	}

	var err error

	// Create listeners for all three ports
	listeners.Stdin, err = NewVsockListener(device, ports.Stdin, queue)
	if err != nil {
		return nil, fmt.Errorf("listen stdin port %d: %w", ports.Stdin, err)
	}

	listeners.Stdout, err = NewVsockListener(device, ports.Stdout, queue)
	if err != nil {
		listeners.Stdin.Close()
		return nil, fmt.Errorf("listen stdout port %d: %w", ports.Stdout, err)
	}

	listeners.Stderr, err = NewVsockListener(device, ports.Stderr, queue)
	if err != nil {
		listeners.Stdin.Close()
		listeners.Stdout.Close()
		return nil, fmt.Errorf("listen stderr port %d: %w", ports.Stderr, err)
	}

	return listeners, nil
}

// StdioListeners holds vsock listeners for process stdio.
type StdioListeners struct {
	Stdin  *VsockListener
	Stdout *VsockListener
	Stderr *VsockListener
	device vz.VZVirtioSocketDevice
	queue  *VMDispatchQueue
}

// Close closes all listeners.
func (l *StdioListeners) Close() {
	if l.Stdin != nil {
		l.Stdin.Close()
	}
	if l.Stdout != nil {
		l.Stdout.Close()
	}
	if l.Stderr != nil {
		l.Stderr.Close()
	}
}

// AcceptAll waits for connections on all listeners with timeout.
func (l *StdioListeners) AcceptAll(ctx context.Context, timeout time.Duration) (*StdioStreams, error) {
	streams := &StdioStreams{
		conns: make([]*VsockConn, 0, 3),
	}

	type acceptResult struct {
		conn *VsockConn
		name string
		err  error
	}

	results := make(chan acceptResult, 3)
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Accept connections in parallel
	go func() {
		conn, err := l.Stdin.Accept()
		results <- acceptResult{conn: conn, name: "stdin", err: err}
	}()
	go func() {
		conn, err := l.Stdout.Accept()
		results <- acceptResult{conn: conn, name: "stdout", err: err}
	}()
	go func() {
		conn, err := l.Stderr.Accept()
		results <- acceptResult{conn: conn, name: "stderr", err: err}
	}()

	// Collect results with timeout
	for i := 0; i < 3; i++ {
		select {
		case r := <-results:
			if r.err != nil {
				streams.Close()
				return nil, fmt.Errorf("accept %s: %w", r.name, r.err)
			}
			streams.conns = append(streams.conns, r.conn)
			switch r.name {
			case "stdin":
				streams.Stdin = r.conn
			case "stdout":
				streams.Stdout = r.conn
			case "stderr":
				streams.Stderr = r.conn
			}
		case <-timeoutCtx.Done():
			streams.Close()
			return nil, fmt.Errorf("timeout waiting for stdio connections")
		}
	}

	return streams, nil
}

// AcceptPTY waits for stdin/stdout connections only (stderr goes through PTY).
func (l *StdioListeners) AcceptPTY(ctx context.Context, timeout time.Duration) (*StdioStreams, error) {
	streams := &StdioStreams{
		conns: make([]*VsockConn, 0, 2),
	}

	type acceptResult struct {
		conn *VsockConn
		name string
		err  error
	}

	results := make(chan acceptResult, 2)
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Accept connections in parallel (only stdin/stdout for PTY)
	go func() {
		conn, err := l.Stdin.Accept()
		results <- acceptResult{conn: conn, name: "stdin", err: err}
	}()
	go func() {
		conn, err := l.Stdout.Accept()
		results <- acceptResult{conn: conn, name: "stdout", err: err}
	}()

	// Collect results with timeout (only 2 for PTY mode)
	for i := 0; i < 2; i++ {
		select {
		case r := <-results:
			if r.err != nil {
				streams.Close()
				return nil, fmt.Errorf("accept %s: %w", r.name, r.err)
			}
			streams.conns = append(streams.conns, r.conn)
			switch r.name {
			case "stdin":
				streams.Stdin = r.conn
			case "stdout":
				streams.Stdout = r.conn
			}
		case <-timeoutCtx.Done():
			streams.Close()
			return nil, fmt.Errorf("timeout waiting for PTY stdio connections")
		}
	}

	return streams, nil
}

// RelayStdio relays data between host stdio and the vsock streams.
// This function blocks until stdout and stderr are closed.
func RelayStdio(ctx context.Context, streams *StdioStreams, stdin io.Reader, stdout, stderr io.Writer) error {
	var wg sync.WaitGroup
	errCh := make(chan error, 3)

	// Relay stdin (host -> guest)
	if stdin != nil && streams.Stdin != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer logf("stdin relay: finished")
			n, err := io.Copy(streams.Stdin, stdin)
			logf("stdin relay: copied %d bytes, err=%v", n, err)
			streams.Stdin.Close()
		}()
	}

	// Relay stdout (guest -> host)
	if stdout != nil && streams.Stdout != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer logf("stdout relay: finished")
			n, err := io.Copy(stdout, streams.Stdout)
			logf("stdout relay: copied %d bytes, err=%v", n, err)
			if err != nil {
				errCh <- fmt.Errorf("stdout relay: %w", err)
			}
		}()
	}

	// Relay stderr (guest -> host)
	if stderr != nil && streams.Stderr != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer logf("stderr relay: finished")
			n, err := io.Copy(stderr, streams.Stderr)
			logf("stderr relay: copied %d bytes, err=%v", n, err)
			if err != nil {
				errCh <- fmt.Errorf("stderr relay: %w", err)
			}
		}()
	}

	// Wait for output relays to complete
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-errCh:
		return err
	case <-done:
		return nil
	}
}

// ExecWithStdio executes a command in the container with stdio streaming.
// Flow (matches apple/containerization):
// 1. Host starts listening on ports BEFORE CreateProcess
// 2. CreateProcess tells guest the ports
// 3. StartProcess - guest connects to host's listeners, then starts process
// 4. Relay stdio until process exits
func ExecWithStdio(ctx context.Context, agent *AgentClient, device vz.VZVirtioSocketDevice, queue *VMDispatchQueue, containerID, processID string, ports StdioPorts) error {
	return ExecWithStdioTTY(ctx, agent, device, queue, containerID, processID, ports, false)
}

// ExecWithStdioTTY executes a command with optional TTY mode.
// In TTY mode, only stdin/stdout are used (stderr goes through PTY).
func ExecWithStdioTTY(ctx context.Context, agent *AgentClient, device vz.VZVirtioSocketDevice, queue *VMDispatchQueue, containerID, processID string, ports StdioPorts, tty bool) error {
	// For TTY mode, put terminal in raw mode
	var rawTerm *RawTerminal
	if tty && IsTerminal() {
		var err error
		rawTerm, err = NewRawTerminal()
		if err != nil {
			return fmt.Errorf("set raw terminal: %w", err)
		}
		defer rawTerm.Restore()

		// Set initial terminal size
		if size, err := GetTerminalSize(); err == nil {
			agent.SetWindowSize(ctx, processID, containerID, size.Rows, size.Cols)
		}

		// Watch for resize signals
		stopResize := WatchResize(func(size TerminalSize) {
			agent.SetWindowSize(ctx, processID, containerID, size.Rows, size.Cols)
		})
		defer stopResize()
	}

	// Start listening on ports FIRST
	logf("Starting stdio listeners (stdin=%d, stdout=%d, stderr=%d, tty=%v)", ports.Stdin, ports.Stdout, ports.Stderr, tty)
	listeners, err := ListenStdioPorts(ctx, device, queue, ports)
	if err != nil {
		return fmt.Errorf("listen stdio ports: %w", err)
	}
	defer listeners.Close()

	logf("Listening on stdio ports")

	// Start the process (guest will connect to our listeners)
	pid, err := agent.StartProcess(ctx, processID, containerID)
	if err != nil {
		return fmt.Errorf("start process: %w", err)
	}
	logf("Process started with PID %d, waiting for stdio connections...", pid)

	// Accept connections from guest (with timeout)
	var streams *StdioStreams
	if tty {
		// PTY mode: only stdin/stdout (stderr goes through PTY)
		streams, err = listeners.AcceptPTY(ctx, 10*time.Second)
	} else {
		// Non-TTY mode: all three streams
		streams, err = listeners.AcceptAll(ctx, 10*time.Second)
	}
	if err != nil {
		return fmt.Errorf("accept stdio connections: %w", err)
	}
	defer streams.Close()

	logf("Stdio connections accepted, starting relay")

	// Start stdio relay in background
	relayCtx, cancelRelay := context.WithCancel(ctx)
	defer cancelRelay()

	relayDone := make(chan error, 1)
	go func() {
		if tty {
			// In TTY mode, stderr goes through PTY (same as stdout)
			relayDone <- RelayStdio(relayCtx, streams, os.Stdin, os.Stdout, nil)
		} else {
			relayDone <- RelayStdio(relayCtx, streams, os.Stdin, os.Stdout, os.Stderr)
		}
	}()

	// Wait for the process to exit
	logf("Waiting for process to exit...")
	exitCode, err := agent.WaitProcess(ctx, processID, containerID)
	if err != nil {
		return fmt.Errorf("wait process: %w", err)
	}

	// Wait for relay to complete (output may still be draining)
	// Give it a short time to finish draining
	select {
	case <-relayDone:
		// Relay finished naturally
	case <-time.After(2 * time.Second):
		// Timeout - cancel and continue
		cancelRelay()
		<-relayDone
	}

	logf("Process exited with code %d", exitCode)

	if exitCode != 0 {
		return fmt.Errorf("process exited with code %d", exitCode)
	}
	return nil
}
