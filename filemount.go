package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// FileMountContext manages single file mounts for a container.
// VirtioFS only supports sharing directories, so individual file mounts
// require a workaround: create a temporary directory containing a hardlink
// to the file, share the directory via virtiofs, then bind-mount the file
// inside the guest.
type FileMountContext struct {
	// tempDirs tracks temporary directories to clean up.
	tempDirs []string
	// fileMounts maps original mount index to file mount info.
	fileMounts []fileMountInfo
}

type fileMountInfo struct {
	// OriginalIndex is the index in the original mount list.
	OriginalIndex int
	// HostDir is the temporary directory containing the hardlink.
	HostDir string
	// FileName is the name of the file (hardlink) in HostDir.
	FileName string
	// GuestTarget is the final destination in the guest.
	GuestTarget string
	// ReadOnly is whether the mount should be read-only.
	ReadOnly bool
	// Tag is the virtiofs tag for this mount.
	Tag string
}

// NewFileMountContext creates a new file mount context.
func NewFileMountContext() *FileMountContext {
	return &FileMountContext{}
}

// Prepare examines mounts and separates file mounts from directory mounts.
// File mounts are replaced with directory mounts (temp dir + hardlink).
// Returns the modified mount list suitable for VM configuration.
func (c *FileMountContext) Prepare(mounts []Mount) ([]Mount, error) {
	result := make([]Mount, 0, len(mounts))

	for i, m := range mounts {
		info, err := os.Stat(m.Source)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", m.Source, err)
		}

		if info.IsDir() {
			// Directory mount — pass through unchanged
			result = append(result, m)
			continue
		}

		// File mount — create temp dir with hardlink
		tempDir, err := os.MkdirTemp("", "vz-filemount-*")
		if err != nil {
			return nil, fmt.Errorf("create temp dir: %w", err)
		}
		c.tempDirs = append(c.tempDirs, tempDir)

		fileName := filepath.Base(m.Source)
		linkPath := filepath.Join(tempDir, fileName)

		// Try hardlink first (same filesystem), fall back to copy
		if err := os.Link(m.Source, linkPath); err != nil {
			// Fall back to copy for cross-filesystem mounts
			if err := copyFile(m.Source, linkPath); err != nil {
				return nil, fmt.Errorf("link/copy %s: %w", m.Source, err)
			}
		}

		tag := fmt.Sprintf("filemount%d", i)
		c.fileMounts = append(c.fileMounts, fileMountInfo{
			OriginalIndex: i,
			HostDir:       tempDir,
			FileName:      fileName,
			GuestTarget:   m.Target,
			ReadOnly:      m.ReadOnly,
			Tag:           tag,
		})

		// Replace the file mount with a directory mount of the temp dir
		result = append(result, Mount{
			Source:   tempDir,
			Target:   fmt.Sprintf("/run/file-mounts/%s", tag),
			ReadOnly: m.ReadOnly,
			Tag:      tag,
		})
	}

	return result, nil
}

// GuestBindMounts returns the bind mount commands needed inside the guest
// to place the files at their final destinations.
func (c *FileMountContext) GuestBindMounts() []GuestBindMount {
	var binds []GuestBindMount
	for _, fm := range c.fileMounts {
		binds = append(binds, GuestBindMount{
			Source:   fmt.Sprintf("/run/file-mounts/%s/%s", fm.Tag, fm.FileName),
			Target:   fm.GuestTarget,
			ReadOnly: fm.ReadOnly,
		})
	}
	return binds
}

// HasFileMounts returns true if there are any single file mounts.
func (c *FileMountContext) HasFileMounts() bool {
	return len(c.fileMounts) > 0
}

// CleanUp removes temporary directories created for file mounts.
func (c *FileMountContext) CleanUp() {
	for _, dir := range c.tempDirs {
		os.RemoveAll(dir)
	}
	c.tempDirs = nil
	c.fileMounts = nil
}

// GuestBindMount describes a bind mount to execute inside the guest.
type GuestBindMount struct {
	Source   string
	Target   string
	ReadOnly bool
}

// copyFile copies a file from src to dst.
func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, info.Mode())
}
