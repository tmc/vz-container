// objc_helpers.go - Thin wrappers around vzkit for container-specific helpers.
package main

import (
	"os"

	"github.com/tmc/apple/foundation"
	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/apple/x/vzkit"
)

// VMDispatchQueue is an alias for vzkit.Queue.
type VMDispatchQueue = vzkit.Queue

// newFileURL creates a foundation.NSURL from a file path.
func newFileURL(path string) foundation.NSURL {
	return foundation.NewURLFileURLWithPath(path)
}

// CreateFileSerialConsoleConfig creates a serial console that writes to a log
// file and reads from /dev/null. This prevents kernel boot messages from
// interleaving with exec command output on stdout.
func CreateFileSerialConsoleConfig(logPath string) vz.VZVirtioConsoleDeviceSerialPortConfiguration {
	nullFile, err := os.Open(os.DevNull)
	if err != nil {
		logf("CreateFileSerialConsoleConfig: open devnull: %v", err)
		return vz.VZVirtioConsoleDeviceSerialPortConfiguration{}
	}

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		nullFile.Close()
		logf("CreateFileSerialConsoleConfig: open log: %v", err)
		return vz.VZVirtioConsoleDeviceSerialPortConfiguration{}
	}

	config, err := vzkit.CreateSerialConsole(int(nullFile.Fd()), int(logFile.Fd()))
	if err != nil {
		nullFile.Close()
		logFile.Close()
		logf("CreateFileSerialConsoleConfig: %v", err)
		return vz.VZVirtioConsoleDeviceSerialPortConfiguration{}
	}
	// Files intentionally not closed — VZ framework holds the fds.
	return config
}
