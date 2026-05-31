package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/apple/x/vzkit"

	pb "github.com/tmc/vz-container/proto"
)

// AgentRelay relays host Unix socket connections to the guest agent vsock port.
type AgentRelay struct {
	Path string

	listener net.Listener
	once     sync.Once
}

// StartAgentRelay starts a Unix socket relay for the guest agent.
func StartAgentRelay(ctx context.Context, vm vz.VZVirtualMachine, queue *VMDispatchQueue, path string) (*AgentRelay, error) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("remove stale socket: %w", err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen unix socket: %w", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, fmt.Errorf("chmod unix socket: %w", err)
	}

	mgr, err := vzkit.NewVsockManager(vm)
	if err != nil {
		l.Close()
		os.Remove(path)
		return nil, fmt.Errorf("vsock manager: %w", err)
	}
	mgr.DispatchFunc = func(fn func()) {
		queue.Sync(fn)
	}

	relay := &AgentRelay{Path: path, listener: l}
	go relay.accept(ctx, mgr)
	return relay, nil
}

func (r *AgentRelay) accept(ctx context.Context, mgr *vzkit.VsockManager) {
	for {
		conn, err := r.listener.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
			default:
				logf("agent relay accept: %v", err)
			}
			return
		}
		go r.serve(conn, mgr)
	}
}

func (r *AgentRelay) serve(host net.Conn, mgr *vzkit.VsockManager) {
	guest, err := mgr.Connect(1024)
	if err != nil {
		host.Close()
		logf("agent relay connect: %v", err)
		return
	}
	relayConn(host, guest)
}

func relayConn(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		io.Copy(a, b)
		a.Close()
		b.Close()
	}()
	go func() {
		defer wg.Done()
		io.Copy(b, a)
		a.Close()
		b.Close()
	}()
	wg.Wait()
}

// Close closes the relay and removes its socket.
func (r *AgentRelay) Close() error {
	var err error
	r.once.Do(func() {
		if r.listener != nil {
			err = r.listener.Close()
		}
		if removeErr := os.Remove(r.Path); err == nil && removeErr != nil && !os.IsNotExist(removeErr) {
			err = removeErr
		}
	})
	return err
}

// ContainerControl handles VM-owner operations that cannot be done from a
// separate CLI process.
type ContainerControl struct {
	Path string

	listener    net.Listener
	vm          vz.VZVirtualMachine
	queue       *VMDispatchQueue
	agent       *AgentClient
	containerID string
	ociRuntime  string
	sysctls     map[string]string
	once        sync.Once
}

type execControlRequest struct {
	Op            string   `json:"op"`
	ContainerID   string   `json:"container_id"`
	Command       []string `json:"command,omitempty"`
	Env           []string `json:"env,omitempty"`
	TTY           bool     `json:"tty,omitempty"`
	Interactive   bool     `json:"interactive,omitempty"`
	Rows          uint16   `json:"rows,omitempty"`
	Cols          uint16   `json:"cols,omitempty"`
	Path          string   `json:"path,omitempty"`
	Mode          uint32   `json:"mode,omitempty"`
	CreateParents bool     `json:"create_parents,omitempty"`
	Archive       bool     `json:"archive,omitempty"`
}

type resizeFrame struct {
	Rows uint16 `json:"rows"`
	Cols uint16 `json:"cols"`
}

const (
	execFrameStdin byte = iota + 1
	execFrameStdout
	execFrameStderr
	execFrameResize
	execFrameExit
	execFrameError
	execFrameCloseStdin
	execFrameCopyInfo
)

