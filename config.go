package main

import (
	"fmt"

	"github.com/tmc/apple/x/vzkit"
)

// ContainerConfig is the validated runtime configuration for a container.
type ContainerConfig struct {
	Image       string
	Command     []string
	Ports       []string
	Volumes     []string
	Env         []string
	DNS         []string
	AddHosts    []string
	Sysctls     map[string]string
	Memory      uint64
	CPUs        uint
	Name        string
	Hostname    string
	Network     vzkit.NetworkConfig
	Platform    OCIPlatform
	Rosetta     bool
	Detach      bool
	TTY         bool
	Interactive bool
	RootFSMode  string // "dir" (default, virtiofs) or "ext4" (block device)
	OCIRuntime  string
}

func newContainerConfig(cfg *RunConfig) (*ContainerConfig, error) {
	platform, err := parseOCIPlatform(cfg.Platform)
	if err != nil {
		return nil, err
	}
	network, err := parseRunNetwork(cfg.Network)
	if err != nil {
		return nil, err
	}
	// Port forwarding only applies to the shared NAT network. The
	// dedicated-address modes give the container its own reachable IP, so reject
	// -p up front rather than after the VM starts.
	if len(cfg.Ports) > 0 && network.Mode != vzkit.NetworkModeNAT {
		return nil, fmt.Errorf("port forwarding (-p) requires nat networking; %q assigns the container its own address", network.Mode)
	}
	if _, err := parseDNSNameservers(cfg.DNS); err != nil {
		return nil, err
	}
	if _, err := parseHostEntries(cfg.AddHosts); err != nil {
		return nil, err
	}
	if err := validateHostname(cfg.Hostname); err != nil {
		return nil, err
	}
	sysctls, err := parseSysctls(cfg.Sysctls)
	if err != nil {
		return nil, err
	}
	rootfsMode := cfg.RootFS
	if rootfsMode == "" {
		rootfsMode = "dir"
	}
	switch rootfsMode {
	case "dir", "ext4":
	default:
		return nil, fmt.Errorf("invalid rootfs mode %q (expected dir or ext4)", rootfsMode)
	}

	return &ContainerConfig{
		Image:       cfg.Image,
		Command:     cfg.Command,
		Ports:       cfg.Ports,
		Volumes:     cfg.Volumes,
		Env:         cfg.Env,
		DNS:         cfg.DNS,
		AddHosts:    cfg.AddHosts,
		Sysctls:     sysctls,
		Memory:      cfg.Memory,
		CPUs:        cfg.CPUs,
		Name:        cfg.Name,
		Hostname:    cfg.Hostname,
		Network:     network,
		Platform:    platform,
		Rosetta:     platform.Architecture == "amd64",
		Detach:      cfg.Detach,
		TTY:         cfg.TTY,
		Interactive: cfg.Interactive,
		RootFSMode:  rootfsMode,
		OCIRuntime:  cfg.OCIRuntime,
	}, nil
}
