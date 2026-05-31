//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestConfigureConsoleSetsPtmxSymlink(t *testing.T) {
	root := t.TempDir()
	dev := filepath.Join(root, "dev")
	if err := os.MkdirAll(dev, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dev, "ptmx"), []byte{}, 0644); err != nil {
		t.Fatal(err)
	}
	if err := configureConsole(root); err != nil {
		t.Fatal(err)
	}
	target, err := os.Readlink(filepath.Join(dev, "ptmx"))
	if err != nil {
		t.Fatal(err)
	}
	if target != "pts/ptmx" {
		t.Fatalf("dev/ptmx = %q, want pts/ptmx", target)
	}
}

func TestSetDevSymlinks(t *testing.T) {
	root := t.TempDir()
	dev := filepath.Join(root, "dev")
	if err := os.MkdirAll(dev, 0755); err != nil {
		t.Fatal(err)
	}
	if err := setDevSymlinks(root); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		path string
		want string
	}{
		{path: "fd", want: "/proc/self/fd"},
		{path: "stdin", want: "/proc/self/fd/0"},
		{path: "stdout", want: "/proc/self/fd/1"},
		{path: "stderr", want: "/proc/self/fd/2"},
		{path: "rtc", want: "/dev/rtc0"},
	}
	for _, tt := range tests {
		got, err := os.Readlink(filepath.Join(dev, tt.path))
		if err != nil {
			t.Fatalf("readlink %s: %v", tt.path, err)
		}
		if got != tt.want {
			t.Fatalf("%s = %q, want %q", tt.path, got, tt.want)
		}
	}
	if err := setDevSymlinks(root); err != nil {
		t.Fatalf("second setDevSymlinks: %v", err)
	}
}

func TestReopenDevNullFDs(t *testing.T) {
	devNull, err := os.OpenFile("/dev/null", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()

	nullTarget, err := os.OpenFile("/dev/null", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer nullTarget.Close()

	regular, err := os.CreateTemp(t.TempDir(), "regular")
	if err != nil {
		t.Fatal(err)
	}
	defer regular.Close()

	if err := reopenDevNullFDs(devNull, []int{int(nullTarget.Fd()), int(regular.Fd())}); err != nil {
		t.Fatal(err)
	}

	var nullStat, targetStat, regularStat unix.Stat_t
	if err := unix.Fstat(int(devNull.Fd()), &nullStat); err != nil {
		t.Fatal(err)
	}
	if err := unix.Fstat(int(nullTarget.Fd()), &targetStat); err != nil {
		t.Fatal(err)
	}
	if err := unix.Fstat(int(regular.Fd()), &regularStat); err != nil {
		t.Fatal(err)
	}
	if targetStat.Rdev != nullStat.Rdev {
		t.Fatalf("target rdev = %d, want %d", targetStat.Rdev, nullStat.Rdev)
	}
	if regularStat.Rdev == nullStat.Rdev {
		t.Fatalf("regular fd rdev = %d, want non-null device", regularStat.Rdev)
	}
}

func TestSwitchRootFallsBackToChrootOnEINVAL(t *testing.T) {
	oldPivot := pivotRootFunc
	oldChroot := chrootFunc
	defer func() {
		pivotRootFunc = oldPivot
		chrootFunc = oldChroot
	}()

	var chrooted string
	pivotRootFunc = func(rootfs string) error {
		return unix.EINVAL
	}
	chrootFunc = func(rootfs string) error {
		chrooted = rootfs
		return nil
	}

	if err := switchRoot("/rootfs"); err != nil {
		t.Fatalf("switchRoot: %v", err)
	}
	if chrooted != "/rootfs" {
		t.Fatalf("chroot rootfs = %q, want /rootfs", chrooted)
	}
}

func TestSwitchRootDoesNotFallbackOnOtherErrors(t *testing.T) {
	oldPivot := pivotRootFunc
	oldChroot := chrootFunc
	defer func() {
		pivotRootFunc = oldPivot
		chrootFunc = oldChroot
	}()

	chrooted := false
	pivotRootFunc = func(rootfs string) error {
		return unix.EPERM
	}
	chrootFunc = func(rootfs string) error {
		chrooted = true
		return nil
	}

	if err := switchRoot("/rootfs"); !errors.Is(err, unix.EPERM) {
		t.Fatalf("switchRoot error = %v, want EPERM", err)
	}
	if chrooted {
		t.Fatalf("switchRoot used chroot fallback for non-EINVAL error")
	}
}
