package main

import (
	"errors"
	"syscall"
	"testing"
)

func TestKillResult(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int32
	}{
		{name: "success", want: 0},
		{name: "failure", err: errors.New("no process"), want: -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			old := signalGuestProcess
			defer func() {
				signalGuestProcess = old
			}()
			var gotPID int
			var gotSignal syscall.Signal
			signalGuestProcess = func(pid int, sig syscall.Signal) error {
				gotPID = pid
				gotSignal = sig
				return tt.err
			}

			got := killResult(123, syscall.SIGTERM)
			if got != tt.want {
				t.Fatalf("killResult = %d, want %d", got, tt.want)
			}
			if gotPID != 123 || gotSignal != syscall.SIGTERM {
				t.Fatalf("signal args = (%d, %v), want (123, SIGTERM)", gotPID, gotSignal)
			}
		})
	}
}
