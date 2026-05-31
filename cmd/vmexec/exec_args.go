package main

import (
	"fmt"
	"strconv"
	"strings"
)

type execArgs struct {
	parentPID   int
	processPath string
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

func parseParentPID(s string) (int, error) {
	pid, err := strconv.Atoi(s)
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid --parent-pid %q", s)
	}
	return pid, nil
}
