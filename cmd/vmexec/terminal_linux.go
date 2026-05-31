//go:build linux

package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

func setupTerminal(bindConsole bool) error {
	console, err := openTerminalConsole()
	if err != nil {
		return err
	}
	defer console.close()

	if err := console.configureStdio(); err != nil {
		return err
	}
	if err := writeConsoleFD(console.master); err != nil {
		return err
	}
	if err := waitForConsoleAck(); err != nil {
		return err
	}
	if err := unix.IoctlSetInt(0, unix.TIOCSCTTY, 0); err != nil {
		return fmt.Errorf("set controlling tty: %w", err)
	}
	if bindConsole {
		if err := mountConsole(console.slavePath); err != nil {
			return err
		}
	}
	return nil
}

type terminalConsole struct {
	master    *os.File
	slave     *os.File
	slavePath string
}

func openTerminalConsole() (*terminalConsole, error) {
	master, slave, err := pty.Open()
	if err != nil {
		return nil, fmt.Errorf("open pty: %w", err)
	}
	slavePath, err := os.Readlink(filepath.Join("/proc/self/fd", fmt.Sprint(slave.Fd())))
	if err != nil {
		master.Close()
		slave.Close()
		return nil, fmt.Errorf("read pty slave path: %w", err)
	}
	return &terminalConsole{
		master:    master,
		slave:     slave,
		slavePath: slavePath,
	}, nil
}

func (c *terminalConsole) close() {
	c.slave.Close()
	c.master.Close()
}

func (c *terminalConsole) configureStdio() error {
	for fd := 0; fd <= 2; fd++ {
		if err := unix.Dup3(int(c.slave.Fd()), fd, 0); err != nil {
			return fmt.Errorf("dup pty slave to fd %d: %w", fd, err)
		}
	}
	return nil
}

func writeConsoleFD(file *os.File) error {
	return writeConsoleFDTo(fdWriter(3), file)
}

func writeConsoleFDTo(w io.Writer, file *os.File) error {
	fd := int(file.Fd())
	if fd <= 0 || fd > 1<<31-1 {
		return fmt.Errorf("invalid console fd %d", fd)
	}
	var buf [4]byte
	binary.NativeEndian.PutUint32(buf[:], uint32(fd))
	if _, err := w.Write(buf[:]); err != nil {
		return fmt.Errorf("write console fd: %w", err)
	}
	return nil
}

func waitForConsoleAck() error {
	return readConsoleAck(fdReader(4))
}

func readConsoleAck(r io.Reader) error {
	buf := make([]byte, len(vmexecAckConsole))
	if _, err := io.ReadFull(r, buf); err != nil {
		return fmt.Errorf("read console ack: %w", err)
	}
	if string(buf) != vmexecAckConsole {
		return fmt.Errorf("invalid console ack %q", string(buf))
	}
	return nil
}
