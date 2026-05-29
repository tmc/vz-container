package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// FileMountContext manages single file mounts for a container.
// VirtioFS only supports sharing directories, so individual file mounts
// share the file's resolved parent directory via virtiofs, then bind-mount
// the resolved filename inside the guest.
type FileMountContext struct {
	// fileMounts maps original mount index to file mount info.
	fileMounts []fileMountInfo
	// sharedParents maps resolved host parent directories to virtiofs tags.
	sharedParents map[string]string
}

type fileMountInfo struct {
	// OriginalIndex is the index in the original mount list.
	OriginalIndex int
	// FileName is the resolved file name inside the shared parent directory.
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
	if c.sharedParents == nil {
		c.sharedParents = make(map[string]string)
	}

	for i, m := range mounts {
		resolved, err := filepath.EvalSymlinks(m.Source)
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", m.Source, err)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", resolved, err)
		}

		if info.IsDir() {
			result = append(result, Mount{
				Source:   resolved,
				Target:   m.Target,
				ReadOnly: m.ReadOnly,
				Tag:      m.Tag,
			})
			continue
		}

		parent := filepath.Dir(resolved)
		fileName := filepath.Base(resolved)
		tag := c.sharedParents[parent]
		if tag == "" {
			tag = stableFileMountTag(parent)
			c.sharedParents[parent] = tag
			result = append(result, Mount{
				Source:   parent,
				Target:   fmt.Sprintf("/run/file-mounts/%s", tag),
				ReadOnly: m.ReadOnly,
				Tag:      tag,
			})
		}

		c.fileMounts = append(c.fileMounts, fileMountInfo{
			OriginalIndex: i,
			FileName:      fileName,
			GuestTarget:   m.Target,
			ReadOnly:      m.ReadOnly,
			Tag:           tag,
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
	c.fileMounts = nil
	c.sharedParents = nil
}

// GuestBindMount describes a bind mount to execute inside the guest.
type GuestBindMount struct {
	Source   string
	Target   string
	ReadOnly bool
}

func stableFileMountTag(parent string) string {
	sum := sha256.Sum256([]byte(parent))
	return "filemount" + hex.EncodeToString(sum[:])[:12]
}
