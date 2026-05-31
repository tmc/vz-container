//go:build linux

package main

import (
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
