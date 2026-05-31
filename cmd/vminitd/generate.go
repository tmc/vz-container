//go:build ignore

// This program builds vminitd and creates an initrd.img for booting in VZ VMs.
// Run with: go run generate.go
package main

import (
	"archive/cpio"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	// Get output directory (where vz-container is)
	outDir := filepath.Join("..", "..")

	// Build vminitd for Linux/arm64
	fmt.Println("Building vminitd for Linux/arm64...")
	cmd := exec.Command("go", "build", "-ldflags=-s -w", "-o", filepath.Join(outDir, "vminitd"), ".")
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=arm64", "CGO_ENABLED=0")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build vminitd: %w", err)
	}

	// Read the built binary
	vminitdPath := filepath.Join(outDir, "vminitd")
	vminitdData, err := os.ReadFile(vminitdPath)
	if err != nil {
		return fmt.Errorf("read vminitd: %w", err)
	}
	fmt.Printf("Built vminitd: %d bytes\n", len(vminitdData))

	// Build vmexec for Linux/arm64.
	fmt.Println("Building vmexec for Linux/arm64...")
	cmd = exec.Command("go", "build", "-ldflags=-s -w", "-o", filepath.Join(outDir, "vmexec"), "../vmexec")
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=arm64", "CGO_ENABLED=0")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build vmexec: %w", err)
	}
	vmexecPath := filepath.Join(outDir, "vmexec")
	vmexecData, err := os.ReadFile(vmexecPath)
	if err != nil {
		return fmt.Errorf("read vmexec: %w", err)
	}
	fmt.Printf("Built vmexec: %d bytes\n", len(vmexecData))

	// Create initrd.img
	initrdPath := filepath.Join(outDir, "initrd.img")
	fmt.Printf("Creating %s...\n", initrdPath)

	f, err := os.Create(initrdPath)
	if err != nil {
		return fmt.Errorf("create initrd: %w", err)
	}
	defer f.Close()

	gzw := gzip.NewWriter(f)
	defer gzw.Close()

	cw := cpio.NewWriter(gzw)
	defer cw.Close()

	// Add directories
	dirs := []string{
		".", "bin", "dev", "etc", "proc", "run", "sbin", "sys", "tmp",
	}
	for _, dir := range dirs {
		if err := writeDir(cw, dir, 0755); err != nil {
			return fmt.Errorf("write dir %s: %w", dir, err)
		}
	}

	// Add /init (the vminitd binary)
	if err := writeFile(cw, "init", vminitdData, 0755); err != nil {
		return fmt.Errorf("write init: %w", err)
	}
	if err := writeFile(cw, "sbin/vmexec", vmexecData, 0755); err != nil {
		return fmt.Errorf("write sbin/vmexec: %w", err)
	}

	// Add device nodes
	// /dev/console - major 5, minor 1
	if err := writeCharDev(cw, "dev/console", 5, 1, 0600); err != nil {
		return fmt.Errorf("write dev/console: %w", err)
	}

	// /dev/null - major 1, minor 3
	if err := writeCharDev(cw, "dev/null", 1, 3, 0666); err != nil {
		return fmt.Errorf("write dev/null: %w", err)
	}

	// /dev/zero - major 1, minor 5
	if err := writeCharDev(cw, "dev/zero", 1, 5, 0666); err != nil {
		return fmt.Errorf("write dev/zero: %w", err)
	}

	// /dev/vsock - major 10, minor 122
	if err := writeCharDev(cw, "dev/vsock", 10, 122, 0666); err != nil {
		return fmt.Errorf("write dev/vsock: %w", err)
	}

	// /dev/tty - major 5, minor 0
	if err := writeCharDev(cw, "dev/tty", 5, 0, 0666); err != nil {
		return fmt.Errorf("write dev/tty: %w", err)
	}

	// /dev/ptmx - major 5, minor 2
	if err := writeCharDev(cw, "dev/ptmx", 5, 2, 0666); err != nil {
		return fmt.Errorf("write dev/ptmx: %w", err)
	}

	// Add /dev/pts directory for PTY support
	if err := writeDir(cw, "dev/pts", 0755); err != nil {
		return fmt.Errorf("write dev/pts: %w", err)
	}

	// Add empty /etc/resolv.conf
	if err := writeFile(cw, "etc/resolv.conf", []byte{}, 0644); err != nil {
		return fmt.Errorf("write etc/resolv.conf: %w", err)
	}

	if err := cw.Close(); err != nil {
		return fmt.Errorf("close cpio: %w", err)
	}
	if err := gzw.Close(); err != nil {
		return fmt.Errorf("close gzip: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close file: %w", err)
	}

	// Print result
	info, _ := os.Stat(initrdPath)
	fmt.Printf("Created %s: %d bytes\n", initrdPath, info.Size())

	return nil
}

func writeDir(w *cpio.Writer, name string, mode os.FileMode) error {
	hdr := &cpio.Header{
		Name: name,
		Mode: cpio.FileMode(mode) | cpio.ModeDir,
	}
	return w.WriteHeader(hdr)
}

func writeFile(w *cpio.Writer, name string, data []byte, mode os.FileMode) error {
	hdr := &cpio.Header{
		Name: name,
		Mode: cpio.FileMode(mode),
		Size: int64(len(data)),
	}
	if err := w.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := io.Copy(w, bytesReader(data))
	return err
}

func writeCharDev(w *cpio.Writer, name string, major, minor uint32, mode os.FileMode) error {
	// Device number encoding: (major << 8) | minor for traditional format
	// But cpio uses different encoding depending on format
	dev := int(syscall.Mkdev(major, minor))
	hdr := &cpio.Header{
		Name:     name,
		Mode:     cpio.FileMode(mode) | cpio.ModeCharDevice,
		DevMajor: int(major),
		DevMinor: int(minor),
		Size:     0,
	}
	_ = dev // unused, we use DevMajor/DevMinor
	return w.WriteHeader(hdr)
}

type bytesReader []byte

func (b bytesReader) Read(p []byte) (int, error) {
	if len(b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, b)
	return n, nil
}
