//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

var (
	pivotRootFunc = pivotRoot
	chrootFunc    = chrootRoot
)

// prepareRoot makes the rootfs a mount point and optionally read-only.
func prepareRoot(rootfs string, readonly bool) error {
	if err := unix.Mount("", "/", "", unix.MS_SLAVE|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("mount slave: %w", err)
	}

	// Make rootfs a mount point (bind mount to self)
	if err := unix.Mount(rootfs, rootfs, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("bind mount rootfs: %w", err)
	}

	// Read-only is applied later after all mounts are done, via remountRootfsReadOnly.
	return nil
}

// mountToRootfs processes a single OCI mount specification.
func mountToRootfs(rootfs string, m OCIMount) error {
	dest := filepath.Join(rootfs, m.Destination)

	// Parse mount options
	flags, data := parseMountOptions(m.Options)

	switch m.Type {
	case "proc":
		if err := os.MkdirAll(dest, 0755); err != nil {
			return fmt.Errorf("mkdir %s: %w", dest, err)
		}
		return unix.Mount(m.Source, dest, "proc", flags, data)

	case "sysfs":
		if err := os.MkdirAll(dest, 0755); err != nil {
			return fmt.Errorf("mkdir %s: %w", dest, err)
		}
		return unix.Mount(m.Source, dest, "sysfs", flags, data)

	case "tmpfs":
		if err := os.MkdirAll(dest, 0755); err != nil {
			return fmt.Errorf("mkdir %s: %w", dest, err)
		}
		return unix.Mount(m.Source, dest, "tmpfs", flags, data)

	case "devpts":
		if err := os.MkdirAll(dest, 0755); err != nil {
			return fmt.Errorf("mkdir %s: %w", dest, err)
		}
		return unix.Mount(m.Source, dest, "devpts", flags, data)

	case "mqueue":
		if err := os.MkdirAll(dest, 0755); err != nil {
			return fmt.Errorf("mkdir %s: %w", dest, err)
		}
		return unix.Mount(m.Source, dest, "mqueue", flags, data)

	case "cgroup2":
		if err := os.MkdirAll(dest, 0755); err != nil {
			return fmt.Errorf("mkdir %s: %w", dest, err)
		}
		return unix.Mount("cgroup2", dest, "cgroup2", flags, data)

	case "bind":
		flags |= unix.MS_BIND
		return bindMount(m.Source, dest, flags, data)

	default:
		// For "none" or unrecognized types, check for bind option
		if flags&unix.MS_BIND != 0 {
			return bindMount(m.Source, dest, flags, data)
		}
		if err := os.MkdirAll(dest, 0755); err != nil {
			return fmt.Errorf("mkdir %s: %w", dest, err)
		}
		return unix.Mount(m.Source, dest, m.Type, flags, data)
	}
}

func bindMount(source, dest string, flags uintptr, data string) error {
	// Create destination
	si, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("stat source %s: %w", source, err)
	}

	if si.IsDir() {
		if err := os.MkdirAll(dest, 0755); err != nil {
			return fmt.Errorf("mkdir %s: %w", dest, err)
		}
	} else {
		// File bind mount: ensure parent dir exists and create empty file
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			return fmt.Errorf("mkdir parent %s: %w", dest, err)
		}
		f, err := os.OpenFile(dest, os.O_CREATE, 0644)
		if err != nil {
			return fmt.Errorf("create bind target %s: %w", dest, err)
		}
		f.Close()
	}

	// Initial bind mount
	if err := unix.Mount(source, dest, "", flags, ""); err != nil {
		return fmt.Errorf("bind mount: %w", err)
	}

	// Re-mount with remaining options (ro, noexec, etc.)
	remountFlags := flags | unix.MS_BIND | unix.MS_REMOUNT
	if remountFlags != (unix.MS_BIND | unix.MS_REMOUNT) {
		if err := unix.Mount("", dest, "", remountFlags, ""); err != nil {
			return fmt.Errorf("remount bind: %w", err)
		}
	}

	return nil
}

func configureConsole(rootfs string) error {
	ptmx := filepath.Join(rootfs, "dev/ptmx")
	if err := os.Remove(ptmx); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove dev/ptmx: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(ptmx), 0755); err != nil {
		return fmt.Errorf("mkdir dev: %w", err)
	}
	if err := os.Symlink("pts/ptmx", ptmx); err != nil {
		return fmt.Errorf("symlink dev/ptmx: %w", err)
	}
	return nil
}

func mountConsole(source string) error {
	console := "/dev/console"
	if _, err := os.Stat(console); err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("stat dev console: %w", err)
		}
		f, err := os.OpenFile(console, os.O_RDWR|os.O_CREATE, 0600)
		if err != nil {
			return fmt.Errorf("create dev console: %w", err)
		}
		if err := f.Close(); err != nil {
			return fmt.Errorf("close dev console: %w", err)
		}
	}
	if err := unix.Mount(source, console, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("mount console: %w", err)
	}
	return nil
}

