package main

import (
	"encoding/json"
	"fmt"
	"math"
)

func guestRootfsPath(containerID string) string {
	return "/run/container/" + containerID + "/rootfs"
}

type ociSpec struct {
	Version    string       `json:"ociVersion"`
	Process    OCIProcess   `json:"process"`
	Hostname   string       `json:"hostname"`
	Domainname string       `json:"domainname"`
	Mounts     []ociMount   `json:"mounts"`
	Root       ociRoot      `json:"root"`
	Linux      ociLinuxSpec `json:"linux"`
}

type ociRoot struct {
	Path     string `json:"path"`
	Readonly bool   `json:"readonly"`
}

type ociMount struct {
	Destination string   `json:"destination"`
	Type        string   `json:"type"`
	Source      string   `json:"source"`
	Options     []string `json:"options,omitempty"`
}

type ociLinuxSpec struct {
	Resources   ociResources      `json:"resources"`
	Sysctl      map[string]string `json:"sysctl,omitempty"`
	CgroupsPath string            `json:"cgroupsPath"`
	Namespaces  []ociNamespace    `json:"namespaces,omitempty"`
}

type ociNamespace struct {
	Type string `json:"type"`
}

type ociResources struct {
	Memory *ociMemory `json:"memory,omitempty"`
	CPU    *ociCPU    `json:"cpu,omitempty"`
}

type ociMemory struct {
	Limit *int64 `json:"limit,omitempty"`
}

type ociCPU struct {
	Quota  *int64 `json:"quota,omitempty"`
	Period *int64 `json:"period,omitempty"`
}

func initialProcessConfig(containerID string, cfg *ContainerConfig) ([]byte, error) {
	process := OCIProcess{
		Terminal: cfg.TTY,
		User:     OCIUser{UID: 0, GID: 0},
		Args:     cfg.Command,
		Env:      append(defaultEnv(), cfg.Env...),
		Cwd:      "/",
	}
	mounts := []ociMount{}
	if cfg.OCIRuntime != "" {
		mounts = defaultOCIMounts()
	} else {
		mounts = defaultMounts()
	}
	return processConfig(containerID, initialHostname(containerID, cfg.Hostname), process, ociResourcesForConfig(cfg), mounts, cfg.Sysctls)
}

func execProcessConfig(containerID string, process OCIProcess, ociRuntime string, sysctls map[string]string) ([]byte, error) {
	mounts := []ociMount{}
	if ociRuntime != "" {
		mounts = defaultOCIMounts()
	}
	return processConfig(containerID, containerID, process, ociResources{}, mounts, sysctls)
}

func processConfig(containerID, hostname string, process OCIProcess, resources ociResources, mounts []ociMount, sysctls map[string]string) ([]byte, error) {
	spec := ociSpec{
		Process:  process,
		Hostname: hostname,
		Mounts:   mounts,
		Root: ociRoot{
			Path: guestRootfsPath(containerID),
		},
		Linux: ociLinuxSpec{
			Resources:   resources,
			Sysctl:      sysctls,
			CgroupsPath: "/container/" + containerID,
			Namespaces: []ociNamespace{
				{Type: "cgroup"},
				{Type: "ipc"},
				{Type: "mount"},
				{Type: "pid"},
				{Type: "uts"},
			},
		},
	}
	data, err := json.Marshal(spec)
	if err != nil {
		return nil, fmt.Errorf("marshal oci spec: %w", err)
	}
	return data, nil
}

func defaultMounts() []ociMount {
	defaultOptions := []string{"nosuid", "noexec", "nodev"}
	return []ociMount{
		{Type: "proc", Source: "proc", Destination: "/proc"},
		{Type: "sysfs", Source: "sysfs", Destination: "/sys", Options: append([]string{}, defaultOptions...)},
		{Type: "devtmpfs", Source: "none", Destination: "/dev", Options: []string{"nosuid", "mode=755"}},
		{Type: "mqueue", Source: "mqueue", Destination: "/dev/mqueue", Options: append([]string{}, defaultOptions...)},
		{Type: "tmpfs", Source: "tmpfs", Destination: "/dev/shm", Options: append(append([]string{}, defaultOptions...), "mode=1777", "size=65536k")},
		{Type: "cgroup2", Source: "none", Destination: "/sys/fs/cgroup", Options: append([]string{}, defaultOptions...)},
		{Type: "devpts", Source: "devpts", Destination: "/dev/pts", Options: []string{"nosuid", "noexec", "newinstance", "gid=5", "mode=0620", "ptmxmode=0666"}},
	}
}

func defaultOCIMounts() []ociMount {
	defaultOptions := []string{"nosuid", "noexec", "nodev"}
	return []ociMount{
		{Type: "proc", Source: "proc", Destination: "/proc"},
		{Type: "tmpfs", Source: "tmpfs", Destination: "/dev", Options: []string{"nosuid", "mode=755", "size=65536k"}},
		{Type: "devpts", Source: "devpts", Destination: "/dev/pts", Options: []string{"nosuid", "noexec", "newinstance", "gid=5", "mode=0620", "ptmxmode=0666"}},
		{Type: "sysfs", Source: "sysfs", Destination: "/sys", Options: append([]string{}, defaultOptions...)},
		{Type: "mqueue", Source: "mqueue", Destination: "/dev/mqueue", Options: append([]string{}, defaultOptions...)},
		{Type: "tmpfs", Source: "tmpfs", Destination: "/dev/shm", Options: append(append([]string{}, defaultOptions...), "mode=1777", "size=65536k")},
		{Type: "cgroup2", Source: "none", Destination: "/sys/fs/cgroup", Options: append([]string{}, defaultOptions...)},
	}
}

func initialHostname(containerID, hostname string) string {
	if hostname != "" {
		return hostname
	}
	return containerID
}

func ociResourcesForConfig(cfg *ContainerConfig) ociResources {
	var resources ociResources
	if cfg.Memory != 0 && cfg.Memory <= uint64(math.MaxInt64)/(1024*1024) {
		limit := int64(cfg.Memory * 1024 * 1024)
		resources.Memory = &ociMemory{Limit: &limit}
	}
	if cfg.CPUs != 0 && uint64(cfg.CPUs) <= uint64(math.MaxInt64/100_000) {
		quota := int64(cfg.CPUs) * 100_000
		period := int64(100_000)
		resources.CPU = &ociCPU{
			Quota:  &quota,
			Period: &period,
		}
	}
	return resources
}
