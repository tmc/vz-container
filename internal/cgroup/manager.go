//go:build linux

// Package cgroup manages cgroup2 hierarchies for container resource
// isolation and statistics collection.
package cgroup

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const cgroupRoot = "/sys/fs/cgroup"

// Manager manages a cgroup2 hierarchy for a container.
type Manager struct {
	path string // absolute path under cgroupRoot
}

// New creates a new cgroup under the given relative path.
// For example, New("container/abc123") creates /sys/fs/cgroup/container/abc123.
func New(relative string) (*Manager, error) {
	path := filepath.Join(cgroupRoot, relative)
	if err := os.MkdirAll(path, 0755); err != nil {
		return nil, fmt.Errorf("create cgroup %s: %w", relative, err)
	}
	return &Manager{path: path}, nil
}

// Open opens an existing cgroup at the given relative path.
func Open(relative string) (*Manager, error) {
	path := filepath.Join(cgroupRoot, relative)
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("cgroup %s: %w", relative, err)
	}
	return &Manager{path: path}, nil
}

// Path returns the absolute filesystem path of this cgroup.
func (m *Manager) Path() string {
	return m.path
}

// AddProcess adds a process to this cgroup.
func (m *Manager) AddProcess(pid int) error {
	return m.write("cgroup.procs", strconv.Itoa(pid))
}

// EnableControllers enables the specified controllers on this cgroup's parent
// subtree_control so they're available to children.
func (m *Manager) EnableControllers(controllers ...string) error {
	for _, c := range controllers {
		if err := m.write("cgroup.subtree_control", "+"+c); err != nil {
			return fmt.Errorf("enable controller %s: %w", c, err)
		}
	}
	return nil
}

// SetMemoryMax sets the memory.max limit in bytes. Zero means unlimited.
func (m *Manager) SetMemoryMax(bytes int64) error {
	val := "max"
	if bytes > 0 {
		val = strconv.FormatInt(bytes, 10)
	}
	return m.write("memory.max", val)
}

// SetMemorySwapMax sets the memory.swap.max limit in bytes.
func (m *Manager) SetMemorySwapMax(bytes int64) error {
	val := "max"
	if bytes > 0 {
		val = strconv.FormatInt(bytes, 10)
	}
	return m.write("memory.swap.max", val)
}

// SetPidsMax sets the pids.max limit. Zero means unlimited.
func (m *Manager) SetPidsMax(limit int64) error {
	val := "max"
	if limit > 0 {
		val = strconv.FormatInt(limit, 10)
	}
	return m.write("pids.max", val)
}

// SetCPUMax sets cpu.max (quota period format: "quota period").
func (m *Manager) SetCPUMax(quota, period int64) error {
	q := "max"
	if quota > 0 {
		q = strconv.FormatInt(quota, 10)
	}
	p := strconv.FormatInt(period, 10)
	if period <= 0 {
		p = "100000"
	}
	return m.write("cpu.max", q+" "+p)
}

// Kill sends SIGKILL to all processes in the cgroup via cgroup.kill.
func (m *Manager) Kill() error {
	return m.write("cgroup.kill", "1")
}

// Delete removes the cgroup. It must be empty (no processes).
// Child cgroups are removed recursively first.
func (m *Manager) Delete() error {
	return deleteRecursive(m.path)
}

// deleteRecursive removes a cgroup and all its children using rmdir.
func deleteRecursive(path string) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}

	// Remove children first
	for _, entry := range entries {
		if entry.IsDir() {
			child := filepath.Join(path, entry.Name())
			if err := deleteRecursive(child); err != nil {
				return fmt.Errorf("delete child %s: %w", entry.Name(), err)
			}
		}
	}

	// Use rmdir directly (more reliable on cgroupfs than os.Remove)
	return unix.Rmdir(path)
}

func (m *Manager) write(file, value string) error {
	path := filepath.Join(m.path, file)
	return os.WriteFile(path, []byte(value), 0644)
}

func (m *Manager) read(file string) (string, error) {
	path := filepath.Join(m.path, file)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}
