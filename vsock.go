package main

import (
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
)

// VsockConn wraps a vsock file descriptor as net.Conn.
// Used by the VsockListener for connections received via ObjC delegate callbacks.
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

func (c *VsockConn) Read(b []byte) (int, error)  { return c.file.Read(b) }
func (c *VsockConn) Write(b []byte) (int, error) { return c.file.Write(b) }

func (c *VsockConn) Close() error {
	if c.isClosed {
		return nil
	}
	c.isClosed = true
	if c.vzConn.ID != 0 {
		c.vzConn.Close()
	}
	return nil
}

func (c *VsockConn) LocalAddr() net.Addr                { return &vsockConnAddr{port: c.srcPort} }
func (c *VsockConn) RemoteAddr() net.Addr               { return &vsockConnAddr{port: c.dstPort} }
func (c *VsockConn) SetDeadline(t time.Time) error      { return c.file.SetDeadline(t) }
func (c *VsockConn) SetReadDeadline(t time.Time) error  { return c.file.SetReadDeadline(t) }
func (c *VsockConn) SetWriteDeadline(t time.Time) error { return c.file.SetWriteDeadline(t) }

type vsockConnAddr struct {
	port uint32
}

func (a *vsockConnAddr) Network() string { return "vsock" }
func (a *vsockConnAddr) String() string  { return fmt.Sprintf("vsock:%d", a.port) }

// VsockPort constants for container communication.
const (
	VsockPortControl = 1024 // Control messages (start, stop, exec)
	VsockPortStdio   = 1025 // Stdin/stdout/stderr multiplexing
	VsockPortLogs    = 1026 // Container logs
)

// VsockMessage types.
const (
	MsgTypeExec   = "exec"   // Execute command in container
	MsgTypeSignal = "signal" // Send signal to process
	MsgTypeResize = "resize" // Resize TTY
	MsgTypeExit   = "exit"   // Process exited
	MsgTypeStdin  = "stdin"  // Stdin data
	MsgTypeStdout = "stdout" // Stdout data
	MsgTypeStderr = "stderr" // Stderr data
)

// VsockMessage is the protocol message for host-guest communication.
type VsockMessage struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// ExecPayload for exec messages.
type ExecPayload struct {
	Command []string          `json:"command"`
	Env     []string          `json:"env,omitempty"`
	WorkDir string            `json:"workdir,omitempty"`
	TTY     bool              `json:"tty,omitempty"`
	Stdin   bool              `json:"stdin,omitempty"`
}

// SignalPayload for signal messages.
type SignalPayload struct {
	Signal int `json:"signal"`
	PID    int `json:"pid,omitempty"`
}

// ResizePayload for tty resize.
type ResizePayload struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// ExitPayload for process exit.
type ExitPayload struct {
	ExitCode int `json:"exit_code"`
	PID      int `json:"pid,omitempty"`
}

// VsockMsgConn wraps a vsock connection with JSON message framing.
// This is the older JSON-based protocol; prefer GRPC via agent.go for new code.
type VsockMsgConn struct {
	conn net.Conn
	mu   sync.Mutex
}

// NewVsockMsgConn creates a new vsock message connection wrapper.
func NewVsockMsgConn(conn net.Conn) *VsockMsgConn {
	return &VsockMsgConn{conn: conn}
}

// SendMessage sends a framed JSON message.
func (vc *VsockMsgConn) SendMessage(msg *VsockMessage) error {
	vc.mu.Lock()
	defer vc.mu.Unlock()

	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}

	// Write length prefix (4 bytes, big endian)
	lenBuf := make([]byte, 4)
	binary.BigEndian.PutUint32(lenBuf, uint32(len(data)))

	if _, err := vc.conn.Write(lenBuf); err != nil {
		return err
	}
	if _, err := vc.conn.Write(data); err != nil {
		return err
	}

	return nil
}

// RecvMessage receives a framed JSON message.
func (vc *VsockMsgConn) RecvMessage() (*VsockMessage, error) {
	// Read length prefix
	lenBuf := make([]byte, 4)
	if _, err := io.ReadFull(vc.conn, lenBuf); err != nil {
		return nil, err
	}

	msgLen := binary.BigEndian.Uint32(lenBuf)
	if msgLen > 1024*1024 { // 1MB max
		return nil, fmt.Errorf("message too large: %d", msgLen)
	}

	// Read message data
	data := make([]byte, msgLen)
	if _, err := io.ReadFull(vc.conn, data); err != nil {
		return nil, err
	}

	var msg VsockMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		return nil, err
	}

	return &msg, nil
}

