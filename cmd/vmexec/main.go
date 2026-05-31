//go:build linux

// vmexec executes processes inside containers with proper namespace,
// capability, and resource limit setup. It is invoked by vminitd to
// run or exec processes in OCI-compatible containers.
//
// Subcommands:
//
//	vmexec run --bundle-path=DIR    Initialize and run a container
//	vmexec exec --parent-pid=PID --process-path=FILE Execute a process in a running container
//
// Communication with vminitd uses file descriptors:
//
//	fd 3: sync pipe (written by vmexec with the child pid)
//	fd 4: ack pipe (read by vmexec for child pid acknowledgement)
//	fd 5: error pipe (written by vmexec on failure)
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

func main() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if len(os.Args) < 2 {
		fatalf("usage: vmexec <run|exec> [flags]")
	}

	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(os.Args[2:])
	case "run-child":
		err = cmdRunChild(os.Args[2:])
	case "exec":
		err = cmdExec(os.Args[2:])
	case "exec-child":
		err = cmdExecChild(os.Args[2:])
	default:
		fatalf("unknown command: %s", os.Args[1])
	}

	if err != nil {
		// Write error to fd 5 (error pipe) if open
		writeError(err)
		fatalf("%v", err)
	}
}

// cmdRun initializes and runs a container from an OCI bundle.
func cmdRun(args []string) error {
	var bundlePath string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--bundle-path" && i+1 < len(args):
			bundlePath = args[i+1]
			i++
		case len(args[i]) > len("--bundle-path=") && args[i][:len("--bundle-path=")] == "--bundle-path=":
			bundlePath = args[i][len("--bundle-path="):]
		}
	}
	if bundlePath == "" {
		return fmt.Errorf("--bundle-path is required")
	}

	// Read OCI runtime spec from bundle
	specPath := bundlePath + "/config.json"
	specData, err := os.ReadFile(specPath)
	if err != nil {
		return fmt.Errorf("read spec: %w", err)
	}

	var spec OCISpec
	if err := json.Unmarshal(specData, &spec); err != nil {
		return fmt.Errorf("parse spec: %w", err)
	}

	cloneFlags, err := setupNamespaces(spec.Linux.Namespaces)
	if err != nil {
		return err
	}
	return runChildAndExit(cloneFlags, "run-child", "--bundle-path="+bundlePath)
}

func cmdRunChild(args []string) error {
	var bundlePath string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--bundle-path" && i+1 < len(args):
			bundlePath = args[i+1]
			i++
		case len(args[i]) > len("--bundle-path=") && args[i][:len("--bundle-path=")] == "--bundle-path=":
			bundlePath = args[i][len("--bundle-path="):]
		}
	}
	if bundlePath == "" {
		return fmt.Errorf("--bundle-path is required")
	}

	specPath := bundlePath + "/config.json"
	specData, err := os.ReadFile(specPath)
	if err != nil {
		return fmt.Errorf("read spec: %w", err)
	}

	var spec OCISpec
	if err := json.Unmarshal(specData, &spec); err != nil {
		return fmt.Errorf("parse spec: %w", err)
	}
	if err := waitForPIDAck(); err != nil {
		return err
	}
	if _, err := unix.Setsid(); err != nil {
		return fmt.Errorf("setsid: %w", err)
	}

	// Prepare and mount rootfs
	rootfs := rootfsPath(bundlePath, spec.Root.Path)
	if err := prepareRoot(rootfs, spec.Root.Readonly); err != nil {
		return fmt.Errorf("prepare root: %w", err)
	}

	// Process OCI mounts
	for _, m := range spec.Mounts {
		if err := mountToRootfs(rootfs, m); err != nil {
			return fmt.Errorf("mount %s: %w", m.Destination, err)
		}
	}
	if err := configureConsole(rootfs); err != nil {
		return fmt.Errorf("configure console: %w", err)
	}

	// Set up device symlinks (/dev/fd, /dev/stdin, etc.)
	if err := setDevSymlinks(rootfs); err != nil {
		return fmt.Errorf("set dev symlinks: %w", err)
	}

	// Enter the container root.
	if err := switchRoot(rootfs); err != nil {
		return fmt.Errorf("switch root: %w", err)
	}

	// Remount rootfs read-only if specified
	if spec.Root.Readonly {
		if err := remountRootfsReadOnly(); err != nil {
			return fmt.Errorf("remount rootfs readonly: %w", err)
		}
	}
	if err := reopenDevNull(); err != nil {
		return fmt.Errorf("reopen dev null: %w", err)
	}
	if spec.Process.Terminal {
		if err := setupTerminal(true); err != nil {
			return fmt.Errorf("setup terminal: %w", err)
		}
	}

	if spec.Hostname != "" {
		if err := unix.Sethostname([]byte(spec.Hostname)); err != nil {
			return fmt.Errorf("set hostname: %w", err)
		}
	}

	// Apply sysctl settings
	for key, val := range spec.Linux.Sysctl {
		if err := writeSysctl(key, val); err != nil {
			return fmt.Errorf("sysctl %s: %w", key, err)
		}
	}

	if err := applyCloseExecOnFDs(); err != nil {
		return fmt.Errorf("set close-on-exec: %w", err)
	}

	// Apply resource limits
	if err := applyRlimits(spec.Process.Rlimits); err != nil {
		return fmt.Errorf("apply rlimits: %w", err)
	}

	// Prepare capabilities (phase 1: before user switch)
	caps, err := parseCapabilities(spec.Process.Capabilities)
	if err != nil {
		return fmt.Errorf("parse capabilities: %w", err)
	}
	if err := prepareCapabilities(caps); err != nil {
		return fmt.Errorf("prepare capabilities: %w", err)
	}

	// Switch user
	if err := setPermissions(spec.Process.User); err != nil {
		return fmt.Errorf("set permissions: %w", err)
	}

	// Fix stdio permissions
	fixStdioPerms(spec.Process.User)

	// Finish capabilities (phase 2: after user switch)
	if err := finishCapabilities(caps); err != nil {
		return fmt.Errorf("finish capabilities: %w", err)
	}
	if err := setNoNewPrivileges(spec.Process.NoNewPrivileges); err != nil {
		return err
	}

	// Change to working directory
	if spec.Process.Cwd != "" {
		if err := unix.Chdir(spec.Process.Cwd); err != nil {
			return fmt.Errorf("chdir %s: %w", spec.Process.Cwd, err)
		}
	}

	// Set environment
	os.Clearenv()
	for _, env := range spec.Process.Env {
		for i := 0; i < len(env); i++ {
			if env[i] == '=' {
				os.Setenv(env[:i], env[i+1:])
				break
			}
		}
	}

	// Exec the process
	if len(spec.Process.Args) == 0 {
		return fmt.Errorf("no process args")
	}

	return unix.Exec(spec.Process.Args[0], spec.Process.Args, os.Environ())
}

