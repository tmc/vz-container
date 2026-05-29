// rootfs.go - rootfs creation from OCI layers.
//
// Creates unpacked rootfs directories from OCI container layers.
// Handles layer unpacking with whiteout file processing.
package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tmc/vz-container/internal/ext4"
)

// RootfsBuilder creates rootfs directories from OCI layers.
type RootfsBuilder struct {
	workDir string // temporary work directory
	rootfs  string // unpacked rootfs path
}

// NewRootfsBuilder creates a new builder with a temporary work directory.
func NewRootfsBuilder() (*RootfsBuilder, error) {
	workDir, err := os.MkdirTemp("", "vz-rootfs-*")
	if err != nil {
		return nil, fmt.Errorf("create work dir: %w", err)
	}

	rootfs := filepath.Join(workDir, "rootfs")
	if err := os.MkdirAll(rootfs, 0755); err != nil {
		os.RemoveAll(workDir)
		return nil, fmt.Errorf("create rootfs dir: %w", err)
	}

	return &RootfsBuilder{
		workDir: workDir,
		rootfs:  rootfs,
	}, nil
}

// Close removes the temporary work directory.
func (b *RootfsBuilder) Close() error {
	if b.workDir != "" {
		return os.RemoveAll(b.workDir)
	}
	return nil
}

// UnpackLayer unpacks a single OCI layer (tar.gz) into the rootfs.
// Handles OCI whiteout files (.wh.*) for layer deletion semantics.
func (b *RootfsBuilder) UnpackLayer(layerPath string) error {
	f, err := os.Open(layerPath)
	if err != nil {
		return fmt.Errorf("open layer: %w", err)
	}
	defer f.Close()

	// Detect and handle gzip compression
	var tr *tar.Reader
	if strings.HasSuffix(layerPath, ".gz") || strings.HasSuffix(layerPath, ".tgz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("gzip reader: %w", err)
		}
		defer gz.Close()
		tr = tar.NewReader(gz)
	} else {
		tr = tar.NewReader(f)
	}

	return b.unpackTar(tr)
}

// UnpackLayerReader unpacks a layer from an io.Reader.
func (b *RootfsBuilder) UnpackLayerReader(r io.Reader, compressed bool) error {
	var tr *tar.Reader
	if compressed {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return fmt.Errorf("gzip reader: %w", err)
		}
		defer gz.Close()
		tr = tar.NewReader(gz)
	} else {
		tr = tar.NewReader(r)
	}
	return b.unpackTar(tr)
}

// unpackTar processes tar entries with whiteout handling.
func (b *RootfsBuilder) unpackTar(tr *tar.Reader) error {
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("tar read: %w", err)
		}

		// Normalize path (remove ./ prefix)
		name := strings.TrimPrefix(hdr.Name, "./")
		if name == "" || name == "." {
			continue
		}

		// Check for whiteout files
		base := filepath.Base(name)
		dir := filepath.Dir(name)

		// Opaque whiteout - delete all contents of directory
		if base == ".wh..wh..opq" {
			targetDir, err := secureTarPath(b.rootfs, dir)
			if err != nil {
				return err
			}
			if err := b.clearDirectory(targetDir); err != nil {
				return fmt.Errorf("opaque whiteout %s: %w", dir, err)
			}
			continue
		}

		// Single file whiteout - delete specific file
		if strings.HasPrefix(base, ".wh.") {
			targetName := strings.TrimPrefix(base, ".wh.")
			targetPath, err := secureTarPath(b.rootfs, filepath.Join(dir, targetName))
			if err != nil {
				return err
			}
			if err := os.RemoveAll(targetPath); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("whiteout %s: %w", targetPath, err)
			}
			continue
		}

		// Regular file/directory (secureTarPath validates against path traversal)
		targetPath, err := secureTarPath(b.rootfs, name)
		if err != nil {
			return err
		}
		if err := b.extractEntry(tr, hdr, targetPath); err != nil {
			return fmt.Errorf("extract %s: %w", name, err)
		}
	}
	return nil
}

