package main

import (
	"errors"
	"syscall"
	"testing"
	"time"
)

func TestUnmountGuestPathRetriesBusy(t *testing.T) {
	calls := 0
	restore := replaceUnmount(func(path string, flags int) error {
		if path != "/mnt/test" {
			t.Fatalf("path = %q, want /mnt/test", path)
		}
		if flags != 42 {
			t.Fatalf("flags = %d, want 42", flags)
		}
		calls++
		if calls < 3 {
			return syscall.EBUSY
		}
		return nil
	})
	defer restore()

	if err := unmountGuestPath("/mnt/test", 42); err != nil {
		t.Fatalf("unmountGuestPath: %v", err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
}

func TestUnmountGuestPathStopsAfterBusyRetries(t *testing.T) {
	calls := 0
	restore := replaceUnmount(func(string, int) error {
		calls++
		return syscall.EBUSY
	})
	defer restore()

	err := unmountGuestPath("/mnt/test", 0)
	if !errors.Is(err, syscall.EBUSY) {
		t.Fatalf("unmountGuestPath error = %v, want EBUSY", err)
	}
	if calls != unmountBusyRetries+1 {
		t.Fatalf("calls = %d, want %d", calls, unmountBusyRetries+1)
	}
}

func TestUnmountGuestPathDoesNotRetryOtherErrors(t *testing.T) {
	calls := 0
	restore := replaceUnmount(func(string, int) error {
		calls++
		return syscall.EINVAL
	})
	defer restore()

	err := unmountGuestPath("/mnt/test", 0)
	if !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("unmountGuestPath error = %v, want EINVAL", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func replaceUnmount(fn func(string, int) error) func() {
	oldUnmount := unmountPath
	oldSleep := unmountRetrySleep
	unmountPath = fn
	unmountRetrySleep = func(time.Duration) {}
	return func() {
		unmountPath = oldUnmount
		unmountRetrySleep = oldSleep
	}
}
