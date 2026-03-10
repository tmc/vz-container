package main

import (
	"fmt"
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
