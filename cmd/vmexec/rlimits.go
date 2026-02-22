//go:build linux

package main

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// rlimitMap maps OCI rlimit type strings to Linux RLIMIT_* constants.
var rlimitMap = map[string]int{
	"RLIMIT_AS":         unix.RLIMIT_AS,
	"RLIMIT_CORE":       unix.RLIMIT_CORE,
	"RLIMIT_CPU":        unix.RLIMIT_CPU,
	"RLIMIT_DATA":       unix.RLIMIT_DATA,
	"RLIMIT_FSIZE":      unix.RLIMIT_FSIZE,
	"RLIMIT_LOCKS":      unix.RLIMIT_LOCKS,
	"RLIMIT_MEMLOCK":    unix.RLIMIT_MEMLOCK,
	"RLIMIT_MSGQUEUE":   unix.RLIMIT_MSGQUEUE,
	"RLIMIT_NICE":       unix.RLIMIT_NICE,
	"RLIMIT_NOFILE":     unix.RLIMIT_NOFILE,
	"RLIMIT_NPROC":      unix.RLIMIT_NPROC,
	"RLIMIT_RSS":        unix.RLIMIT_RSS,
	"RLIMIT_RTPRIO":     unix.RLIMIT_RTPRIO,
	"RLIMIT_RTTIME":     unix.RLIMIT_RTTIME,
	"RLIMIT_SIGPENDING": unix.RLIMIT_SIGPENDING,
	"RLIMIT_STACK":      unix.RLIMIT_STACK,
}

// applyRlimits sets all specified resource limits.
func applyRlimits(rlimits []OCIRlimit) error {
	for _, rl := range rlimits {
		resource, ok := rlimitMap[rl.Type]
		if !ok {
			return fmt.Errorf("unknown rlimit type: %s", rl.Type)
		}
		limit := unix.Rlimit{
			Cur: rl.Soft,
			Max: rl.Hard,
		}
		if err := unix.Setrlimit(resource, &limit); err != nil {
			return fmt.Errorf("setrlimit %s: %w", rl.Type, err)
		}
	}
	return nil
}
