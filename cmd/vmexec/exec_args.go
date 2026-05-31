package main

import (
	"fmt"
	"strconv"
	"strings"
)

type execArgs struct {
	parentPID   int
	processPath string
	rootfsPath  string
}

type execChildArgs struct {
	processPath string
	processFD   int
	rootfsPath  string
}

func parseExecArgs(args []string) (execArgs, error) {
	var out execArgs
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--parent-pid":
			if i+1 >= len(args) {
				return execArgs{}, fmt.Errorf("--parent-pid requires a value")
			}
			pid, err := parseParentPID(args[i+1])
			if err != nil {
				return execArgs{}, err
			}
			out.parentPID = pid
			i++
		case strings.HasPrefix(arg, "--parent-pid="):
			pid, err := parseParentPID(strings.TrimPrefix(arg, "--parent-pid="))
			if err != nil {
				return execArgs{}, err
			}
			out.parentPID = pid
		case arg == "--process-path":
			if i+1 >= len(args) {
				return execArgs{}, fmt.Errorf("--process-path requires a value")
			}
			out.processPath = args[i+1]
			i++
		case strings.HasPrefix(arg, "--process-path="):
			out.processPath = strings.TrimPrefix(arg, "--process-path=")
		case arg == "--rootfs-path":
			if i+1 >= len(args) {
				return execArgs{}, fmt.Errorf("--rootfs-path requires a value")
			}
			out.rootfsPath = args[i+1]
			i++
		case strings.HasPrefix(arg, "--rootfs-path="):
			out.rootfsPath = strings.TrimPrefix(arg, "--rootfs-path=")
		default:
			return execArgs{}, fmt.Errorf("unknown exec argument %q", arg)
		}
	}
	if out.parentPID == 0 {
		return execArgs{}, fmt.Errorf("--parent-pid is required")
	}
	if out.processPath == "" {
		return execArgs{}, fmt.Errorf("--process-path is required")
	}
	return out, nil
}

func parseExecChildArgs(args []string) (execChildArgs, error) {
	var out execChildArgs
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--process-path":
			if i+1 >= len(args) {
				return execChildArgs{}, fmt.Errorf("--process-path requires a value")
			}
			out.processPath = args[i+1]
			i++
		case strings.HasPrefix(arg, "--process-path="):
			out.processPath = strings.TrimPrefix(arg, "--process-path=")
		case arg == "--process-fd":
			if i+1 >= len(args) {
				return execChildArgs{}, fmt.Errorf("--process-fd requires a value")
			}
			fd, err := parseProcessFD(args[i+1])
			if err != nil {
				return execChildArgs{}, err
			}
			out.processFD = fd
			i++
		case strings.HasPrefix(arg, "--process-fd="):
			fd, err := parseProcessFD(strings.TrimPrefix(arg, "--process-fd="))
			if err != nil {
				return execChildArgs{}, err
			}
			out.processFD = fd
		case arg == "--rootfs-path":
			if i+1 >= len(args) {
				return execChildArgs{}, fmt.Errorf("--rootfs-path requires a value")
			}
			out.rootfsPath = args[i+1]
			i++
		case strings.HasPrefix(arg, "--rootfs-path="):
			out.rootfsPath = strings.TrimPrefix(arg, "--rootfs-path=")
		default:
			return execChildArgs{}, fmt.Errorf("unknown exec-child argument %q", arg)
		}
	}
	if out.processPath == "" && out.processFD == 0 {
		return execChildArgs{}, fmt.Errorf("--process-path or --process-fd is required")
	}
	return out, nil
}

func parseProcessFD(s string) (int, error) {
	fd, err := strconv.Atoi(s)
	if err != nil || fd <= 0 {
		return 0, fmt.Errorf("invalid --process-fd %q", s)
	}
	return fd, nil
}

func parseParentPID(s string) (int, error) {
	pid, err := strconv.Atoi(s)
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid --parent-pid %q", s)
	}
	return pid, nil
}
