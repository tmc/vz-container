package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// StartPortForwarding starts port forwarding for the container.
func StartPortForwarding(ctx context.Context, agent *AgentClient, ports []string) error {
	if len(ports) == 0 {
		return nil
	}

	// 1. Get Guest IP
	guestIP, err := getGuestIP(ctx, agent)
	if err != nil {
		return fmt.Errorf("get guest IP: %w", err)
	}
	logf("Container IP: %s", guestIP)

	// 2. Start forwarders
	for _, p := range ports {
		// Format: host:container
		parts := strings.Split(p, ":")
		if len(parts) != 2 {
			logf("Invalid port mapping: %s", p)
			continue
		}
		hostPort := parts[0]
		containerPort := parts[1]

		go forwardPort(ctx, hostPort, guestIP, containerPort)
	}

	return nil
}

// getGuestIP retrieves the guest's primary IPv4 address.
func getGuestIP(ctx context.Context, agent *AgentClient) (string, error) {
	resp, err := agent.GetNetworkInterfaces(ctx)
	if err != nil {
		return "", err
	}

	for _, iface := range resp.Interfaces {
		// Skip loopback
		if iface.Name == "lo" {
			continue
		}
		for _, addr := range iface.Addresses {
			// addr is CIDR (e.g. 192.168.64.2/24)
			ipStr := addr // parse CIDR
			if idx := strings.Index(addr, "/"); idx != -1 {
				ipStr = addr[:idx]
			}

			ip := net.ParseIP(ipStr)
			if ip != nil && ip.To4() != nil {
				return ip.String(), nil
			}
		}
	}
	return "", fmt.Errorf("no IPv4 address found")
}

// forwardPort proxies TCP connections from host:port to guest:port.
func forwardPort(ctx context.Context, hostPort, guestIP, guestPort string) {
	listener, err := net.Listen("tcp", ":"+hostPort)
	if err != nil {
		logf("Failed to listen on port %s: %v", hostPort, err)
		return
	}
	defer listener.Close()

	logf("Forwarding :%s -> %s:%s", hostPort, guestIP, guestPort)

	go func() {
		<-ctx.Done()
		listener.Close()
	}()

	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			logf("Accept error: %v", err)
			continue
		}

		go handleProxy(conn, guestIP+":"+guestPort)
	}
}

func handleProxy(local net.Conn, remoteAddr string) {
	defer local.Close()

	remote, err := net.DialTimeout("tcp", remoteAddr, 5*time.Second)
	if err != nil {
		logf("Dial %s failed: %v", remoteAddr, err)
		return
	}
	defer remote.Close()

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		io.Copy(remote, local)
		if tc, ok := remote.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
	}()

	go func() {
		defer wg.Done()
		io.Copy(local, remote)
		if tc, ok := local.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
	}()

	wg.Wait()
}
