//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"strings"
	"testing"
)

func TestReadConsoleAck(t *testing.T) {
	if err := readConsoleAck(strings.NewReader(vmexecAckConsole)); err != nil {
		t.Fatal(err)
	}
	if err := readConsoleAck(strings.NewReader("Nope")); err == nil {
		t.Fatal("readConsoleAck accepted wrong ack")
	}
	if err := readConsoleAck(strings.NewReader("Ack")); err == nil {
		t.Fatal("readConsoleAck accepted short ack")
	}
}

func TestWriteConsoleFD(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	var buf bytes.Buffer
	if err := writeConsoleFDTo(&buf, w); err != nil {
		t.Fatal(err)
	}
	if got := int(binary.NativeEndian.Uint32(buf.Bytes())); got != int(w.Fd()) {
		t.Fatalf("fd = %d, want %d", got, w.Fd())
	}
}
