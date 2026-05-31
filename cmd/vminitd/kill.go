package main

import "syscall"

var signalGuestProcess = syscall.Kill

func killResult(pid int, sig syscall.Signal) int32 {
	if err := signalGuestProcess(pid, sig); err != nil {
		return -1
	}
	return 0
}
