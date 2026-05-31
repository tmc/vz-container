//go:build !linux

// Package cgroup manages cgroup2 hierarchies for container resource
// isolation and statistics collection.
//
// This stub exists for non-linux platforms where cgroup2 is not available.
package cgroup

import "fmt"

// Manager manages a cgroup2 hierarchy for a container.
type Manager struct {
	path string
}

// ProcessStats contains process count from pids controller.
type ProcessStats struct {
	Current uint64
	Limit   uint64
}

// MemoryStats contains memory usage from memory controller.
type MemoryStats struct {
	UsageBytes       uint64
	LimitBytes       uint64
	SwapUsageBytes   uint64
	SwapLimitBytes   uint64
	CacheBytes       uint64
	KernelStackBytes uint64
	SlabBytes        uint64
	PageFaults       uint64
	MajorPageFaults  uint64
	InactiveFile     uint64
	Anon             uint64
}

// CPUStats contains CPU usage from cpu controller.
type CPUStats struct {
	UsageUsec         uint64
	UserUsec          uint64
	SystemUsec        uint64
	ThrottlingPeriods uint64
	ThrottledPeriods  uint64
	ThrottledTimeUsec uint64
}

// BlockIOStats contains block I/O from io controller.
type BlockIOStats struct {
	Devices []BlockIOEntry
}

// BlockIOEntry is per-device block I/O statistics.
type BlockIOEntry struct {
	Major           uint64
	Minor           uint64
	ReadBytes       uint64
	WriteBytes      uint64
	ReadOperations  uint64
	WriteOperations uint64
}

// MemoryEventStats contains memory event counters.
type MemoryEventStats struct {
	Low          uint64
	High         uint64
	Max          uint64
	OOM          uint64
	OOMKill      uint64
	OOMGroupKill uint64
}

// Open opens an existing cgroup at the given relative path.
func Open(relative string) (*Manager, error) {
	return nil, fmt.Errorf("cgroup: not supported on this platform")
}

// New creates a new cgroup under the given relative path.
func New(relative string) (*Manager, error) {
	return nil, fmt.Errorf("cgroup: not supported on this platform")
}

// Path returns the absolute filesystem path of this cgroup.
func (m *Manager) Path() string { return m.path }

// AddProcess adds a process to this cgroup.
func (m *Manager) AddProcess(pid int) error {
	return fmt.Errorf("cgroup: not supported on this platform")
}

// EnableControllers enables the specified controllers.
func (m *Manager) EnableControllers(controllers ...string) error {
	return fmt.Errorf("cgroup: not supported on this platform")
}

// SetMemoryMax sets the memory.max limit in bytes.
func (m *Manager) SetMemoryMax(bytes int64) error {
	return fmt.Errorf("cgroup: not supported on this platform")
}

// SetMemorySwapMax sets the memory.swap.max limit in bytes.
func (m *Manager) SetMemorySwapMax(bytes int64) error {
	return fmt.Errorf("cgroup: not supported on this platform")
}

// SetPidsMax sets the pids.max limit.
func (m *Manager) SetPidsMax(limit int64) error {
	return fmt.Errorf("cgroup: not supported on this platform")
}

// SetCPUMax sets cpu.max.
func (m *Manager) SetCPUMax(quota, period int64) error {
	return fmt.Errorf("cgroup: not supported on this platform")
}

// Kill sends SIGKILL to all processes in the cgroup.
func (m *Manager) Kill() error {
	return fmt.Errorf("cgroup: not supported on this platform")
}

// Delete removes the cgroup.
func (m *Manager) Delete() error {
	return fmt.Errorf("cgroup: not supported on this platform")
}

// ReadProcessStats reads pids.current and pids.max.
func (m *Manager) ReadProcessStats() (ProcessStats, error) {
	return ProcessStats{}, fmt.Errorf("cgroup: not supported on this platform")
}

// ReadMemoryStats reads memory usage.
func (m *Manager) ReadMemoryStats() (MemoryStats, error) {
	return MemoryStats{}, fmt.Errorf("cgroup: not supported on this platform")
}

// ReadCPUStats reads cpu.stat.
func (m *Manager) ReadCPUStats() (CPUStats, error) {
	return CPUStats{}, fmt.Errorf("cgroup: not supported on this platform")
}

// ReadBlockIOStats reads io.stat.
func (m *Manager) ReadBlockIOStats() (BlockIOStats, error) {
	return BlockIOStats{}, fmt.Errorf("cgroup: not supported on this platform")
}

// ReadMemoryEvents reads memory.events.
func (m *Manager) ReadMemoryEvents() (MemoryEventStats, error) {
	return MemoryEventStats{}, fmt.Errorf("cgroup: not supported on this platform")
}
