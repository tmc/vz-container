//go:build darwin

package main

import (
	"sync"
	"sync/atomic"

	"github.com/tmc/appledocs/generated/objc"
	vz "github.com/tmc/appledocs/generated/virtualization"
)

// VsockListener wraps VZVirtioSocketListener with Go-friendly connection handling.
// When the guest connects, connections are sent to the Connections channel.
type VsockListener struct {
	Port        uint32
	Connections chan *VsockConn
	listener    vz.VZVirtioSocketListener
	delegate    objc.ID
	closed      atomic.Bool
}

// Global registry for active listeners (delegate callbacks need to find the Go object)
var (
	listenerRegistry      = make(map[uintptr]*VsockListener)
	listenerRegistryMu    sync.RWMutex
	listenerDelegateClass objc.Class
	listenerDelegateOnce  sync.Once
)

// getListenerDelegateClass creates the ObjC delegate class once.
func getListenerDelegateClass() objc.Class {
	listenerDelegateOnce.Do(func() {
		nsObjectClass := objc.GetClass("NSObject")

		// Get the VZVirtioSocketListenerDelegate protocol
		protocol := objc.GetProtocol("VZVirtioSocketListenerDelegate")

		var protocols []*objc.Protocol
		if protocol != nil {
			protocols = []*objc.Protocol{protocol}
		}

		// Define the delegate method
		methods := []objc.MethodDef{
			{
				Cmd: objc.Sel("listener:shouldAcceptNewConnection:fromSocketDevice:"),
				Fn:  listenerShouldAcceptNewConnection,
			},
		}

		var err error
		listenerDelegateClass, err = objc.RegisterClass(
			"VZContainerSocketListenerDelegate",
			nsObjectClass,
			protocols,
			nil, // no ivars
			methods,
		)
		if err != nil {
			logf("Failed to register delegate class: %v", err)
		}
	})
	return listenerDelegateClass
}

// listenerShouldAcceptNewConnection is the ObjC callback for incoming connections.
// Signature: - (BOOL)listener:(VZVirtioSocketListener *)listener
//
//	shouldAcceptNewConnection:(VZVirtioSocketConnection *)connection
//	fromSocketDevice:(VZVirtioSocketDevice *)socketDevice
func listenerShouldAcceptNewConnection(self objc.ID, _cmd objc.SEL, listener, connection, socketDevice objc.ID) bool {
	// Find the Go listener from the delegate's pointer
	listenerRegistryMu.RLock()
	goListener, ok := listenerRegistry[uintptr(self)]
	listenerRegistryMu.RUnlock()

	if !ok || goListener.closed.Load() {
		logf("Rejecting connection: listener not found or closed")
		return false
	}

	// Wrap the connection
	conn := vz.VZVirtioSocketConnectionFrom(connection)

	// Get file descriptor from connection
	fd := conn.FileDescriptor()
	if fd < 0 {
		logf("Rejecting connection: invalid file descriptor")
		return false
	}

	// Retain the connection so it's not released
	objc.Send[objc.ID](connection, objc.Sel("retain"))

	// Create VsockConn and send to channel
	vsockConn := NewVsockConn(int(fd), 0, goListener.Port, conn)

	// Non-blocking send to channel
	select {
	case goListener.Connections <- vsockConn:
		logf("Accepted connection on port %d (fd=%d)", goListener.Port, fd)
		return true
	default:
		logf("Rejecting connection: channel full")
		objc.Send[objc.ID](connection, objc.Sel("release"))
		return false
	}
}

// NewVsockListener creates a listener on the given port.
// Must be called on the main dispatch queue.
func NewVsockListener(device vz.VZVirtioSocketDevice, port uint32, queue *VMDispatchQueue) (*VsockListener, error) {
	listener := &VsockListener{
		Port:        port,
		Connections: make(chan *VsockConn, 1),
	}

	// Create the ObjC listener and delegate
	var setupErr error
	queue.Sync(func() {
		// Get/create delegate class
		delegateClass := getListenerDelegateClass()
		if delegateClass == 0 {
			setupErr = &VsockError{msg: "failed to get delegate class"}
			return
		}

		// Create delegate instance
		delegateID := objc.Send[objc.ID](objc.ID(delegateClass), objc.Sel("alloc"))
		delegateID = objc.Send[objc.ID](delegateID, objc.Sel("init"))
		listener.delegate = delegateID

		// Register in global registry so callback can find us
		listenerRegistryMu.Lock()
		listenerRegistry[uintptr(delegateID)] = listener
		listenerRegistryMu.Unlock()

		// Create VZVirtioSocketListener
		vzListener := vz.NewVZVirtioSocketListener()

		// Set delegate on listener
		objc.Send[objc.ID](vzListener.ID, objc.Sel("setDelegate:"), delegateID)
		listener.listener = vzListener

		// Register listener with device for the port
		device.SetSocketListenerForPort(&vzListener, port)

		logf("Listening on vsock port %d", port)
	})

	if setupErr != nil {
		return nil, setupErr
	}

	return listener, nil
}

// Accept waits for and returns the next connection.
func (l *VsockListener) Accept() (*VsockConn, error) {
	conn, ok := <-l.Connections
	if !ok {
		return nil, &VsockError{msg: "listener closed"}
	}
	return conn, nil
}

// Close closes the listener and removes it from the device.
func (l *VsockListener) Close(device vz.VZVirtioSocketDevice, queue *VMDispatchQueue) {
	if l.closed.Swap(true) {
		return // Already closed
	}

	queue.Sync(func() {
		// Remove listener from device
		device.RemoveSocketListenerForPort(l.Port)

		// Clean up registry
		listenerRegistryMu.Lock()
		delete(listenerRegistry, uintptr(l.delegate))
		listenerRegistryMu.Unlock()

		// Release delegate
		if l.delegate != 0 {
			objc.Send[objc.ID](l.delegate, objc.Sel("release"))
		}
	})

	close(l.Connections)
}

// VsockError represents a vsock error.
type VsockError struct {
	msg string
}

func (e *VsockError) Error() string {
	return e.msg
}
