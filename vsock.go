package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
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
