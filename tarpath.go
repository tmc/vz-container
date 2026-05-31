package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// secureTarPath validates that a tar entry path does not escape the
// destination directory via ".." traversal (Zip Slip). Returns the
// cleaned, joined path or an error if the entry would write outside dest.
func secureTarPath(dest, name string) (string, error) {
	target := filepath.Join(dest, name)
	// filepath.Join cleans the path, so any ".." that escapes dest
	// will result in a path that doesn't have dest as a prefix.
	if !strings.HasPrefix(filepath.Clean(target)+string(filepath.Separator), filepath.Clean(dest)+string(filepath.Separator)) {
		return "", fmt.Errorf("tar entry %q would escape destination directory", name)
	}
	return target, nil
}

func mkdirTarDir(dest, name string, mode os.FileMode) error {
	target, err := secureTarPath(dest, name)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(filepath.Clean(dest), filepath.Clean(target))
	if err != nil {
		return fmt.Errorf("relative path %s: %w", target, err)
	}
	if rel == "." {
		return nil
	}

	current := filepath.Clean(dest)
	for _, elem := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, elem)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			if err := os.Mkdir(current, mode); err != nil && !os.IsExist(err) {
				return fmt.Errorf("mkdir %s: %w", current, err)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("lstat %s: %w", current, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to follow symlink %s", current)
		}
		if !info.IsDir() {
			return fmt.Errorf("not a directory: %s", current)
		}
	}
	return nil
}

func mkdirTarParent(dest, name string) error {
	return mkdirTarDir(dest, filepath.Dir(name), 0755)
}
