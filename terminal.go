//go:build darwin

package main

import (
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"
)

// RawTerminal wraps terminal operations for raw mode input.
type RawTerminal struct {
	fd       int
	oldState *term.State
}

// NewRawTerminal puts the terminal into raw mode and returns a handle to restore it.
// Raw mode disables line buffering and echo, allowing immediate character-by-character input.
func NewRawTerminal() (*RawTerminal, error) {
	fd := int(os.Stdin.Fd())

	oldState, err := term.MakeRaw(fd)
	if err != nil {
		return nil, err
	}

	return &RawTerminal{
		fd:       fd,
		oldState: oldState,
	}, nil
}

// Restore restores the terminal to its previous state.
func (t *RawTerminal) Restore() error {
	if t.oldState == nil {
		return nil
	}
	return term.Restore(t.fd, t.oldState)
}

// GetSize returns the current terminal size (width, height).
func (t *RawTerminal) GetSize() (int, int, error) {
	return term.GetSize(t.fd)
}

// IsTerminal returns true if stdin is a terminal.
func IsTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// TerminalSize represents terminal dimensions.
type TerminalSize struct {
	Rows uint16
	Cols uint16
}

// GetTerminalSize returns the current terminal size.
func GetTerminalSize() (TerminalSize, error) {
	cols, rows, err := term.GetSize(int(os.Stdin.Fd()))
	if err != nil {
		return TerminalSize{}, err
	}
	return TerminalSize{Rows: uint16(rows), Cols: uint16(cols)}, nil
}

// WatchResize watches for terminal resize signals and calls the callback.
// Returns a cleanup function.
func WatchResize(callback func(TerminalSize)) func() {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGWINCH)

	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-sigCh:
				if size, err := GetTerminalSize(); err == nil {
					callback(size)
				}
			case <-done:
				return
			}
		}
	}()

	return func() {
		signal.Stop(sigCh)
		close(done)
	}
}
