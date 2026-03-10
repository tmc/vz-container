//go:build !linux

package main

import (
	"fmt"
	"os"
)

func main() {
	// vminitd is a Linux-only init daemon for guest VMs.
	// It cannot run on non-Linux platforms.
	fmt.Fprintln(os.Stderr, "vminitd requires linux")
	os.Exit(1)
}