// cmdExec executes a process in a running container.
func cmdExec(args []string) error {
	opts, err := parseExecArgs(args)
	if err != nil {
		return err
	}

	specData, err := os.ReadFile(opts.processPath)
	if err != nil {
		return fmt.Errorf("read process spec: %w", err)
	}

	var proc OCIProcess
	if err := json.Unmarshal(specData, &proc); err != nil {
		return fmt.Errorf("parse process spec: %w", err)
	}
	processFile, err := os.Open(opts.processPath)
	if err != nil {
		return fmt.Errorf("open process spec: %w", err)
	}
	defer processFile.Close()

	if err := joinParentNamespaces(opts.parentPID); err != nil {
		return err
	}

	childArgs := []string{"exec-child", "--process-fd=6"}
	if opts.rootfsPath != "" {
		childArgs = append(childArgs, "--rootfs-path="+opts.rootfsPath)
	}
	return runChildAndExitWithFiles(0, []*os.File{processFile}, childArgs...)
}

func cmdExecChild(args []string) error {
	opts, err := parseExecChildArgs(args)
	if err != nil {
		return err
	}

	specData, err := readExecChildProcessSpec(opts)
	if err != nil {
		return fmt.Errorf("read process spec: %w", err)
	}

	var proc OCIProcess
	if err := json.Unmarshal(specData, &proc); err != nil {
		return fmt.Errorf("parse process spec: %w", err)
	}
	if err := waitForPIDAck(); err != nil {
		return err
	}
	if _, err := unix.Setsid(); err != nil {
		return fmt.Errorf("setsid: %w", err)
	}
	if opts.rootfsPath != "" {
		if err := chrootRoot(opts.rootfsPath); err != nil {
			return fmt.Errorf("chroot rootfs: %w", err)
		}
	}

	if err := applyCloseExecOnFDs(); err != nil {
		return fmt.Errorf("set close-on-exec: %w", err)
	}
	if proc.Terminal {
		if err := setupTerminal(false); err != nil {
			return fmt.Errorf("setup terminal: %w", err)
		}
	}

	// Apply resource limits
	if err := applyRlimits(proc.Rlimits); err != nil {
		return fmt.Errorf("apply rlimits: %w", err)
	}

	// Prepare capabilities (phase 1)
	caps, err := parseCapabilities(proc.Capabilities)
	if err != nil {
		return fmt.Errorf("parse capabilities: %w", err)
	}
	if err := prepareCapabilities(caps); err != nil {
		return fmt.Errorf("prepare capabilities: %w", err)
	}

	// Switch user
	if err := setPermissions(proc.User); err != nil {
		return fmt.Errorf("set permissions: %w", err)
	}

	fixStdioPerms(proc.User)

	// Finish capabilities (phase 2)
	if err := finishCapabilities(caps); err != nil {
		return fmt.Errorf("finish capabilities: %w", err)
	}
	if err := setNoNewPrivileges(proc.NoNewPrivileges); err != nil {
		return err
	}

	// Change directory
	if proc.Cwd != "" {
		if err := unix.Chdir(proc.Cwd); err != nil {
			return fmt.Errorf("chdir %s: %w", proc.Cwd, err)
		}
	}

	// Set environment
	os.Clearenv()
	for _, env := range proc.Env {
		for i := 0; i < len(env); i++ {
			if env[i] == '=' {
				os.Setenv(env[:i], env[i+1:])
				break
			}
		}
	}

	if len(proc.Args) == 0 {
		return fmt.Errorf("no process args")
	}

	return unix.Exec(proc.Args[0], proc.Args, os.Environ())
}

func readExecChildProcessSpec(opts execChildArgs) ([]byte, error) {
	if opts.processFD != 0 {
		f := os.NewFile(uintptr(opts.processFD), "process")
		if f == nil {
			return nil, fmt.Errorf("process fd %d is not open", opts.processFD)
		}
		defer f.Close()
		return io.ReadAll(f)
	}
	return os.ReadFile(opts.processPath)
}

// writeError writes an error message to the error pipe (fd 5).
func writeError(err error) {
	f := os.NewFile(5, "error")
	if f != nil {
		f.Write([]byte(err.Error()))
		f.Close()
	}
}

func fatalf(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "vmexec: "+format+"\n", args...)
	os.Exit(1)
}
