# vz-container Implementation Notes

## Overview

vz-container is a container runtime using Apple's Virtualization framework (VZ APIs) to run Linux containers in lightweight VMs. Each container runs in an isolated VM, providing strong security boundaries while maintaining fast startup times.

## Architecture

```
┌─────────────────────────────────────────────────────┐
│                    vz-container                     │
├─────────────────────────────────────────────────────┤
│  CLI Layer (main.go, commands.go)                   │
│  - run, pull, ps, stop, rm commands                 │
│  - Docker-compatible interface                      │
├─────────────────────────────────────────────────────┤
│  Container Runtime (run.go)                         │
│  - Container lifecycle management                   │
│  - Image resolution and rootfs setup               │
├─────────────────────────────────────────────────────┤
│  VM Layer (vm.go)                                   │
│  - VZGenericPlatformConfiguration for Linux         │
│  - VZLinuxBootLoader + minimal kernel              │
│  - VZVirtioBlockDeviceConfiguration for rootfs     │
│  - VZVirtioFileSystemDeviceConfiguration for mounts │
├─────────────────────────────────────────────────────┤
│  Communication Layer (agent.go, vsock.go, proto/)   │
│  - VZVirtioSocketDevice for host-guest comms       │
│  - gRPC control plane over vsock                    │
│  - Dedicated vsock ports for stdio/data relays      │
├─────────────────────────────────────────────────────┤
│  OCI Layer (oci.go, rootfs.go)                      │
│  - Registry client for image pulling               │
│  - Layer deduplication and caching                 │
│  - Directory and EXT4 rootfs builders              │
└─────────────────────────────────────────────────────┘
```

## Key VZ APIs Used

| Component | VZ API | Purpose |
|-----------|--------|---------|
| Platform | VZGenericPlatformConfiguration | Linux guest platform |
| Boot | VZLinuxBootLoader | Direct kernel boot |
| Storage | VZVirtioFileSystemDeviceConfiguration or VZVirtioBlockDeviceConfiguration | Container rootfs (dir by default, EXT4 opt-in) |
| Volumes | VZVirtioFileSystemDeviceConfiguration | Host directory mounts |
| Network | VZVirtioNetworkDeviceConfiguration + NAT | Container networking |
| Comms | VZVirtioSocketDeviceConfiguration | vsock for host-guest |
| Memory | VZVirtioTraditionalMemoryBalloonDeviceConfiguration | Dynamic memory |
| Serial | VZVirtioConsoleDeviceSerialPortConfiguration | Console access |

## Container Lifecycle

1. **Pull** (or use cached image)
   - Resolve image reference (docker.io/library/alpine:latest)
   - Fetch manifest and layers from registry
   - Cache blobs with content-addressable storage

2. **Create Rootfs**
   - Unpack OCI layers in order into a cached directory rootfs
   - Handle whiteout files for layer deletions
   - Build an EXT4 disk image only for `--rootfs ext4`

3. **Configure VM**
   - VZGenericPlatformConfiguration with unique machine ID
   - VZLinuxBootLoader with kernel + initrd + cmdline
   - Attach rootfs as virtiofs by default, or VZVirtioBlockDevice for EXT4
   - Configure volume mounts as VZVirtioFileSystem

4. **Start VM**
   - Create dispatch queue for VM operations
   - Start VM with completion handler
   - Wait for boot via serial console or vsock

5. **Execute Command**
   - Connect to guest init via vsock
   - Send exec request with command, env, tty
   - Multiplex stdin/stdout/stderr over vsock

6. **Cleanup**
   - Send SIGTERM, wait for graceful shutdown
   - Force SIGKILL if timeout
   - Remove container directory

## File Structure

```
~/.vz-container/
├── images/                    # Cached OCI images
│   └── library/alpine/
│       ├── blobs/sha256/      # Content-addressable blobs
│       ├── index.json         # Image index
│       ├── rootfs/            # Materialized directory rootfs
│       └── rootfs.ext4        # Optional EXT4 rootfs cache
├── containers/                # Container state
│   └── <container-id>/
│       ├── state.json         # Container metadata
│       └── logs/              # Container logs
└── kernel/                    # Linux kernel for VMs
    ├── vmlinuz
    └── KERNEL.json            # Source and extracted-kernel digest
```

`initrd.img` is built in the repository root by `make initrd` or
`scripts/build-initrd.sh`; it is not installed by `make kernel`.

## Vsock Protocol

Host-guest control traffic uses the `com.apple.containerization.sandbox.v3`
gRPC service in
`proto/sandbox.proto` over vsock port 1024. The host-side client is in
`agent.go`; the guest-side server runs in `cmd/vminitd`.

Process stdio, copy streams, and proxy traffic use dedicated vsock ports or
guest Unix-socket bridges negotiated by the control service. The old JSON
message protocol is no longer the runtime control plane.

## Guest Init Process

The container init process runs inside the VM:
1. Mount proc, sys, dev filesystems
2. Set up networking (dhcp or static from metadata)
3. Listen on vsock for the sandbox gRPC service
4. Fork/exec container processes and relay stdio
5. Handle copy, stats, signals, proxies, and zombie reaping

## Dependencies

- github.com/tmc/apple/x/vzkit - VZ helper layer and Apple bindings
- github.com/mdlayher/vsock - vsock support
- google.golang.org/grpc and google.golang.org/protobuf - guest control plane
- github.com/creack/pty - PTY support
- github.com/insomniacslk/dhcp and github.com/jsimonetti/rtnetlink - guest networking

## Collaboration Notes

This file is a compact implementation map. Treat README.md, proto/sandbox.proto,
and the package docs as the source of truth when details drift.

## TODO

- [x] Integrate OCI image puller
- [x] EXT4 rootfs generation — opt-in `--rootfs ext4` via `BuildRootfsExt4`,
      now backed by the pure-Go formatter in `internal/ext4` (mkfs.ext4 only as
      a fallback)
- [x] Guest init process (`cmd/vminitd`, PID 1)
- [x] Port forwarding (NAT mode) + dedicated-address modes (`--network`)
- [x] Rosetta 2 support for x86 containers on ARM
- [x] Per-container cgroups so `stats` reports real cpu/memory/io/pids
- [x] Build/document a minimal Linux kernel + initrd recipe
      (`scripts/bootstrap-kernel.sh`, `make kernel`, reproducible initrd)
- [x] Rootfs caching (idempotent, atomic `BuildRootfs`); lazy layer loading
      still deferred
- [x] Optional `cp` compression (`-z`/`--compress`, gzip over the gRPC stream)
- [x] Pure-Go ext4 formatter (`internal/ext4`) — removes the e2fsprogs dependency

### Deferred Apple-alignment follow-ups

- **Copy compression codec.** `cp -z` now gzips the stream; zstd and Apple's
  dedicated-vsock-data-port pax transport remain deferred until measured.
- **Lazy layer loading.** Rootfs is now cached and built atomically, but layers
  are still unpacked eagerly; FUSE/overlay-style lazy loading is deferred.
- **Dedicated-address networking** (host-only/bridged/vmnet) is wired but
  marked Experimental: not yet verified end-to-end, and the vmnet entitlement
  key needs confirmation against Apple docs. Any vmnet/bridged ergonomics
  belong in `tmc/apple/x/vzkit`, not here.

## Resources

- [Apple Virtualization Framework](https://developer.apple.com/documentation/virtualization)
- [OCI Image Spec](https://github.com/opencontainers/image-spec)
- [OCI Runtime Spec](https://github.com/opencontainers/runtime-spec)
- vz-macos example at ../vz-macos/
