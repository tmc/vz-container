# vminitd Implementation Guide for vz-container

## Architecture Overview

```
┌─────────────────────────────────────────────────────────────────┐
│ HOST (macOS)                                                    │
│  ┌─────────────────┐     ┌─────────────────┐                   │
│  │ vz-container    │────▶│ VZVirtualMachine │                  │
│  │ (Go CLI)        │     │ (Virtualization  │                  │
│  │                 │     │  framework)      │                  │
│  │ GRPC Client ────┼─────┼──── vsock:1024 ──┼──────────────┐   │
│  │ stdio ports ────┼─────┼── vsock:0x1000+  │              │   │
│  └─────────────────┘     └─────────────────┘              │   │
└───────────────────────────────────────────────────────────│───┘
                                                            │
┌───────────────────────────────────────────────────────────│───┐
│ GUEST (Linux VM)                                          │   │
│  ┌─────────────────┐                                      │   │
│  │ vminitd (PID 1) │◀─────────────────────────────────────┘   │
│  │                 │                                          │
│  │ - GRPC server   │     ┌─────────────────┐                  │
│  │ - Process mgmt  │────▶│ Container procs │                  │
│  │ - I/O relay     │     │ (namespaced)    │                  │
│  │ - Mount/network │     └─────────────────┘                  │
│  └─────────────────┘                                          │
└───────────────────────────────────────────────────────────────┘
```

## Key Constants

- **GRPC Port**: vsock port 1024
- **Host CID**: 2 (VMADDR_CID_HOST)
- **Stdio Ports**: Dynamically allocated starting from 0x10000000

## Proto Definition

The current API is `com.apple.containerization.sandbox.v3` in
`proto/sandbox.proto`, with Go package `github.com/tmc/vz-container/proto`.
Do not copy an older inline proto from this guide; edit `proto/sandbox.proto`
and regenerate the Go files.

The `SandboxContext` service currently covers:

- Process lifecycle: `CreateProcess`, `StartProcess`, `WaitProcess`,
  `KillProcess`, `DeleteProcess`, `ResizeProcess`, `CloseProcessStdin`
- Filesystem: `Mount`, `Umount`, `Mkdir`, `WriteFile`, `CopyIn`, `CopyOut`
- Environment and guest setup: `Setenv`, `Getenv`, `Sysctl`, `SetTime`,
  `SetupEmulator`
- Runtime: `ContainerStatistics`
- Vsock proxying: `ProxyVsock`, `StopVsockProxy`
- Networking: `IpLinkSet`, `IpAddrAdd`, `IpRouteAddLink`,
  `IpRouteAddDefault`, `ConfigureDns`, `ConfigureHosts`,
  `GetNetworkInterfaces`
- Utility: `Sync`, `Kill`

## File Structure

```
vz-container/
├── proto/
│   └── sandbox.proto
├── cmd/
│   └── vminitd/
│       ├── main.go       # Init daemon entry point
│       ├── server.go     # GRPC service implementation
│       ├── supervisor.go # Process management
│       ├── network.go    # Link, route, DNS, and hosts setup
│       ├── netstats.go   # Guest network statistics
│       ├── rosetta.go    # Emulator setup
│       └── vsock_proxy.go # Vsock and Unix-socket proxying
├── cmd/
│   └── vmexec/           # Guest execution helper
├── agent.go              # Host-side GRPC client
└── ...
```

## vminitd Boot Sequence

1. Set SIGPIPE to ignore
2. Increase file descriptor limit to 65536
3. Mount essential filesystems:
   - `/proc` (proc)
   - `/run` (tmpfs)
   - `/sys` (sysfs)
   - `/dev/pts` (devpts)
4. Create ProcessSupervisor (handles SIGCHLD, reaps children)
5. Start GRPC server on vsock port 1024
6. Serve indefinitely

## Process Lifecycle

### CreateProcess
- Parse OCI process spec from JSON
- Create exec.Cmd with args, env, cwd, uid/gid
- Set up pipes or PTY for stdio
- Start goroutines to relay stdio to/from vsock ports
- Add to ProcessSupervisor tracking

### StartProcess
- Look up process by containerID/processID
- Call cmd.Start()
- Return PID

### WaitProcess
- Block on process exit channel
- Support optional timeout
- Return exit code

### KillProcess
- Send signal to process

## I/O Relay Pattern

```
For non-terminal (pipe mode):
  stdin:  host vsock listener <- guest connects <- pipe -> process stdin
  stdout: process stdout -> pipe -> guest connects -> host vsock listener
  stderr: process stderr -> pipe -> guest connects -> host vsock listener

For terminal (PTY mode):
  stdin:  host vsock <- guest connects <- PTY master
  stdout: PTY master -> guest connects -> host vsock
  (stderr merged into stdout via PTY)
```

The guest (vminitd) dials OUT to the host on the allocated ports.
The host listens on vsock ports before calling StartProcess.

## Key Dependencies

```go
require (
    github.com/creack/pty v1.1.21        // PTY support
    github.com/insomniacslk/dhcp         // guest DHCP support
    github.com/jsimonetti/rtnetlink      // netlink routing
    github.com/mdlayher/vsock v1.2.1     // vsock library
    golang.org/x/sys                     // low-level syscalls
    google.golang.org/grpc v1.78.0
    google.golang.org/protobuf v1.36.11
)
```

## Build Commands

```bash
# Generate protobuf
make proto

# Build vminitd for Linux/arm64
make vminitd

# Create initrd
make initrd

# Boot test
make boot-test
```

## Implementation Order

1. **Minimal GRPC server** - Boot, listen on vsock:1024, respond to simple RPC
2. **Mount/Mkdir** - Basic filesystem operations
3. **CreateProcess/StartProcess** - Process spawning (no stdio yet)
4. **Stdio relay** - Connect vsock to process pipes
5. **PTY support** - Terminal mode
6. **Host agent client** - Integrate with vz-container CLI
7. **Network config** - IP/route via netlink or /proc

## Reference: Apple's vminitd

Located at `/Volumes/tmc/go/src/github.com/apple/containerization/`:
- `vminitd/Sources/vminitd/Application.swift` - Entry point
- `vminitd/Sources/vminitd/Server+GRPC.swift` - RPC implementations
- `vminitd/Sources/vminitd/ProcessSupervisor.swift` - Process tracking
- `Sources/Containerization/Agent/Vminitd.swift` - Host-side client
- `Sources/Containerization/SandboxContext/SandboxContext.proto` - Proto definition
