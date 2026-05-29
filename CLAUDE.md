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
│  Communication Layer (vsock.go)                     │
│  - VZVirtioSocketDevice for host-guest comms       │
│  - JSON protocol for exec, signals, stdio          │
├─────────────────────────────────────────────────────┤
│  OCI Layer (TODO: from session 23B6)               │
│  - Registry client for image pulling               │
│  - Layer deduplication and caching                 │
│  - EXT4 rootfs unpacker                            │
└─────────────────────────────────────────────────────┘
```

## Key VZ APIs Used

| Component | VZ API | Purpose |
|-----------|--------|---------|
| Platform | VZGenericPlatformConfiguration | Linux guest platform |
| Boot | VZLinuxBootLoader | Direct kernel boot |
| Storage | VZVirtioBlockDeviceConfiguration | Container rootfs (EXT4) |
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
   - Create EXT4 disk image
   - Unpack OCI layers in order
   - Handle whiteout files for layer deletions

3. **Configure VM**
   - VZGenericPlatformConfiguration with unique machine ID
   - VZLinuxBootLoader with kernel + initrd + cmdline
   - Attach rootfs as VZVirtioBlockDevice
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
│       └── rootfs.ext4        # Materialized rootfs
├── containers/                # Container state
│   └── <container-id>/
│       ├── state.json         # Container metadata
│       ├── rootfs.ext4        # Copy-on-write rootfs
│       └── logs/              # Container logs
└── kernel/                    # Linux kernel for VMs
    ├── vmlinuz
    └── initrd.img
```

## Vsock Protocol

Host-guest communication uses JSON messages over vsock:

```go
// Message types
const (
    MsgTypeExec   = "exec"   // Execute command
    MsgTypeSignal = "signal" // Send signal
    MsgTypeResize = "resize" // TTY resize
    MsgTypeExit   = "exit"   // Process exited
    MsgTypeStdin  = "stdin"  // Stdin data
    MsgTypeStdout = "stdout" // Stdout data
    MsgTypeStderr = "stderr" // Stderr data
)

// Wire format: 4-byte length prefix + JSON payload
```

## Guest Init Process

The container init process runs inside the VM:
1. Mount proc, sys, dev filesystems
2. Set up networking (dhcp or static from metadata)
3. Listen on vsock for exec requests
4. Fork/exec container processes
5. Handle signals and zombie reaping

## Dependencies

- github.com/tmc/appledocs/generated/virtualization - VZ bindings
- github.com/tmc/appledocs/generated/foundation - Foundation types
- OCI image handling (TODO: integrate from session 23B6 work)

## Collaboration Notes

This example is being developed collaboratively:
- **Session 29FC**: VZ VM configuration, vsock protocol, CLI
- **Session 23B6**: OCI registry client, EXT4 unpacker, image handling

The two components will merge to create a complete container runtime.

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
