//go:build linux

package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"sync"

	"github.com/mdlayher/vsock"
)

// VsockProxy manages a bidirectional relay between a vsock port and a
// unix domain socket.
type VsockProxy struct {
	id       string
	cancel   context.CancelFunc
	listener net.Listener
}

// VsockProxyManager tracks running proxies and supports stop-by-id.
type VsockProxyManager struct {
	mu      sync.Mutex
	proxies map[string]*VsockProxy
}

// NewVsockProxyManager creates a new proxy manager.
func NewVsockProxyManager() *VsockProxyManager {
	return &VsockProxyManager{
		proxies: make(map[string]*VsockProxy),
	}
}

// StartInto starts an INTO proxy: listen on a unix socket in the guest and
// relay each connection to a vsock port on the host.
func (m *VsockProxyManager) StartInto(id string, guestPath string, vsockPort uint32, perms uint32) error {
	m.mu.Lock()
	if _, exists := m.proxies[id]; exists {
		m.mu.Unlock()
		return fmt.Errorf("proxy %s already exists", id)
	}
	m.mu.Unlock()

	// Remove stale socket.
	os.Remove(guestPath)

	ul, err := net.Listen("unix", guestPath)
	if err != nil {
		return fmt.Errorf("listen unix %s: %w", guestPath, err)
	}

	if perms > 0 {
		if err := os.Chmod(guestPath, os.FileMode(perms)); err != nil {
			ul.Close()
			return fmt.Errorf("chmod %s: %w", guestPath, err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	proxy := &VsockProxy{id: id, cancel: cancel, listener: ul}

	m.mu.Lock()
	m.proxies[id] = proxy
	m.mu.Unlock()

	go m.acceptLoop(ctx, proxy, func(conn net.Conn) {
		defer conn.Close()
		remote, err := vsock.Dial(vsock.Host, vsockPort, nil)
		if err != nil {
			log.Printf("proxy %s: vsock dial port %d: %v", id, vsockPort, err)
			return
		}
		defer remote.Close()
		relay(conn, remote)
	})

	log.Printf("proxy %s: INTO unix=%s vsock=%d", id, guestPath, vsockPort)
	return nil
}

// StartOutOf starts an OUT_OF proxy: listen on a vsock port in the guest
// and relay each connection to a unix socket in the guest.
func (m *VsockProxyManager) StartOutOf(id string, guestPath string, vsockPort uint32) error {
	m.mu.Lock()
	if _, exists := m.proxies[id]; exists {
		m.mu.Unlock()
		return fmt.Errorf("proxy %s already exists", id)
	}
	m.mu.Unlock()

	vl, err := vsock.Listen(vsockPort, nil)
	if err != nil {
		return fmt.Errorf("listen vsock port %d: %w", vsockPort, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	proxy := &VsockProxy{id: id, cancel: cancel, listener: vl}

	m.mu.Lock()
	m.proxies[id] = proxy
	m.mu.Unlock()

	go m.acceptLoop(ctx, proxy, func(conn net.Conn) {
		defer conn.Close()
		remote, err := net.Dial("unix", guestPath)
		if err != nil {
			log.Printf("proxy %s: unix dial %s: %v", id, guestPath, err)
			return
		}
		defer remote.Close()
		relay(conn, remote)
	})

	log.Printf("proxy %s: OUT_OF vsock=%d unix=%s", id, vsockPort, guestPath)
	return nil
}

// Stop stops a running proxy by ID.
func (m *VsockProxyManager) Stop(id string) error {
	m.mu.Lock()
	proxy, ok := m.proxies[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("proxy %s not found", id)
	}
	delete(m.proxies, id)
	m.mu.Unlock()

	proxy.cancel()
	return proxy.listener.Close()
}

func (m *VsockProxyManager) acceptLoop(ctx context.Context, proxy *VsockProxy, handler func(net.Conn)) {
	for {
		conn, err := proxy.listener.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
				log.Printf("proxy %s: accept: %v", proxy.id, err)
				return
			}
		}
		go handler(conn)
	}
}

func relay(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	cp := func(dst, src net.Conn) {
		defer wg.Done()
		io.Copy(dst, src)
	}
	go cp(a, b)
	go cp(b, a)
	wg.Wait()
}
