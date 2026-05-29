// vminitd is the init daemon (PID 1) for vz-container guest VMs.
//
// It runs as the first process in the guest Linux VM and provides:
// - GRPC server on vsock port 1024 for host communication
// - Process lifecycle management (create, start, wait, kill)
// - Filesystem operations (mount, mkdir)
// - Network configuration
// - Stdio relay via vsock
//go:build linux

package main

import (
	"flag"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mdlayher/vsock"
	"google.golang.org/grpc"

	pb "github.com/tmc/vz-container/proto"
)

const (
	// GRPCPort is the vsock port for the GRPC server
	GRPCPort = 1024
)

var (
	e2e = flag.Bool("e2e", false, "run end-to-end test mode (non-interactive)")
)

func main() {
	flag.Parse()
	if *e2e {
		runE2ETest()
		return
	}

	log.SetFlags(log.Ltime | log.Lmicroseconds)
	log.Println("vminitd: starting")

	// Ignore SIGPIPE
	signal.Ignore(syscall.SIGPIPE)

	// Increase file descriptor limit
	if err := setRlimit(); err != nil {
		log.Printf("vminitd: warning: setrlimit: %v", err)
	}

	// Mount essential filesystems first. devtmpfs on /dev is what exposes the
	// rootfs block device as /dev/vda, so it must be mounted before we look for
	// the container rootfs below.
	// Note: mountEssentialFS mounts to /dev, /proc, /sys in current namespace.
	// If we chroot later, we need to ensure they are available there too.
	if err := mountEssentialFS(); err != nil {
		log.Fatalf("vminitd: mount: %v", err)
	}
	log.Println("vminitd: mounted essential filesystems")

	// Mount container rootfs if /dev/vda exists or the "containerfs" virtiofs
	// tag exists.
	useRootfs := false
	if err := mountContainerRootFS(); err != nil {
		log.Printf("vminitd: rootfs mount: %v (continuing with initrd)", err)
	} else {
		useRootfs = true
	}

	// Mount Rosetta if available
	mountRosetta()

	// Parse and mount volumes from kernel command line
	if err := parseAndMountVolumes(useRootfs); err != nil {
		log.Printf("vminitd: volume mount: %v", err)
	}

	// Create essential device nodes
	createDeviceNodes()

	// Create process supervisor
	supervisor := NewProcessSupervisor()
	go supervisor.ReapChildren()
	log.Println("vminitd: process supervisor started")

	// Create GRPC server
	server := grpc.NewServer()
	sandboxServer := NewSandboxServer(supervisor)
	pb.RegisterSandboxContextServer(server, sandboxServer)

	// Listen on vsock
	listener, err := vsock.Listen(GRPCPort, nil)
	if err != nil {
		log.Printf("vminitd: vsock listen failed: %v", err)
		log.Println("vminitd: vsock not available, running in standalone mode")
		log.Println("vminitd: waiting for shutdown signal...")
		// Block forever - we're init so we can't exit
		select {}
	}
	log.Printf("vminitd: listening on vsock port %d", GRPCPort)

	// Serve
	if err := server.Serve(listener); err != nil {
		log.Fatalf("vminitd: serve: %v", err)
	}
}

// setRlimit increases the file descriptor limit
func setRlimit() error {
	var rlim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rlim); err != nil {
		return err
	}
	rlim.Cur = 65536
	if rlim.Max < rlim.Cur {
		rlim.Cur = rlim.Max
	}
	return syscall.Setrlimit(syscall.RLIMIT_NOFILE, &rlim)
}

// mountEssentialFS mounts /proc, /sys, /run, /dev/pts and creates device nodes
// mountEssentialFS mounts /proc, /sys, /run, /dev/pts
func mountEssentialFS() error {
	mounts := []struct {
		source string
		target string
		fstype string
		flags  uintptr
		data   string
	}{
		{"devtmpfs", "/dev", "devtmpfs", 0, "mode=0755"}, // Mount devtmpfs first
		{"proc", "/proc", "proc", 0, ""},
		{"sysfs", "/sys", "sysfs", 0, ""},
		{"tmpfs", "/run", "tmpfs", 0, "mode=0755"},
		{"devpts", "/dev/pts", "devpts", 0, "gid=5,mode=620,ptmxmode=666"},
		// cgroup2 backs per-container resource accounting and limits. Mounting it
		// here lets the supervisor create per-container cgroups so ContainerStatistics
		// reports real cpu/memory/io usage rather than only a process count.
		{"cgroup2", "/sys/fs/cgroup", "cgroup2", 0, "nsdelegate"},
	}

	for _, m := range mounts {
		// Create target directory if it doesn't exist
		if err := os.MkdirAll(m.target, 0755); err != nil {
			return err
		}
		if err := syscall.Mount(m.source, m.target, m.fstype, m.flags, m.data); err != nil {
			// Ignore "already mounted" errors
			if err != syscall.EBUSY {
				log.Printf("vminitd: mount %s: %v (continuing)", m.target, err)
			}
		}
	}
	return nil
}

