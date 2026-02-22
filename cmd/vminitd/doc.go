//go:generate ../../scripts/build-initrd.sh

// Package main implements vminitd, the init daemon for vz-container guest VMs.
//
// vminitd runs as PID 1 in the guest Linux VM and provides:
//   - GRPC server on vsock port 1024 for host communication
//   - Process lifecycle management (create, start, wait, kill)
//   - Filesystem operations (mount, mkdir)
//   - Network configuration
//   - Stdio relay via vsock
//
// Build:
//
//	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o vminitd ./cmd/vminitd
//
// Or use go generate to build vminitd and create initrd.img:
//
//	go generate ./cmd/vminitd
package main
