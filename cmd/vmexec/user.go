//go:build linux

package main

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// setPermissions sets the process UID, GID, and supplementary groups.
// Must be called after prepareCapabilities and before finishCapabilities.
func setPermissions(user OCIUser) error {
	// Set supplementary groups
	if len(user.AdditionalGids) > 0 {
		gids := make([]int, len(user.AdditionalGids))
		for i, gid := range user.AdditionalGids {
			gids[i] = int(gid)
		}
		if err := unix.Setgroups(gids); err != nil {
			return fmt.Errorf("setgroups: %w", err)
		}
	} else {
		// Clear supplementary groups
		if err := unix.Setgroups(nil); err != nil {
			return fmt.Errorf("setgroups: %w", err)
		}
	}

	// Set GID first (must be done before setuid drops privileges)
	if err := unix.Setgid(int(user.GID)); err != nil {
		return fmt.Errorf("setgid %d: %w", user.GID, err)
	}

	// Set UID
	if err := unix.Setuid(int(user.UID)); err != nil {
		return fmt.Errorf("setuid %d: %w", user.UID, err)
	}

	return nil
}

// fixStdioPerms changes ownership of stdio fds to match the process user.
func fixStdioPerms(user OCIUser) {
	for fd := 0; fd < 3; fd++ {
		unix.Fchown(fd, int(user.UID), int(user.GID))
	}
}
