// Package codesign provides automatic ad-hoc code signing for macOS binaries.
//
// This is useful for binaries that require entitlements (like virtualization)
// but are built without signing. It will detect if the binary is unsigned
// and perform an ad-hoc sign with the required entitlements, then re-exec.
package codesign

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// DefaultEntitlements for virtualization support.
const DefaultEntitlements = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>com.apple.security.virtualization</key>
    <true/>
</dict>
</plist>
`

// EnsureSigned checks if the current binary is properly signed with the required
// entitlements. If not, it performs an ad-hoc sign and re-execs.
//
// Safety protections:
// - Only signs if entitlements are missing (not if signature is invalid)
// - Uses ad-hoc signing (no identity required)
// - Verifies the binary hash before and after signing
// - Only re-execs once (detected via environment variable)
func EnsureSigned(entitlements string) error {
	// Prevent infinite re-exec loop
	if os.Getenv("VZ_CODESIGN_DONE") == "1" {
		return nil
	}

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("get executable: %w", err)
	}

	// Resolve symlinks to get actual binary
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return fmt.Errorf("resolve symlink: %w", err)
	}

	// Check if already properly signed
	if hasRequiredEntitlements(exe) {
		return nil
	}

	// Get hash before signing for verification
	hashBefore, err := hashFile(exe)
	if err != nil {
		return fmt.Errorf("hash binary: %w", err)
	}

	// Write entitlements to temp file
	entFile, err := os.CreateTemp("", "entitlements-*.plist")
	if err != nil {
		return fmt.Errorf("create entitlements file: %w", err)
	}
	defer os.Remove(entFile.Name())

	if entitlements == "" {
		entitlements = DefaultEntitlements
	}
	if _, err := entFile.WriteString(entitlements); err != nil {
		return fmt.Errorf("write entitlements: %w", err)
	}
	entFile.Close()

	// Perform ad-hoc signing
	cmd := exec.Command("codesign", "-s", "-", "-f", "--entitlements", entFile.Name(), exe)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("codesign: %s: %w", stderr.String(), err)
	}

	// Verify hash changed (signature was added)
	hashAfter, err := hashFile(exe)
	if err != nil {
		return fmt.Errorf("hash after signing: %w", err)
	}

	if hashBefore == hashAfter {
		// Binary didn't change - might already be signed differently
		return nil
	}

	// Re-exec with marker to prevent loop
	env := append(os.Environ(), "VZ_CODESIGN_DONE=1")
	return syscall.Exec(exe, os.Args, env)
}

// hasRequiredEntitlements checks if the binary has virtualization entitlement.
func hasRequiredEntitlements(exe string) bool {
	cmd := exec.Command("codesign", "-d", "--entitlements", "-", exe)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return bytes.Contains(out, []byte("com.apple.security.virtualization"))
}

// hashFile returns the SHA256 hash of a file.
func hashFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:]), nil
}