// extractEntry extracts a single tar entry.
func (b *RootfsBuilder) extractEntry(tr *tar.Reader, hdr *tar.Header, targetPath string) error {
	// Ensure parent directory exists
	if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
		return err
	}

	switch hdr.Typeflag {
	case tar.TypeDir:
		if err := os.MkdirAll(targetPath, os.FileMode(hdr.Mode)); err != nil {
			return err
		}

	case tar.TypeReg, tar.TypeRegA:
		// Remove existing file first (handles type changes)
		os.Remove(targetPath)

		f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode))
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, tr); err != nil {
			f.Close()
			return err
		}
		f.Close()

	case tar.TypeSymlink:
		os.Remove(targetPath)
		if err := os.Symlink(hdr.Linkname, targetPath); err != nil {
			return err
		}

	case tar.TypeLink:
		os.Remove(targetPath)
		linkTarget, err := secureTarPath(b.rootfs, hdr.Linkname)
		if err != nil {
			return err
		}
		if err := os.Link(linkTarget, targetPath); err != nil {
			return err
		}

	case tar.TypeChar, tar.TypeBlock:
		// Skip device nodes (can't create on macOS, will be handled in VM)
		return nil

	case tar.TypeFifo:
		// Skip FIFOs
		return nil

	default:
		// Unknown type, skip
		return nil
	}

	// Set ownership (best effort - may fail on macOS)
	os.Lchown(targetPath, hdr.Uid, hdr.Gid)

	// Set timestamps (skip for symlinks)
	if hdr.Typeflag != tar.TypeSymlink {
		os.Chtimes(targetPath, hdr.AccessTime, hdr.ModTime)
	}

	return nil
}

// clearDirectory removes all contents of a directory but keeps the directory.
func (b *RootfsBuilder) clearDirectory(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	return nil
}

// RootfsPath returns the path to the unpacked rootfs directory.
func (b *RootfsBuilder) RootfsPath() string {
	return b.rootfs
}

// BuildRootfsExt4 produces an ext4 disk image at imagePath populated from an
// already-unpacked rootfs directory. It is the opt-in alternative to the
// default virtiofs-shared directory rootfs, giving the guest a block device
// (mounted at /dev/vda) with conventional writable-layer semantics.
//
// The image is built by the pure-Go formatter in internal/ext4, which writes a
// mountable ext4 filesystem directly from the directory tree without root,
// without mounting, and without any external tool — so it works on a stock
// macOS host. If the pure-Go formatter fails and a Linux mkfs.ext4/mke2fs is
// available (on PATH or alongside the binary), the build falls back to it.
func BuildRootfsExt4(ctx context.Context, rootfsDir, imagePath string) error {
	if err := ext4.Build(ctx, rootfsDir, imagePath); err != nil {
		tool, lookErr := findMkfsExt4()
		if lookErr != nil {
			return fmt.Errorf("build ext4 image: %w", err)
		}
		logf("pure-Go ext4 formatter failed (%v); falling back to %s", err, filepath.Base(tool))
		os.Remove(imagePath)
		return buildRootfsExt4Mkfs(ctx, tool, rootfsDir, imagePath)
	}
	return nil
}

// buildRootfsExt4Mkfs builds the ext4 image by shelling out to mkfs.ext4 -d.
// It is the fallback for BuildRootfsExt4 when the pure-Go formatter errors.
func buildRootfsExt4Mkfs(ctx context.Context, tool, rootfsDir, imagePath string) error {
	size, err := dirSize(rootfsDir)
	if err != nil {
		return fmt.Errorf("size rootfs: %w", err)
	}
	// Add 40% headroom plus a 64 MiB floor for filesystem metadata and writes.
	const floorBytes = 64 << 20
	imageBytes := size + size*2/5
	if imageBytes < floorBytes {
		imageBytes = floorBytes
	}
	blocks := (imageBytes + 4095) / 4096 // 4 KiB blocks

	// mkfs.ext4 -F -q -d <dir> -b 4096 <image> <blocks>
	cmd := exec.CommandContext(ctx, tool, "-F", "-q",
		"-d", rootfsDir,
		"-b", "4096",
		imagePath, strconv.FormatInt(blocks, 10))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %v: %s", filepath.Base(tool), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// findMkfsExt4 locates a usable mkfs.ext4 (or mke2fs), checking the directory of
// the running binary first (for a bundled static tool) then PATH. It backs the
// fallback path in BuildRootfsExt4; the pure-Go formatter in internal/ext4 is
// the default and needs no external tool.
func findMkfsExt4() (string, error) {
	candidates := []string{"mkfs.ext4", "mke2fs"}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, name := range candidates {
			p := filepath.Join(dir, name)
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p, nil
			}
		}
	}
	for _, name := range candidates {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no mkfs.ext4 or mke2fs found on PATH")
}

