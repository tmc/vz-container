package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tmc/apple/x/vzkit"
)

// StartPortForwarding starts port forwarding for the container. Port
// forwarding bridges host ports to the guest over the shared NAT network; the
// dedicated-address modes give the container its own reachable IP and reject
// -p at config time, so reaching here in any other mode is a bug.
func StartPortForwarding(ctx context.Context, agent *AgentClient, ports []string, mode vzkit.NetworkMode) error {
	if len(ports) == 0 {
		return nil
	}
	if mode != vzkit.NetworkModeNAT {
		return fmt.Errorf("port forwarding requires nat networking, not %q", mode)
	}

	// 1. Get Guest IP
	guestIP, err := getGuestIP(ctx, agent)
	if err != nil {
		return fmt.Errorf("get guest IP: %w", err)
	}
	logf("Container IP: %s", guestIP)

	// 2. Start forwarders
	for _, p := range ports {
		mapping, err := parsePortMapping(p)
		if err != nil {
			return err
		}
		go forwardPort(ctx, mapping.HostPort, guestIP, mapping.ContainerPort)
	}

	return nil
}

type portMapping struct {
	HostPort      string
	ContainerPort string
}

func parsePortMapping(s string) (portMapping, error) {
	host, container, ok := strings.Cut(s, ":")
	if !ok || host == "" || container == "" {
		return portMapping{}, fmt.Errorf("invalid port mapping %q (expected host:container)", s)
	}
	if err := validateTCPPort(host); err != nil {
		return portMapping{}, fmt.Errorf("invalid host port %q: %w", host, err)
	}
	if err := validateTCPPort(container); err != nil {
		return portMapping{}, fmt.Errorf("invalid container port %q: %w", container, err)
	}
	return portMapping{HostPort: host, ContainerPort: container}, nil
}

func validateTCPPort(s string) error {
	port, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	if port <= 0 || port > 65535 {
		return fmt.Errorf("out of range")
	}
	return nil
}

// getGuestIP retrieves the guest's primary IPv4 address, retrying because the
// guest's DHCP lease may not be in place the instant the agent is reachable.
func getGuestIP(ctx context.Context, agent *AgentClient) (string, error) {
	const attempts = 5
	const delay = 500 * time.Millisecond
	var lastErr error
	for i := 0; i < attempts; i++ {
		ip, err := guestIPOnce(ctx, agent)
		if err == nil {
			return ip, nil
		}
		lastErr = err
		if i < attempts-1 {
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
	}
	return "", fmt.Errorf("no guest IPv4 address after %d attempts: %w", attempts, lastErr)
}

func guestIPOnce(ctx context.Context, agent *AgentClient) (string, error) {
	resp, err := agent.GetNetworkInterfaces(ctx)
	if err != nil {
		return "", err
	}
	for _, iface := range resp.Interfaces {
		if iface.Name == "lo" {
			continue
		}
		for _, addr := range iface.Addresses {
			// addr is CIDR (e.g. 192.168.64.2/24).
			ipStr := addr
			if ip, _, err := net.ParseCIDR(addr); err == nil {
				ipStr = ip.String()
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
