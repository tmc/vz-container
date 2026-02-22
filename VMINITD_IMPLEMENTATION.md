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

## Proto Definition: `proto/sandbox.proto`

```protobuf
syntax = "proto3";
package sandbox.v1;
option go_package = "github.com/tmc/appledocs/examples/vz-container/proto";

service SandboxContext {
  // Process lifecycle
  rpc CreateProcess(CreateProcessRequest) returns (CreateProcessResponse);
  rpc StartProcess(StartProcessRequest) returns (StartProcessResponse);
  rpc WaitProcess(WaitProcessRequest) returns (WaitProcessResponse);
  rpc KillProcess(KillProcessRequest) returns (KillProcessResponse);
  rpc DeleteProcess(DeleteProcessRequest) returns (DeleteProcessResponse);
  rpc ResizeProcess(ResizeProcessRequest) returns (ResizeProcessResponse);
  rpc CloseProcessStdin(CloseProcessStdinRequest) returns (CloseProcessStdinResponse);

  // Filesystem
  rpc Mount(MountRequest) returns (MountResponse);
  rpc Umount(UmountRequest) returns (UmountResponse);
  rpc Mkdir(MkdirRequest) returns (MkdirResponse);

  // Environment
  rpc Setenv(SetenvRequest) returns (SetenvResponse);
  rpc Getenv(GetenvRequest) returns (GetenvResponse);
  rpc Sysctl(SysctlRequest) returns (SysctlResponse);
  rpc SetTime(SetTimeRequest) returns (SetTimeResponse);

  // Networking
  rpc IpLinkSet(IpLinkSetRequest) returns (IpLinkSetResponse);
  rpc IpAddrAdd(IpAddrAddRequest) returns (IpAddrAddResponse);
  rpc IpRouteAddDefault(IpRouteAddDefaultRequest) returns (IpRouteAddDefaultResponse);
  rpc ConfigureDns(ConfigureDnsRequest) returns (ConfigureDnsResponse);

  // Utility
  rpc Kill(KillRequest) returns (KillResponse);
  rpc Sync(SyncRequest) returns (SyncResponse);
}

message CreateProcessRequest {
  string id = 1;
  string container_id = 2;
  uint32 stdin_port = 3;
  uint32 stdout_port = 4;
  uint32 stderr_port = 5;
  bytes spec = 6;          // OCI process spec JSON
  bool terminal = 7;
}
message CreateProcessResponse {}

message StartProcessRequest {
  string id = 1;
  string container_id = 2;
}
message StartProcessResponse {
  int32 pid = 1;
}

message WaitProcessRequest {
  string id = 1;
  string container_id = 2;
  int32 timeout_seconds = 3;
}
message WaitProcessResponse {
  int32 exit_code = 1;
}

message KillProcessRequest {
  string id = 1;
  string container_id = 2;
  int32 signal = 3;
}
message KillProcessResponse {
  int32 result = 1;
}

message DeleteProcessRequest {
  string id = 1;
  string container_id = 2;
}
message DeleteProcessResponse {}

message ResizeProcessRequest {
  string id = 1;
  string container_id = 2;
  uint32 rows = 3;
  uint32 columns = 4;
}
message ResizeProcessResponse {}

message CloseProcessStdinRequest {
  string id = 1;
  string container_id = 2;
}
message CloseProcessStdinResponse {}

message MountRequest {
  string source = 1;
  string target = 2;
  string fs_type = 3;
  repeated string options = 4;
}
message MountResponse {}

message UmountRequest {
  string target = 1;
}
message UmountResponse {}

message MkdirRequest {
  string path = 1;
  uint32 mode = 2;
  bool recursive = 3;
}
message MkdirResponse {}

message SetenvRequest {
  string key = 1;
  string value = 2;
}
message SetenvResponse {}

message GetenvRequest {
  string key = 1;
}
message GetenvResponse {
  string value = 1;
}

message SysctlRequest {
  map<string, string> settings = 1;
}
message SysctlResponse {}

message SetTimeRequest {
  int64 sec = 1;
  int64 usec = 2;
}
message SetTimeResponse {}

message IpLinkSetRequest {
  string name = 1;
  bool up = 2;
  int32 mtu = 3;
}
message IpLinkSetResponse {}

message IpAddrAddRequest {
  string name = 1;
  string address = 2;
}
message IpAddrAddResponse {}

message IpRouteAddDefaultRequest {
  string gateway = 1;
}
message IpRouteAddDefaultResponse {}

message ConfigureDnsRequest {
  repeated string nameservers = 1;
  repeated string search = 2;
}
message ConfigureDnsResponse {}

message KillRequest {
  int32 pid = 1;
  int32 signal = 2;
}
message KillResponse {}

message SyncRequest {}
message SyncResponse {}
```

## File Structure

```
vz-container/
├── proto/
│   └── sandbox.proto
├── cmd/
│   └── vminitd/
│       ├── main.go       # Init daemon entry point
│       ├── server.go     # GRPC service implementation
│       └── supervisor.go # Process management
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
    github.com/mdlayher/vsock v1.2.1     // vsock library
    google.golang.org/grpc v1.59.0
    google.golang.org/protobuf v1.31.0
)
```

## Build Commands

```bash
# Generate protobuf
protoc --go_out=. --go-grpc_out=. proto/sandbox.proto

# Build vminitd for Linux/arm64
GOOS=linux GOARCH=arm64 go build -o vminitd ./cmd/vminitd

# Create initrd
mkdir -p initrd/{bin,dev,proc,sys,run,etc,tmp}
cp vminitd initrd/init
chmod +x initrd/init
mknod initrd/dev/console c 5 1
mknod initrd/dev/null c 1 3
cd initrd && find . | cpio -o -H newc | gzip > ../initrd.img

# Boot test
./vz-container boot -kernel vmlinuz -initrd initrd.img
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
