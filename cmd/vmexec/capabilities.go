//go:build linux

package main

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// capabilityNames maps OCI capability names to Linux capability numbers.
var capabilityNames = map[string]uint{
	"CAP_CHOWN":              0,
	"CAP_DAC_OVERRIDE":       1,
	"CAP_DAC_READ_SEARCH":    2,
	"CAP_FOWNER":             3,
	"CAP_FSETID":             4,
	"CAP_KILL":               5,
	"CAP_SETGID":             6,
	"CAP_SETUID":             7,
	"CAP_SETPCAP":            8,
	"CAP_LINUX_IMMUTABLE":    9,
	"CAP_NET_BIND_SERVICE":   10,
	"CAP_NET_BROADCAST":      11,
	"CAP_NET_ADMIN":          12,
	"CAP_NET_RAW":            13,
	"CAP_IPC_LOCK":           14,
	"CAP_IPC_OWNER":          15,
	"CAP_SYS_MODULE":         16,
	"CAP_SYS_RAWIO":          17,
	"CAP_SYS_CHROOT":         18,
	"CAP_SYS_PTRACE":         19,
	"CAP_SYS_PACCT":          20,
	"CAP_SYS_ADMIN":          21,
	"CAP_SYS_BOOT":           22,
	"CAP_SYS_NICE":           23,
	"CAP_SYS_RESOURCE":       24,
	"CAP_SYS_TIME":           25,
	"CAP_SYS_TTY_CONFIG":     26,
	"CAP_MKNOD":              27,
	"CAP_LEASE":              28,
	"CAP_AUDIT_WRITE":        29,
	"CAP_AUDIT_CONTROL":      30,
	"CAP_SETFCAP":            31,
	"CAP_MAC_OVERRIDE":       32,
	"CAP_MAC_ADMIN":          33,
	"CAP_SYSLOG":             34,
	"CAP_WAKE_ALARM":         35,
	"CAP_BLOCK_SUSPEND":      36,
	"CAP_AUDIT_READ":         37,
	"CAP_PERFMON":            38,
	"CAP_BPF":                39,
	"CAP_CHECKPOINT_RESTORE": 40,
}

// linuxCaps holds parsed capability sets as bitmasks.
type linuxCaps struct {
	bounding    uint64
	effective   uint64
	inheritable uint64
	permitted   uint64
	ambient     uint64
}

// parseCapabilities converts OCI capability names to bitmasks.
func parseCapabilities(ociCaps *OCICapabilities) (*linuxCaps, error) {
	if ociCaps == nil {
		return &linuxCaps{}, nil
	}

	caps := &linuxCaps{}
	var err error

	caps.bounding, err = namesToBitmask(ociCaps.Bounding)
	if err != nil {
		return nil, fmt.Errorf("bounding: %w", err)
	}
	caps.effective, err = namesToBitmask(ociCaps.Effective)
	if err != nil {
		return nil, fmt.Errorf("effective: %w", err)
	}
	caps.inheritable, err = namesToBitmask(ociCaps.Inheritable)
	if err != nil {
		return nil, fmt.Errorf("inheritable: %w", err)
	}
	caps.permitted, err = namesToBitmask(ociCaps.Permitted)
	if err != nil {
		return nil, fmt.Errorf("permitted: %w", err)
	}
	caps.ambient, err = namesToBitmask(ociCaps.Ambient)
	if err != nil {
		return nil, fmt.Errorf("ambient: %w", err)
	}

	return caps, nil
}

func namesToBitmask(names []string) (uint64, error) {
	var mask uint64
	for _, name := range names {
		name = strings.ToUpper(name)
		bit, ok := capabilityNames[name]
		if !ok {
			return 0, fmt.Errorf("unknown capability: %s", name)
		}
		mask |= 1 << bit
	}
	return mask, nil
}

// prepareCapabilities sets up capabilities before user switch.
// This clears the bounding set of unwanted capabilities and sets
// PR_SET_KEEPCAPS so capabilities survive the setuid transition.
func prepareCapabilities(caps *linuxCaps) error {
	// Drop capabilities from bounding set that aren't requested
	for name, bit := range capabilityNames {
		if caps.bounding&(1<<bit) == 0 {
			if err := unix.Prctl(unix.PR_CAPBSET_DROP, uintptr(bit), 0, 0, 0); err != nil {
				// Ignore EINVAL for unsupported capabilities
				if err != unix.EINVAL {
					return fmt.Errorf("drop bounding %s: %w", name, err)
				}
			}
		}
	}

	// Keep capabilities across setuid
	if err := unix.Prctl(unix.PR_SET_KEEPCAPS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("set keepcaps: %w", err)
	}

	return nil
}

// finishCapabilities applies final capability sets after user switch.
// Must be called after setuid/setgid since those calls clear effective caps.
func finishCapabilities(caps *linuxCaps) error {
	// Clear keepcaps (no longer needed)
	unix.Prctl(unix.PR_SET_KEEPCAPS, 0, 0, 0, 0)

	// Set the effective, permitted, and inheritable capability sets
	hdr := capUserHeader{
		version: capV3,
		pid:     0, // current process
	}
	data := [2]capUserData{
		{
			effective:   uint32(caps.effective),
			permitted:   uint32(caps.permitted),
			inheritable: uint32(caps.inheritable),
		},
		{
			effective:   uint32(caps.effective >> 32),
			permitted:   uint32(caps.permitted >> 32),
			inheritable: uint32(caps.inheritable >> 32),
		},
	}

	if err := capset(&hdr, &data[0]); err != nil {
		return fmt.Errorf("capset: %w", err)
	}

	// Set ambient capabilities
	for bit := uint(0); bit <= 40; bit++ {
		if caps.ambient&(1<<bit) != 0 {
			if err := unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_RAISE, uintptr(bit), 0, 0); err != nil {
				return fmt.Errorf("raise ambient cap %d: %w", bit, err)
			}
		}
	}

	return nil
}

func setNoNewPrivileges(enabled bool) error {
	if !enabled {
		return nil
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("set no_new_privs: %w", err)
	}
	return nil
}

// Linux capability syscall structures (v3, 64-bit).
const capV3 = 0x20080522

type capUserHeader struct {
	version uint32
	pid     int32
}

type capUserData struct {
	effective   uint32
	permitted   uint32
	inheritable uint32
}

func capset(hdr *capUserHeader, data *capUserData) error {
	_, _, errno := unix.Syscall(unix.SYS_CAPSET,
		uintptr(unsafe.Pointer(hdr)),
		uintptr(unsafe.Pointer(data)),
		0)
	if errno != 0 {
		return errno
	}
	return nil
}
