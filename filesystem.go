package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/tmc/appledocs/generated/foundation"
	vz "github.com/tmc/appledocs/generated/virtualization"
)

// FileSystemShare represents a shared directory between host and guest.
type FileSystemShare struct {
	HostPath  string
	Tag       string // virtio-fs tag used in guest mount
	ReadOnly  bool
}

// createVirtioFSConfig creates a VZVirtioFileSystemDeviceConfiguration for a host directory share.
// The guest can mount this using: mount -t virtiofs <tag> <mountpoint>
func createVirtioFSConfig(share *FileSystemShare) (vz.VZVirtioFileSystemDeviceConfiguration, error) {
	// Validate host path exists
	info, err := os.Stat(share.HostPath)
	if err != nil {
		return vz.VZVirtioFileSystemDeviceConfiguration{}, fmt.Errorf("host path: %w", err)
	}
	if !info.IsDir() {
		return vz.VZVirtioFileSystemDeviceConfiguration{}, fmt.Errorf("host path must be directory: %s", share.HostPath)
	}

	// Create URL for the directory
	absPath, err := filepath.Abs(share.HostPath)
	if err != nil {
		return vz.VZVirtioFileSystemDeviceConfiguration{}, fmt.Errorf("resolve path: %w", err)
	}
	dirURL := foundation.NewURLFileURLWithPath(absPath)
	if dirURL.ID == 0 {
		return vz.VZVirtioFileSystemDeviceConfiguration{}, fmt.Errorf("create URL for: %s", absPath)
	}

	// Create shared directory
	sharedDir := vz.NewSharedDirectoryWithURLReadOnly(dirURL, share.ReadOnly)
	if sharedDir.ID == 0 {
		return vz.VZVirtioFileSystemDeviceConfiguration{}, fmt.Errorf("create shared directory")
	}

	// Create single directory share with the directory
	singleShare := vz.NewSingleDirectoryShareWithDirectory(&sharedDir)
	if singleShare.ID == 0 {
		return vz.VZVirtioFileSystemDeviceConfiguration{}, fmt.Errorf("create single directory share")
	}

	// Create virtio filesystem device configuration with the share's tag
	fsConfig := vz.NewVirtioFileSystemDeviceConfigurationWithTag(share.Tag)
	if fsConfig.ID == 0 {
		return vz.VZVirtioFileSystemDeviceConfiguration{}, fmt.Errorf("create filesystem config")
	}

	// Set the share
	dirShare := vz.VZDirectoryShareFrom(singleShare.ID)
	fsConfig.SetShare(&dirShare)

	return fsConfig, nil
}

// createRosettaShare creates a Rosetta 2 directory share for x86_64 binary translation.
// This allows running x86_64 Linux binaries on Apple Silicon through Rosetta.
// Requires macOS 13+ and Apple Silicon.
func createRosettaShare() (vz.VZVirtioFileSystemDeviceConfiguration, error) {
	// Check if Rosetta is available
	rosettaAvailable := checkRosettaAvailability()
	if !rosettaAvailable {
		return vz.VZVirtioFileSystemDeviceConfiguration{}, fmt.Errorf("Rosetta not available (requires macOS 13+ on Apple Silicon)")
	}

	// Create Rosetta directory share
	// VZLinuxRosettaDirectoryShare handles the special /run/rosetta mount
	rosettaShare := vz.NewVZLinuxRosettaDirectoryShare()
	if rosettaShare.ID == 0 {
		return vz.VZVirtioFileSystemDeviceConfiguration{}, fmt.Errorf("create Rosetta share")
	}

	// Create filesystem device for Rosetta with the "rosetta" tag
	fsConfig := vz.NewVirtioFileSystemDeviceConfigurationWithTag("rosetta")
	if fsConfig.ID == 0 {
		return vz.VZVirtioFileSystemDeviceConfiguration{}, fmt.Errorf("create filesystem config")
	}

	// Set the Rosetta share
	dirShare := vz.VZDirectoryShareFrom(rosettaShare.ID)
	fsConfig.SetShare(&dirShare)

	return fsConfig, nil
}

// checkRosettaAvailability checks if Rosetta is available on this system.
func checkRosettaAvailability() bool {
	// VZLinuxRosettaDirectoryShare.availability tells us if Rosetta is available
	// Values:
	// - VZLinuxRosettaAvailabilityNotSupported: Not available (Intel Mac or old macOS)
	// - VZLinuxRosettaAvailabilityNotInstalled: Available but not installed
	// - VZLinuxRosettaAvailabilityInstalled: Available and ready

	availability := vz.GetVZLinuxRosettaDirectoryShareClass().Availability()
	return availability == vz.VZLinuxRosettaAvailabilityInstalled
}

// installRosetta installs Rosetta if needed and available.
func installRosetta() error {
	availability := vz.GetVZLinuxRosettaDirectoryShareClass().Availability()

	switch availability {
	case vz.VZLinuxRosettaAvailabilityNotSupported:
		return fmt.Errorf("Rosetta not supported on this system")
	case vz.VZLinuxRosettaAvailabilityInstalled:
		return nil // Already installed
	case vz.VZLinuxRosettaAvailabilityNotInstalled:
		// Install Rosetta using the VZ API
		done := make(chan error, 1)
		vz.GetVZLinuxRosettaDirectoryShareClass().InstallRosettaWithCompletionHandler(func(err error) {
			if err != nil {
				done <- err
			} else {
				done <- nil
			}
		})
		return <-done
	default:
		return fmt.Errorf("unknown Rosetta availability: %d", availability)
	}
}

// MultiDirectoryShare allows sharing multiple host directories with different tags.
type MultiDirectoryShare struct {
	Shares map[string]*FileSystemShare // tag -> share
}

// NewMultiDirectoryShare creates a new multi-directory share.
func NewMultiDirectoryShare() *MultiDirectoryShare {
	return &MultiDirectoryShare{
		Shares: make(map[string]*FileSystemShare),
	}
}

// Add adds a directory share with the given tag.
func (m *MultiDirectoryShare) Add(tag, hostPath string, readOnly bool) error {
	// Validate path
	info, err := os.Stat(hostPath)
	if err != nil {
		return fmt.Errorf("host path %s: %w", hostPath, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("not a directory: %s", hostPath)
	}

	m.Shares[tag] = &FileSystemShare{
		HostPath: hostPath,
		Tag:      tag,
		ReadOnly: readOnly,
	}
	return nil
}

// CreateConfig creates a VZMultipleDirectoryShare configuration.
// TODO: The SetDirectoriesForTag method doesn't exist in generated bindings.
// Need to use objc.Send directly or update bindings.
func (m *MultiDirectoryShare) CreateConfig() (vz.VZMultipleDirectoryShare, error) {
	multiShare := vz.NewVZMultipleDirectoryShare()
	if multiShare.ID == 0 {
		return multiShare, fmt.Errorf("create multiple directory share")
	}

	// TODO: Implement when bindings are available
	// For now, use createVirtioFSConfig for single directory shares
	_ = m.Shares // suppress unused warning

	return multiShare, fmt.Errorf("multiple directory share not yet implemented")
}