// Close closes the underlying connection.
func (vc *VsockMsgConn) Close() error {
	return vc.conn.Close()
}

// VsockServer handles vsock connections from the guest.
type VsockServer struct {
	port     uint32
	listener net.Listener
	handlers map[string]MessageHandler
	mu       sync.RWMutex
}

// MessageHandler handles a vsock message.
type MessageHandler func(conn *VsockConn, msg *VsockMessage) error

// NewVsockServer creates a new vsock server.
// Note: In practice, VZ vsock is exposed differently - this is a placeholder
// that will be implemented using VZVirtioSocketDevice APIs.
func NewVsockServer(port uint32) *VsockServer {
	return &VsockServer{
		port:     port,
		handlers: make(map[string]MessageHandler),
	}
}

// Handle registers a handler for a message type.
func (s *VsockServer) Handle(msgType string, handler MessageHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[msgType] = handler
}

// Serve starts serving connections.
func (s *VsockServer) Serve(ctx context.Context) error {
	// TODO: Implement using VZVirtioSocketDevice.connectToPort:completionHandler:
	// The VZ framework provides vsock via:
	// 1. Configure VZVirtioSocketDeviceConfiguration on VM
	// 2. After VM starts, get socket device from vm.socketDevices
	// 3. Use connectToPort:completionHandler: to establish connections

	// For now, return placeholder error
	return fmt.Errorf("vsock server not yet implemented - requires VZ socket device integration")
}

// Close closes the server.
func (s *VsockServer) Close() error {
	if s.listener != nil {
		return s.listener.Close()
	}
	return nil
}

// VsockClient connects to a vsock port in the guest (JSON protocol).
// For GRPC-based communication, use AgentClient from agent.go instead.
type VsockClient struct {
	cid  uint32 // Guest CID (context ID)
	port uint32
	conn *VsockMsgConn
}

// NewVsockClient creates a client for connecting to guest vsock.
func NewVsockClient(cid, port uint32) *VsockClient {
	return &VsockClient{
		cid:  cid,
		port: port,
	}
}

// Connect establishes a connection to the guest.
func (c *VsockClient) Connect(ctx context.Context) error {
	// TODO: Implement using VZVirtioSocketDevice.connectToPort:completionHandler:
	// This requires:
	// 1. Access to the VM's socket device
	// 2. Call connectToPort with the port number
	// 3. Handle the VZVirtioSocketConnection in the completion handler
	// 4. Wrap the file handles for Go net.Conn

	return fmt.Errorf("vsock client not yet implemented - requires VZ socket device integration")
}

// SendMessage sends a message to the guest.
func (c *VsockClient) SendMessage(msg *VsockMessage) error {
	if c.conn == nil {
		return fmt.Errorf("not connected")
	}
	return c.conn.SendMessage(msg)
}

// RecvMessage receives a message from the guest.
func (c *VsockClient) RecvMessage() (*VsockMessage, error) {
	if c.conn == nil {
		return nil, fmt.Errorf("not connected")
	}
	return c.conn.RecvMessage()
}

// Close closes the client connection.
func (c *VsockClient) Close() error {
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

// Exec sends an exec request to the guest and returns stdio streams.
func (c *VsockClient) Exec(ctx context.Context, cmd []string, env []string, tty bool) (*ExecSession, error) {
	payload, _ := json.Marshal(&ExecPayload{
		Command: cmd,
		Env:     env,
		TTY:     tty,
		Stdin:   true,
	})

	if err := c.SendMessage(&VsockMessage{
		Type:    MsgTypeExec,
		Payload: payload,
	}); err != nil {
		return nil, fmt.Errorf("send exec: %w", err)
	}

	return &ExecSession{client: c}, nil
}

// ExecSession represents an active exec session.
type ExecSession struct {
	client   *VsockClient
	ExitCode int
}

// Wait waits for the exec session to complete.
func (s *ExecSession) Wait(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			msg, err := s.client.RecvMessage()
			if err != nil {
				return err
			}
			if msg.Type == MsgTypeExit {
				var exit ExitPayload
				json.Unmarshal(msg.Payload, &exit)
				s.ExitCode = exit.ExitCode
				return nil
			}
			// Handle other message types (stdout, stderr)
		}
	}
}
