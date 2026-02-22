//go:build !linux

package main

func main() {
	// vminitd is a Linux-only init daemon for guest VMs.
	// It cannot run on non-Linux platforms.
	panic("vminitd requires linux")
}
