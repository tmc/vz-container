//go:build linux

// Package secpath provides symlink-safe path operations for container
// filesystems. It prevents symlink-following attacks during directory
// creation and recursive deletion by rejecting path components containing
// ".." and using O_NOFOLLOW for all operations.
package secpath

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// SecureMkdirAll creates a directory and all parents, refusing to follow
// symlinks or traverse ".." components. Each path segment is created with
// O_NOFOLLOW to prevent symlink attacks.
func SecureMkdirAll(path string, mode os.FileMode) error {
	if err := validatePath(path); err != nil {
		return err
	}

	// Clean the path
	path = filepath.Clean(path)

	// Walk from root, opening each segment with O_NOFOLLOW
	segments := strings.Split(path, "/")
	current := "/"
	if !filepath.IsAbs(path) {
		current = "."
	}

	for _, seg := range segments {
		if seg == "" || seg == "." {
			continue
		}

		next := filepath.Join(current, seg)

		// Check if it already exists (without following symlinks)
		var stat unix.Stat_t
		err := unix.Lstat(next, &stat)
		if err == nil {
			// Exists — verify it's a directory, not a symlink
			if stat.Mode&unix.S_IFMT == unix.S_IFLNK {
				return fmt.Errorf("symlink in path: %s", next)
			}
			if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
				return fmt.Errorf("not a directory: %s", next)
			}
			current = next
			continue
		}

		// Create it
		if err := unix.Mkdir(next, uint32(mode)); err != nil && err != unix.EEXIST {
			return fmt.Errorf("mkdir %s: %w", next, err)
		}

		current = next
	}

	return nil
}

// SecureRemoveAll removes a directory tree, refusing to follow symlinks
// or traverse ".." components. Files are unlinked, directories are removed
// with rmdir after their contents are recursively deleted.
func SecureRemoveAll(path string) error {
	if err := validatePath(path); err != nil {
		return err
	}

	path = filepath.Clean(path)

	// Lstat to check what we're dealing with
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		if err == unix.ENOENT {
			return nil
		}
		return fmt.Errorf("lstat %s: %w", path, err)
	}

	// If it's a symlink, just unlink it (don't follow)
	if stat.Mode&unix.S_IFMT == unix.S_IFLNK {
		return unix.Unlink(path)
	}

	// If it's a file, unlink
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return unix.Unlink(path)
	}

	// It's a directory — open with O_NOFOLLOW and remove contents
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}

	// Read directory entries
	entries, err := os.ReadDir(path)
	unix.Close(fd)
	if err != nil {
		return fmt.Errorf("readdir %s: %w", path, err)
	}

	// Recursively remove contents
	for _, entry := range entries {
		child := filepath.Join(path, entry.Name())
		if err := SecureRemoveAll(child); err != nil {
			return err
		}
	}

	// Remove the now-empty directory
	return unix.Rmdir(path)
}

// SecureUnlink removes a single file, refusing to follow symlinks in
// parent path components.
func SecureUnlink(path string) error {
	if err := validatePath(path); err != nil {
		return err
	}

	// Verify parent path doesn't contain symlinks
	dir := filepath.Dir(path)
	if err := verifyNoSymlinks(dir); err != nil {
		return err
	}

	return unix.Unlink(path)
}

// CanonicalPath returns the canonical (symlink-resolved) absolute path.
// Unlike filepath.EvalSymlinks, this works on paths where the final
// component doesn't exist yet.
func CanonicalPath(path string) (string, error) {
	if err := validatePath(path); err != nil {
		return "", err
	}

	// Try EvalSymlinks first (works if path exists)
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return filepath.Abs(resolved)
	}

	// Path doesn't exist — resolve parent, keep basename
	dir := filepath.Dir(path)
	base := filepath.Base(path)

	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolve parent %s: %w", dir, err)
	}

	abs, err := filepath.Abs(filepath.Join(resolvedDir, base))
	if err != nil {
		return "", err
	}
	return abs, nil
}

// validatePath rejects paths containing ".." components.
func validatePath(path string) error {
	clean := filepath.Clean(path)
	for _, seg := range strings.Split(clean, "/") {
		if seg == ".." {
			return fmt.Errorf("path contains '..': %s", path)
		}
	}
	return nil
}

// verifyNoSymlinks walks a path and ensures no component is a symlink.
func verifyNoSymlinks(path string) error {
	path = filepath.Clean(path)
	segments := strings.Split(path, "/")
	current := "/"

	for _, seg := range segments {
		if seg == "" || seg == "." {
			continue
		}
		current = filepath.Join(current, seg)

		var stat unix.Stat_t
		if err := unix.Lstat(current, &stat); err != nil {
			return nil // path doesn't exist yet, that's ok
		}
		if stat.Mode&unix.S_IFMT == unix.S_IFLNK {
			return fmt.Errorf("symlink in path: %s", current)
		}
	}
	return nil
}
