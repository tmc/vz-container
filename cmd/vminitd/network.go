//go:build linux

package main

import (
	"fmt"
	"log"
	"net"
	"os"

	"github.com/tmc/vz-container/internal/netlink"
)

// NetworkConfig holds network configuration for a container.
type NetworkConfig struct {
	InterfaceName string
	IPAddress     string
	Gateway       string
	Nameservers   []string
	MTU           int
}

// ConfigureNetwork sets up network for the container using native netlink.
func ConfigureNetwork(cfg *NetworkConfig) error {
	if cfg.InterfaceName == "" {
		cfg.InterfaceName = "eth0"
	}

	nl, err := netlink.Open()
	if err != nil {
		return fmt.Errorf("open netlink: %w", err)
	}
	defer nl.Close()

	// Bring up loopback
	if err := nl.LinkSetUp("lo"); err != nil {
		log.Printf("warning: bring up lo: %v", err)
	}

	// Bring up the interface
	if err := nl.LinkSetUp(cfg.InterfaceName); err != nil {
		return fmt.Errorf("bring up %s: %w", cfg.InterfaceName, err)
	}

	// Set MTU if specified
	if cfg.MTU > 0 {
		if err := nl.LinkSetMTU(cfg.InterfaceName, uint32(cfg.MTU)); err != nil {
			return fmt.Errorf("set mtu: %w", err)
		}
	}

	// Add IP address if specified
	if cfg.IPAddress != "" {
		if err := nl.AddrAdd(cfg.InterfaceName, cfg.IPAddress); err != nil {
			return fmt.Errorf("add ip: %w", err)
		}
	}

	// Add default route if gateway specified
	if cfg.Gateway != "" {
		if err := nl.RouteAddDefault(cfg.InterfaceName, cfg.Gateway); err != nil {
			return fmt.Errorf("add route: %w", err)
		}
	}

	// Configure DNS
	if len(cfg.Nameservers) > 0 {
		if err := configureDNS(cfg.Nameservers); err != nil {
			return fmt.Errorf("configure dns: %w", err)
		}
	}

	return nil
}

// configureDNS writes /etc/resolv.conf.
func configureDNS(nameservers []string) error {
	content := ""
	for _, ns := range nameservers {
		content += fmt.Sprintf("nameserver %s\n", ns)
	}

	if err := os.MkdirAll("/etc", 0755); err != nil {
		return err
	}

	return os.WriteFile("/etc/resolv.conf", []byte(content), 0644)
}

// LinkSetUp brings a network interface up.
func LinkSetUp(name string) error {
	return LinkSet(name, true, nil)
}

// LinkSet applies link state and optional MTU to a network interface.
func LinkSet(name string, up bool, mtu *uint32) error {
	nl, err := netlink.Open()
	if err != nil {
		return err
	}
	defer nl.Close()
	return nl.LinkSet(name, up, mtu)
}

// LinkSetMTU sets the MTU of a network interface.
func LinkSetMTU(name string, mtu int) error {
	nl, err := netlink.Open()
	if err != nil {
		return err
	}
	defer nl.Close()
	return nl.LinkSetMTU(name, uint32(mtu))
}

// AddrAdd adds an IP address to an interface.
func AddrAdd(name, address string) error {
	nl, err := netlink.Open()
	if err != nil {
		return err
	}
	defer nl.Close()
	return nl.AddrAdd(name, address)
}

// RouteAddDefault adds a default route.
func RouteAddDefault(name, gateway string) error {
	nl, err := netlink.Open()
	if err != nil {
		return err
	}
	defer nl.Close()
	return nl.RouteAddDefault(name, gateway)
}

// RouteAddLink adds a link-scoped route.
func RouteAddLink(name, dst, src string) error {
	nl, err := netlink.Open()
	if err != nil {
		return err
	}
	defer nl.Close()
	return nl.RouteAddLink(name, dst, src)
}

// GetInterfaceAddresses returns IP addresses for an interface.
func GetInterfaceAddresses(name string) ([]string, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}

	addrs, err := iface.Addrs()
	if err != nil {
		return nil, err
	}

	var result []string
	for _, addr := range addrs {
		result = append(result, addr.String())
	}
	return result, nil
}
