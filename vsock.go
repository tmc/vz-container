package main

import (
	"encoding/json"

	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/apple/x/vzkit"
)

// VsockConn wraps a Virtio socket connection as a net.Conn.
type VsockConn = vzkit.VsockConn

// VsockListener accepts guest-initiated Virtio socket connections.
type VsockListener = vzkit.VsockListener

// NewVsockListener creates a listener on the given port.
func NewVsockListener(device vz.VZVirtioSocketDevice, port uint32, queue *VMDispatchQueue) (*VsockListener, error) {
	return vzkit.NewVsockListener(device, port, queue.Sync)
}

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
	Command []string `json:"command"`
	Env     []string `json:"env,omitempty"`
	WorkDir string   `json:"workdir,omitempty"`
	TTY     bool     `json:"tty,omitempty"`
	Stdin   bool     `json:"stdin,omitempty"`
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
