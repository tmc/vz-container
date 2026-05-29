//go:build linux

// Package cgroup manages cgroup2 hierarchies for container resource
// isolation and statistics collection.
package cgroup

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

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

// EnableControllers enables controllers for this cgroup's children by writing to
// cgroup.subtree_control on the root and every ancestor up to (but not including)
// this cgroup. In cgroup v2 a controller must be enabled on a parent's
// subtree_control before a child may use it, and a cgroup with the controller
// enabled in its own subtree_control cannot hold processes in cgroup.procs.
// Enabling stops at the leaf so this cgroup can still accept processes.
//
// Only controllers that the kernel actually exposes (listed in the root
// cgroup.controllers) are enabled; unavailable controllers are skipped to avoid
// ENOENT/EINVAL. If controllers is empty, all available controllers are enabled.
func (m *Manager) EnableControllers(controllers ...string) error {
	available, err := readControllers(filepath.Join(cgroupRoot, "cgroup.controllers"))
	if err != nil {
		return fmt.Errorf("read available controllers: %w", err)
	}
	want := controllers
	if len(want) == 0 {
		want = available
	}
	var enable []string
	for _, c := range want {
		if slices.Contains(available, c) {
			enable = append(enable, "+"+c)
		}
	}
	if len(enable) == 0 {
		return nil
	}
	value := strings.Join(enable, " ")

	dirs, err := subtreeControlDirs(cgroupRoot, m.path)
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if err := writeFile(filepath.Join(dir, "cgroup.subtree_control"), value); err != nil {
			return fmt.Errorf("enable controllers at %s: %w", dir, err)
		}
	}
	return nil
}

// subtreeControlDirs returns the cgroup directories whose cgroup.subtree_control
// must be written to so that the leaf cgroup at path can use controllers: the
// root and every ancestor up to, but not including, the leaf. In cgroup v2 a
// cgroup that enables a controller in its own subtree_control cannot also hold
// processes, so the leaf is intentionally excluded.
func subtreeControlDirs(root, path string) ([]string, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return nil, fmt.Errorf("relative cgroup path: %w", err)
	}
	dirs := []string{root}
	cur := root
	for _, p := range strings.Split(filepath.Dir(rel), string(filepath.Separator)) {
		if p == "" || p == "." {
			continue
		}
		cur = filepath.Join(cur, p)
		dirs = append(dirs, cur)
	}
	return dirs, nil
}

// readControllers reads a space-separated controller list from a cgroup file.
func readControllers(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(data)), nil
}

func writeFile(path, value string) error {
	return os.WriteFile(path, []byte(value), 0644)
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

// Delete removes the cgroup and any child cgroups. Children are removed first.
// A cgroup whose processes have only just exited can briefly report EBUSY or
// EAGAIN on rmdir, so each removal is retried a few times.
func (m *Manager) Delete() error {
	return deleteRecursive(m.path)
}

// deleteRecursive removes a cgroup and all its children using rmdir.
func deleteRecursive(path string) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	// Remove children first.
	for _, entry := range entries {
		if entry.IsDir() {
			child := filepath.Join(path, entry.Name())
			if err := deleteRecursive(child); err != nil {
				return fmt.Errorf("delete child %s: %w", entry.Name(), err)
			}
		}
	}

	// Use rmdir directly (more reliable on cgroupfs than os.Remove), retrying
	// while the cgroup is still being torn down by the kernel.
	return rmdirRetry(path)
}

// rmdirRetry removes a directory, retrying on EBUSY/EAGAIN which the kernel may
// return briefly after a cgroup's last process exits.
func rmdirRetry(path string) error {
	const maxRetries = 5
	var err error
	for i := 0; i < maxRetries; i++ {
		err = unix.Rmdir(path)
		if err == nil || err == unix.ENOENT {
			return nil
		}
		if err != unix.EBUSY && err != unix.EAGAIN {
			return err
		}
		time.Sleep(time.Duration(i+1) * 10 * time.Millisecond)
	}
	return fmt.Errorf("rmdir %s after %d retries: %w", path, maxRetries, err)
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