// dirSize returns the total size in bytes of the regular files under dir.
func dirSize(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	})
	return total, err
}

// rootfsCompleteMarker marks a fully-unpacked rootfs directory. A rootfs is
// reused only when this file is present, so a partially-unpacked tree (e.g.
// from an interrupted or concurrent build) is never mistaken for complete. The
// marker lives alongside the rootfs directory, not inside it, so it is not
// visible to the guest.
const rootfsCompleteMarker = ".rootfs-complete"

// rootfsComplete reports whether rootfsPath holds a finished rootfs. A rootfs
// built by the current code is marked complete by a sibling marker file; a
// rootfs from an older cache that predates the marker is accepted when the
// directory exists and is non-empty.
func rootfsComplete(rootfsPath string) bool {
	if _, err := os.Stat(rootfsMarkerPath(rootfsPath)); err == nil {
		return true
	}
	entries, err := os.ReadDir(rootfsPath)
	return err == nil && len(entries) > 0
}

// rootfsMarkerPath returns the sibling completion-marker path for a rootfs
// directory (e.g. .../rootfs -> .../rootfs.rootfs-complete).
func rootfsMarkerPath(rootfsPath string) string {
	return rootfsPath + rootfsCompleteMarker
}

// BuildRootfs unpacks layers to the output path (directory). It is idempotent:
// if outputPath already holds a completed rootfs it returns immediately, so
// repeated runs of the same image skip the unpack. The unpack happens in a
// sibling temporary directory that is atomically renamed into place and only
// then marked complete, so a concurrent or interrupted build never leaves a
// half-unpacked rootfs that looks finished. The completion marker is a sibling
// file, never inside the rootfs, so it is invisible to the guest.
func BuildRootfs(ctx context.Context, layers []string, outputPath string) error {
	if _, err := os.Stat(rootfsMarkerPath(outputPath)); err == nil {
		logf("Rootfs cache hit: %s", outputPath)
		return nil
	}

	// A leftover rootfs without a marker is from an interrupted build (or a
	// pre-marker cache being rebuilt); clear it so the rename below succeeds.
	if err := os.RemoveAll(outputPath); err != nil {
		return fmt.Errorf("clear stale rootfs: %w", err)
	}

	tmp := outputPath + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return fmt.Errorf("clear temp rootfs: %w", err)
	}
	if err := os.MkdirAll(tmp, 0755); err != nil {
		return fmt.Errorf("create rootfs dir: %w", err)
	}

	b := &RootfsBuilder{rootfs: tmp}
	for i, layer := range layers {
		if err := ctx.Err(); err != nil {
			os.RemoveAll(tmp)
			return err
		}
		logf("Unpacking layer %d/%d: %s", i+1, len(layers), filepath.Base(layer))
		if err := b.UnpackLayer(layer); err != nil {
			os.RemoveAll(tmp)
			return fmt.Errorf("unpack layer %d: %w", i+1, err)
		}
	}

	if err := os.Rename(tmp, outputPath); err != nil {
		// Another build may have won the race and published the rootfs first.
		if _, statErr := os.Stat(rootfsMarkerPath(outputPath)); statErr == nil {
			os.RemoveAll(tmp)
			return nil
		}
		os.RemoveAll(tmp)
		return fmt.Errorf("publish rootfs: %w", err)
	}

	// Mark complete only after the directory is in place, so the marker's
	// presence always implies a fully-unpacked rootfs.
	if err := os.WriteFile(rootfsMarkerPath(outputPath), nil, 0644); err != nil {
		return fmt.Errorf("write rootfs marker: %w", err)
	}
	return nil
}
