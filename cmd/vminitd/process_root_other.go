//go:build !linux

package main

func mountProcessRootfsImpl(source, target string) error {
	return nil
}