// parseMountOptions converts OCI mount option strings to syscall flags.
func parseMountOptions(options []string) (uintptr, string) {
	var flags uintptr
	var dataOpts []string

	for _, opt := range options {
		switch opt {
		case "ro", "readonly":
			flags |= unix.MS_RDONLY
		case "rw":
			// default
		case "nosuid":
			flags |= unix.MS_NOSUID
		case "noexec":
			flags |= unix.MS_NOEXEC
		case "nodev":
			flags |= unix.MS_NODEV
		case "bind":
			flags |= unix.MS_BIND
		case "rbind":
			flags |= unix.MS_BIND | unix.MS_REC
		case "private":
			flags |= unix.MS_PRIVATE
		case "rprivate":
			flags |= unix.MS_PRIVATE | unix.MS_REC
		case "slave":
			flags |= unix.MS_SLAVE
		case "rslave":
			flags |= unix.MS_SLAVE | unix.MS_REC
		case "shared":
			flags |= unix.MS_SHARED
		case "rshared":
			flags |= unix.MS_SHARED | unix.MS_REC
		case "relatime":
			flags |= unix.MS_RELATIME
		case "noatime":
			flags |= unix.MS_NOATIME
		case "strictatime":
			flags |= unix.MS_STRICTATIME
		default:
			dataOpts = append(dataOpts, opt)
		}
	}

	return flags, strings.Join(dataOpts, ",")
}

// setDevSymlinks creates standard /dev symlinks.
func setDevSymlinks(rootfs string) error {
	links := [][2]string{
		{"/proc/self/fd", "/dev/fd"},
		{"/proc/self/fd/0", "/dev/stdin"},
		{"/proc/self/fd/1", "/dev/stdout"},
		{"/proc/self/fd/2", "/dev/stderr"},
		{"/dev/rtc0", "/dev/rtc"},
	}
	for _, link := range links {
		target := filepath.Join(rootfs, link[1])
		if err := os.Symlink(link[0], target); err != nil && !os.IsExist(err) {
			return fmt.Errorf("symlink %s to %s: %w", link[1], link[0], err)
		}
	}
	return nil
}

// switchRoot switches the process root to rootfs.
func switchRoot(rootfs string) error {
	if err := pivotRootFunc(rootfs); err != nil {
		if !errors.Is(err, unix.EINVAL) {
			return err
		}
		if chrootErr := chrootFunc(rootfs); chrootErr != nil {
			return fmt.Errorf("%v; chroot fallback: %w", err, chrootErr)
		}
	}
	return nil
}

// pivotRoot switches the root filesystem to rootfs.
func pivotRoot(rootfs string) error {
	// Create old_root directory for pivot
	oldRoot := filepath.Join(rootfs, ".pivot_root")
	if err := os.MkdirAll(oldRoot, 0700); err != nil {
		return fmt.Errorf("mkdir pivot: %w", err)
	}

	// Pivot root
	if err := unix.PivotRoot(rootfs, oldRoot); err != nil {
		return fmt.Errorf("pivot_root: %w", err)
	}

	// Change to new root
	if err := unix.Chdir("/"); err != nil {
		return fmt.Errorf("chdir /: %w", err)
	}

	// Unmount old root
	oldRoot = "/.pivot_root"
	if err := unix.Unmount(oldRoot, unix.MNT_DETACH); err != nil {
		return fmt.Errorf("unmount old root: %w", err)
	}

	// Remove old root
	os.Remove(oldRoot)

	return nil
}

func chrootRoot(rootfs string) error {
	if err := os.Remove(filepath.Join(rootfs, ".pivot_root")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove pivot dir: %w", err)
	}
	if err := unix.Chroot(rootfs); err != nil {
		return fmt.Errorf("chroot: %w", err)
	}
	if err := unix.Chdir("/"); err != nil {
		return fmt.Errorf("chdir /: %w", err)
	}
	return nil
}

// remountRootfsReadOnly re-mounts the rootfs as read-only.
func remountRootfsReadOnly() error {
	return unix.Mount("", "/", "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY, "")
}

func reopenDevNull() error {
	f, err := os.OpenFile("/dev/null", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open dev null: %w", err)
	}
	defer f.Close()
	return reopenDevNullFDs(f, []int{0, 1, 2})
}

func reopenDevNullFDs(devNull *os.File, fds []int) error {
	var nullStat unix.Stat_t
	if err := unix.Fstat(int(devNull.Fd()), &nullStat); err != nil {
		return fmt.Errorf("fstat dev null: %w", err)
	}
	for _, fd := range fds {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return fmt.Errorf("fstat fd %d: %w", fd, err)
		}
		if st.Rdev != nullStat.Rdev {
			continue
		}
		if err := unix.Dup3(int(devNull.Fd()), fd, 0); err != nil {
			return fmt.Errorf("dup dev null to fd %d: %w", fd, err)
		}
	}
	return nil
}

// writeSysctl writes a value to /proc/sys.
func writeSysctl(key, value string) error {
	path := "/proc/sys/" + strings.ReplaceAll(key, ".", "/")
	return os.WriteFile(path, []byte(value), 0644)
}