func createDeviceNodes() {
	// Create essential device nodes
	devices := []struct {
		path  string
		mode  uint32
		major uint32
		minor uint32
	}{
		{"/dev/null", syscall.S_IFCHR | 0666, 1, 3},
		{"/dev/zero", syscall.S_IFCHR | 0666, 1, 5},
		{"/dev/random", syscall.S_IFCHR | 0666, 1, 8},
		{"/dev/urandom", syscall.S_IFCHR | 0666, 1, 9},
		{"/dev/console", syscall.S_IFCHR | 0600, 5, 1},
		{"/dev/tty", syscall.S_IFCHR | 0666, 5, 0},
		{"/dev/ptmx", syscall.S_IFCHR | 0666, 5, 2},
	}

	for _, d := range devices {
		// Remove existing file if any
		os.Remove(d.path)
		dev := int(d.major<<8 | d.minor)
		if err := syscall.Mknod(d.path, d.mode, dev); err != nil {
			log.Printf("vminitd: mknod %s: %v (continuing)", d.path, err)
		}
	}
}

// mountContainerRootFS mounts the container rootfs from virtiofs "containerfs" or /dev/vda to /rootfs.
// This is used when running actual containers (vs boot tests with initrd only).
func mountContainerRootFS() error {
	// Create mount point
	rootfsPath := "/rootfs"
	if err := os.MkdirAll(rootfsPath, 0755); err != nil {
		return err
	}

	// 1. Try VirtioFS "containerfs" (new directory-based mode)
	// We check if we can mount it.
	log.Println("vminitd: attempting to mount containerfs (virtiofs) to /rootfs")
	if err := syscall.Mount("containerfs", rootfsPath, "virtiofs", 0, ""); err == nil {
		log.Println("vminitd: mounted containerfs to /rootfs")
		return nil
	} else {
		log.Printf("vminitd: mount containerfs failed: %v", err)
	}

	// 2. Try /dev/vda (legacy block device mode)
	if _, err := os.Stat("/dev/vda"); os.IsNotExist(err) {
		return nil // No rootfs found
	}

	// Mount as ext4
	log.Println("vminitd: mounting /dev/vda to /rootfs")
	if err := syscall.Mount("/dev/vda", rootfsPath, "ext4", syscall.MS_NOATIME, ""); err != nil {
		return err
	}

	log.Println("vminitd: container rootfs mounted at /rootfs")
	return nil
}

// parseAndMountVolumes parses mount=tag:target from /proc/cmdline and mounts them.
func parseAndMountVolumes(useRootfs bool) error {
	cmdlineBytes, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return err
	}
	cmdline := string(cmdlineBytes)

	for _, arg := range strings.Fields(cmdline) {
		if strings.HasPrefix(arg, "mount=") {
			val := strings.TrimPrefix(arg, "mount=")
			parts := strings.Split(val, ":")
			if len(parts) != 2 {
				continue
			}
			tag := parts[0]
			target := parts[1]

			// Adjust target if using rootfs
			// We mount into /rootfs/target so that chrooted process sees it at /target
			realTarget := target
			if useRootfs {
				realTarget = filepath.Join("/rootfs", target)
			}

			// Create target directory
			if err := os.MkdirAll(realTarget, 0755); err != nil {
				log.Printf("vminitd: mkdir %s: %v", realTarget, err)
				continue
			}

			// Mount virtiofs
			if err := syscall.Mount(tag, realTarget, "virtiofs", 0, ""); err != nil {
				log.Printf("vminitd: mount %s -> %s: %v", tag, realTarget, err)
			} else {
				log.Printf("vminitd: mounted %s at %s", tag, realTarget)
			}
		}
	}
	return nil
}

// vsockListener wraps vsock.Listener to implement net.Listener
type vsockListener struct {
	*vsock.Listener
}

func (l *vsockListener) Accept() (net.Conn, error) {
	return l.Listener.Accept()
}