func runExecControl(ctx context.Context, state *ContainerState, command, env []string, tty, interactive bool) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", state.ControlSocket)
	if err != nil {
		return fmt.Errorf("dial exec control socket: %w", err)
	}
	defer conn.Close()

	req := execControlRequest{
		Op:          "exec",
		ContainerID: state.ID,
		Command:     command,
		Env:         env,
		TTY:         tty,
		Interactive: interactive,
	}
	if tty {
		if size, err := GetTerminalSize(); err == nil {
			req.Rows = size.Rows
			req.Cols = size.Cols
		}
	}
	if err := json.NewEncoder(conn).Encode(&req); err != nil {
		return fmt.Errorf("send exec request: %w", err)
	}

	var rawTerm *RawTerminal
	if tty && IsTerminal() {
		rawTerm, err = NewRawTerminal()
		if err != nil {
			return fmt.Errorf("set raw terminal: %w", err)
		}
		defer rawTerm.Restore()
	}

	writer := &lockedExecFrameWriter{w: conn}
	stopResize := func() {}
	if tty {
		stopResize = WatchResize(func(size TerminalSize) {
			data, err := json.Marshal(resizeFrame{Rows: size.Rows, Cols: size.Cols})
			if err == nil {
				_ = writer.Write(execFrameResize, data)
			}
		})
	}
	defer stopResize()

	stdinDone := make(chan struct{})
	go func() {
		defer close(stdinDone)
		if interactive || tty {
			copyExecStdin(ctx, writer, os.Stdin)
		}
		_ = writer.Write(execFrameCloseStdin, nil)
	}()

	var exitCode int32
	for {
		typ, data, err := readExecFrame(conn)
		if err != nil {
			return fmt.Errorf("read exec frame: %w", err)
		}
		switch typ {
		case execFrameStdout:
			if _, err := os.Stdout.Write(data); err != nil {
				return fmt.Errorf("write stdout: %w", err)
			}
		case execFrameStderr:
			if _, err := os.Stderr.Write(data); err != nil {
				return fmt.Errorf("write stderr: %w", err)
			}
		case execFrameError:
			return fmt.Errorf("exec: %s", string(data))
		case execFrameExit:
			if len(data) != 4 {
				return fmt.Errorf("exec: invalid exit frame")
			}
			exitCode = int32(binary.BigEndian.Uint32(data))
			if exitCode != 0 {
				return fmt.Errorf("process exited with code %d", exitCode)
			}
			return nil
		}
	}
}

func copyExecStdin(ctx context.Context, writer *lockedExecFrameWriter, r io.Reader) {
	buf := make([]byte, 32*1024)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		n, err := r.Read(buf)
		if n > 0 {
			if writeErr := writer.Write(execFrameStdin, buf[:n]); writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// StartContainerControl starts a VM-owner control socket.
func StartContainerControl(ctx context.Context, vm vz.VZVirtualMachine, queue *VMDispatchQueue, agent *AgentClient, containerID, path, ociRuntime string, sysctls map[string]string) (*ContainerControl, error) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("remove stale socket: %w", err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen unix socket: %w", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, fmt.Errorf("chmod unix socket: %w", err)
	}

	c := &ContainerControl{
		Path:        path,
		listener:    l,
		vm:          vm,
		queue:       queue,
		agent:       agent,
		containerID: containerID,
		ociRuntime:  ociRuntime,
		sysctls:     sysctls,
	}
	go c.accept(ctx)
	return c, nil
}

func (c *ContainerControl) accept(ctx context.Context) {
	for {
		conn, err := c.listener.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
			default:
				logf("container control accept: %v", err)
			}
			return
		}
		go c.serve(ctx, conn)
	}
}

func (c *ContainerControl) serve(ctx context.Context, conn net.Conn) {
	defer conn.Close()

	br := bufio.NewReader(conn)
	line, err := br.ReadBytes('\n')
	if err != nil {
		writeExecFrame(conn, execFrameError, []byte(fmt.Sprintf("read request: %v", err)))
		return
	}
	var req execControlRequest
	if err := json.Unmarshal(line, &req); err != nil {
		writeExecFrame(conn, execFrameError, []byte(fmt.Sprintf("parse request: %v", err)))
		return
	}
	if req.ContainerID != c.containerID {
		writeExecFrame(conn, execFrameError, []byte("container id mismatch"))
		return
	}

	writer := &lockedExecFrameWriter{w: conn}
	switch req.Op {
	case "exec":
		if len(req.Command) == 0 {
			writeExecFrame(conn, execFrameError, []byte("empty command"))
			return
		}
		exitCode, err := c.exec(ctx, br, writer, &req)
		if err != nil {
			writer.Write(execFrameError, []byte(err.Error()))
			return
		}
		data := make([]byte, 4)
		binary.BigEndian.PutUint32(data, uint32(exitCode))
		writer.Write(execFrameExit, data)
	case "copy-in":
		if err := c.copyIn(ctx, br, &req); err != nil {
			writer.Write(execFrameError, []byte(err.Error()))
			return
		}
		writer.Write(execFrameExit, nil)
	case "copy-out":
		if err := c.copyOut(ctx, writer, &req); err != nil {
			writer.Write(execFrameError, []byte(err.Error()))
			return
		}
		writer.Write(execFrameExit, nil)
	default:
		writeExecFrame(conn, execFrameError, []byte("unknown control operation"))
		return
	}
}

