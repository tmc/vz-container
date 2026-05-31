package main

import (
	"errors"
	"syscall"
	"time"
)

var (
	unmountPath       = syscall.Unmount
	unmountRetrySleep = time.Sleep
)

const (
	unmountBusyRetries = 50
	unmountBusyDelay   = 10 * time.Millisecond
)

func unmountGuestPath(path string, flags int) error {
	for i := 0; ; i++ {
		err := unmountPath(path, flags)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EBUSY) || i >= unmountBusyRetries {
			return err
		}
		unmountRetrySleep(unmountBusyDelay)
	}
}
