// Package main provides a container runtime using Apple's Virtualization framework.
//
// vz-container runs Linux containers in lightweight VMs using the VZ APIs,
// providing strong isolation while maintaining fast startup times.
//
// Usage:
//
//	vz-container [command] [flags]
//
// Commands:
//
//	run IMAGE [CMD]    Run a container from an OCI image
//	pull IMAGE         Pull an image from a registry
//	images             List local images
//	ps                 List running containers
//	exec CONTAINER CMD Run a command in a running container
//	stats CONTAINER    Show container resource statistics
//	cp SRC DEST        Copy a regular file between host and container
//	stop CONTAINER     Stop a running container
//	rm CONTAINER       Remove a container
//
// Examples:
//
//	# Run alpine with shell
//	vz-container run alpine /bin/sh
//
//	# Run with port mapping
//	vz-container run -p 8080:80 nginx
//
//	# Run with volume mount
//	vz-container run -v /host/path:/container/path alpine
//
// Architecture:
//
// Each container runs in a dedicated lightweight Linux VM:
//   - VZGenericPlatformConfiguration for Linux guests
//   - VZLinuxBootLoader with minimal kernel + initrd
//   - VZVirtioBlockDeviceConfiguration or virtiofs for container rootfs
//   - VZVirtioFileSystemDeviceConfiguration for host volume mounts
//   - VZVirtioSocketDeviceConfiguration (vsock) for host-guest communication
//   - Configurable VZ network attachment for container networking
//
// The container lifecycle:
//  1. Pull OCI image (if not cached)
//  2. Unpack layers into a rootfs directory
//  3. Configure lightweight Linux VM
//  4. Boot VM with container init process
//  5. Forward stdio via vsock
//  6. Cleanup on exit
package main
