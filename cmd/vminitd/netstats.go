//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const sysClassNet = "/sys/class/net"

// NetDevStats holds per-interface network statistics.
type NetDevStats struct {
	Name               string
	ReceivedPackets    uint64
	TransmittedPackets uint64
	ReceivedBytes      uint64
	TransmittedBytes   uint64
	ReceivedErrors     uint64
	TransmittedErrors  uint64
}

// ReadNetworkStats reads per-interface network statistics from
// /sys/class/net/*/statistics/* files.
func ReadNetworkStats() ([]NetDevStats, error) {
	entries, err := os.ReadDir(sysClassNet)
	if err != nil {
		return nil, err
	}

	var stats []NetDevStats
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if !networkStatsInterface(name) {
			continue
		}
		statsDir := filepath.Join(sysClassNet, name, "statistics")
		if _, err := os.Stat(statsDir); err != nil {
			continue
		}
		stats = append(stats, NetDevStats{
			Name:               name,
			ReceivedBytes:      readStatFile(statsDir, "rx_bytes"),
			TransmittedBytes:   readStatFile(statsDir, "tx_bytes"),
			ReceivedPackets:    readStatFile(statsDir, "rx_packets"),
			TransmittedPackets: readStatFile(statsDir, "tx_packets"),
			ReceivedErrors:     readStatFile(statsDir, "rx_errors"),
			TransmittedErrors:  readStatFile(statsDir, "tx_errors"),
		})
	}
	return stats, nil
}

func readStatFile(dir, name string) uint64 {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return v
}