func (c *ContainerControl) copyIn(ctx context.Context, r io.Reader, req *execControlRequest) error {
	if req.Path == "" {
		return fmt.Errorf("empty copy path")
	}
	return c.agent.CopyInWith(ctx, req.Path, CopyInOptions{
		Mode:          req.Mode,
		CreateParents: req.CreateParents,
		Archive:       req.Archive,
	}, r)
}

func (c *ContainerControl) copyOut(ctx context.Context, writer *lockedExecFrameWriter, req *execControlRequest) error {
	if req.Path == "" {
		return fmt.Errorf("empty copy path")
	}
	return c.agent.CopyOutTo(ctx, req.Path, func(info CopyOutInfo, r io.Reader) error {
		data, err := json.Marshal(info)
		if err != nil {
			return err
		}
		if err := writer.Write(execFrameCopyInfo, data); err != nil {
			return err
		}
		_, err = io.Copy(controlFrameWriter{writer: writer}, r)
		return err
	})
}

type controlFrameWriter struct {
	writer *lockedExecFrameWriter
}

func (w controlFrameWriter) Write(p []byte) (int, error) {
	if err := w.writer.Write(execFrameStdout, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *ContainerControl) exec(ctx context.Context, reader io.Reader, writer *lockedExecFrameWriter, req *execControlRequest) (int32, error) {
	processID := generateID()[:16]
	ports := AllocateStdioPorts()

	process := OCIProcess{
		Terminal: req.TTY,
		User:     OCIUser{UID: 0, GID: 0},
		Args:     req.Command,
		Env:      append(defaultEnv(), req.Env...),
		Cwd:      "/",
	}
	specBytes, err := execProcessConfig(c.containerID, process, c.ociRuntime, c.sysctls)
	if err != nil {
		return -1, err
	}

	stdinPort := ports.Stdin
	stdoutPort := ports.Stdout
	stderrPort := ports.Stderr
	createReq := &pb.CreateProcessRequest{
		Id:            processID,
		ContainerID:   &c.containerID,
		Stdin:         &stdinPort,
		Stdout:        &stdoutPort,
		Stderr:        &stderrPort,
		Configuration: specBytes,
	}
	if c.ociRuntime != "" {
		createReq.OciRuntimePath = &c.ociRuntime
	}
	if err := c.agent.CreateProcess(ctx, createReq); err != nil {
		return -1, fmt.Errorf("create process: %w", err)
	}
	defer c.agent.DeleteProcess(context.Background(), processID, c.containerID)

	socketDevices := c.vm.SocketDevices()
	if len(socketDevices) == 0 {
		return -1, fmt.Errorf("no socket devices on VM")
	}
	device := vz.VZVirtioSocketDeviceFromID(socketDevices[0].GetID())

	listeners, err := ListenStdioPorts(ctx, device, c.queue, ports)
	if err != nil {
		return -1, fmt.Errorf("listen stdio ports: %w", err)
	}
	defer listeners.Close()

	if req.TTY && req.Rows > 0 && req.Cols > 0 {
		_ = c.agent.SetWindowSize(ctx, processID, c.containerID, req.Rows, req.Cols)
	}

	if _, err := c.agent.StartProcess(ctx, processID, c.containerID); err != nil {
		return -1, fmt.Errorf("start process: %w", err)
	}

	var streams *StdioStreams
	if req.TTY {
		streams, err = listeners.AcceptPTY(ctx, 10*time.Second)
	} else {
		streams, err = listeners.AcceptAll(ctx, 10*time.Second)
	}
	if err != nil {
		return -1, fmt.Errorf("accept stdio connections: %w", err)
	}
	defer streams.Close()

	stdinDone := make(chan error, 1)
	go func() {
		stdinDone <- relayExecInput(ctx, c.agent, c.containerID, processID, reader, streams.Stdin)
	}()

	var outputWG sync.WaitGroup
	disconnect := make(chan error, 2)
	outputWG.Add(1)
	go func() {
		defer outputWG.Done()
		if err := copyExecOutput(writer, execFrameStdout, streams.Stdout); err != nil {
			disconnect <- err
		}
	}()
	if !req.TTY && streams.Stderr != nil {
		outputWG.Add(1)
		go func() {
			defer outputWG.Done()
			if err := copyExecOutput(writer, execFrameStderr, streams.Stderr); err != nil {
				disconnect <- err
			}
		}()
	}

	type waitResult struct {
		exitCode int32
		err      error
	}
	waitDone := make(chan waitResult, 1)
	go func() {
		exitCode, err := c.agent.WaitProcess(ctx, processID, c.containerID)
		waitDone <- waitResult{exitCode: exitCode, err: err}
	}()

	var exitCode int32
	stdinDoneCh := stdinDone
	for {
		select {
		case res := <-waitDone:
			if res.err != nil {
				return -1, fmt.Errorf("wait process: %w", res.err)
			}
			exitCode = res.exitCode
			goto processDone
		case err := <-stdinDoneCh:
			stdinDoneCh = nil
			if err != nil {
				_ = c.agent.KillProcess(context.Background(), processID, c.containerID, 9)
				<-waitDone
				return -1, fmt.Errorf("exec client disconnected: %w", err)
			}
		case err := <-disconnect:
			_ = c.agent.KillProcess(context.Background(), processID, c.containerID, 9)
			<-waitDone
			return -1, fmt.Errorf("exec client disconnected: %w", err)
		}
	}

processDone:
	outputDone := make(chan struct{})
	go func() {
		outputWG.Wait()
		close(outputDone)
	}()
	select {
	case <-outputDone:
	case <-time.After(2 * time.Second):
		streams.Close()
		<-outputDone
	}
	select {
	case <-stdinDone:
	default:
		if streams.Stdin != nil {
			streams.Stdin.Close()
		}
	}
	return exitCode, nil
}

// Close closes the control socket and removes it from disk.
func (c *ContainerControl) Close() error {
	var err error
	c.once.Do(func() {
		if c.listener != nil {
			err = c.listener.Close()
		}
		if removeErr := os.Remove(c.Path); err == nil && removeErr != nil && !os.IsNotExist(removeErr) {
			err = removeErr
		}
	})
	return err
}

type lockedExecFrameWriter struct {
	w  io.Writer
	mu sync.Mutex
}

func (w *lockedExecFrameWriter) Write(typ byte, data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return writeExecFrame(w.w, typ, data)
}

func relayExecInput(ctx context.Context, agent *AgentClient, containerID, processID string, r io.Reader, stdin io.WriteCloser) error {
	defer stdin.Close()
	for {
		typ, data, err := readExecFrame(r)
		if err != nil {
			return err
		}
		switch typ {
		case execFrameStdin:
			if len(data) > 0 {
				if _, err := stdin.Write(data); err != nil {
					return nil
				}
			}
		case execFrameCloseStdin:
			return nil
		case execFrameResize:
			var size resizeFrame
			if err := json.Unmarshal(data, &size); err == nil && size.Rows > 0 && size.Cols > 0 {
				_ = agent.SetWindowSize(ctx, processID, containerID, size.Rows, size.Cols)
			}
		}
	}
}

func copyExecOutput(w *lockedExecFrameWriter, typ byte, r io.Reader) error {
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if writeErr := w.Write(typ, buf[:n]); writeErr != nil {
				return writeErr
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func writeExecFrame(w io.Writer, typ byte, data []byte) error {
	var header [5]byte
	header[0] = typ
	binary.BigEndian.PutUint32(header[1:], uint32(len(data)))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	_, err := w.Write(data)
	return err
}

func readExecFrame(r io.Reader) (byte, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	size := binary.BigEndian.Uint32(header[1:])
	data := make([]byte, size)
	if size > 0 {
		if _, err := io.ReadFull(r, data); err != nil {
			return 0, nil, err
		}
	}
	return header[0], data, nil
}
