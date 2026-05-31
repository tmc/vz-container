//go:build linux

package cgroup

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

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

// ReadProcessStats reads pids.current and pids.max.
func (m *Manager) ReadProcessStats() (ProcessStats, error) {
	var s ProcessStats
	current, err := m.read("pids.current")
	if err != nil {
		return s, err
	}
	s.Current, _ = strconv.ParseUint(current, 10, 64)

	max, err := m.read("pids.max")
	if err != nil {
		return s, err
	}
	if max == "max" {
		s.Limit = 0
	} else {
		s.Limit, _ = strconv.ParseUint(max, 10, 64)
	}
	return s, nil
}

// ReadMemoryStats reads memory.current, memory.max, memory.swap.current,
// memory.swap.max, and memory.stat.
func (m *Manager) ReadMemoryStats() (MemoryStats, error) {
	var s MemoryStats

	current, _ := m.read("memory.current")
	s.UsageBytes, _ = strconv.ParseUint(current, 10, 64)

	max, _ := m.read("memory.max")
	if max != "max" {
		s.LimitBytes, _ = strconv.ParseUint(max, 10, 64)
	}

	swapCurrent, _ := m.read("memory.swap.current")
	s.SwapUsageBytes, _ = strconv.ParseUint(swapCurrent, 10, 64)

	swapMax, _ := m.read("memory.swap.max")
	if swapMax != "max" {
		s.SwapLimitBytes, _ = strconv.ParseUint(swapMax, 10, 64)
	}

	// Parse memory.stat for detailed stats
	stat := m.readKeyValues("memory.stat")
	s.CacheBytes = stat["file"]
	s.KernelStackBytes = stat["kernel_stack"]
	s.SlabBytes = stat["slab"]
	s.PageFaults = stat["pgfault"]
	s.MajorPageFaults = stat["pgmajfault"]
	s.InactiveFile = stat["inactive_file"]
	s.Anon = stat["anon"]

	return s, nil
}

// ReadCPUStats reads cpu.stat.
func (m *Manager) ReadCPUStats() (CPUStats, error) {
	var s CPUStats
	stat := m.readKeyValues("cpu.stat")
	s.UsageUsec = stat["usage_usec"]
	s.UserUsec = stat["user_usec"]
	s.SystemUsec = stat["system_usec"]
	s.ThrottlingPeriods = stat["nr_periods"]
	s.ThrottledPeriods = stat["nr_throttled"]
	s.ThrottledTimeUsec = stat["throttled_usec"]
	return s, nil
}

// ReadBlockIOStats reads io.stat.
func (m *Manager) ReadBlockIOStats() (BlockIOStats, error) {
	var s BlockIOStats
	path := filepath.Join(m.path, "io.stat")
	f, err := os.Open(path)
	if err != nil {
		return s, nil // io.stat may not exist
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		entry := parseIOStatLine(line)
		if entry != nil {
			s.Devices = append(s.Devices, *entry)
		}
	}
	return s, nil
}

// ReadMemoryEvents reads memory.events.
func (m *Manager) ReadMemoryEvents() (MemoryEventStats, error) {
	var s MemoryEventStats
	events := m.readKeyValues("memory.events")
	s.Low = events["low"]
	s.High = events["high"]
	s.Max = events["max"]
	s.OOM = events["oom"]
	s.OOMKill = events["oom_kill"]
	s.OOMGroupKill = events["oom_group_kill"]
	return s, nil
}

// readKeyValues reads a cgroup file with "key value" format.
func (m *Manager) readKeyValues(file string) map[string]uint64 {
	result := make(map[string]uint64)
	path := filepath.Join(m.path, file)
	f, err := os.Open(path)
	if err != nil {
		return result
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		parts := strings.Fields(line)
		if len(parts) == 2 {
			val, _ := strconv.ParseUint(parts[1], 10, 64)
			result[parts[0]] = val
		}
	}
	return result
}

// parseIOStatLine parses a line from io.stat.
// Format: "major:minor rbytes=N wbytes=N rios=N wios=N ..."
func parseIOStatLine(line string) *BlockIOEntry {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return nil
	}

	// Parse major:minor
	devParts := strings.SplitN(fields[0], ":", 2)
	if len(devParts) != 2 {
		return nil
	}

	entry := &BlockIOEntry{}
	entry.Major, _ = strconv.ParseUint(devParts[0], 10, 64)
	entry.Minor, _ = strconv.ParseUint(devParts[1], 10, 64)

	for _, field := range fields[1:] {
		parts := strings.SplitN(field, "=", 2)
		if len(parts) != 2 {
			continue
		}
		val, _ := strconv.ParseUint(parts[1], 10, 64)
		switch parts[0] {
		case "rbytes":
			entry.ReadBytes = val
		case "wbytes":
			entry.WriteBytes = val
		case "rios":
			entry.ReadOperations = val
		case "wios":
			entry.WriteOperations = val
		}
	}

	return entry
}
