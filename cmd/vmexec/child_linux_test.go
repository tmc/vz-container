//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func TestWriteChildPID(t *testing.T) {
	var buf bytes.Buffer
	if err := writeChildPID(&buf, 123); err != nil {
		t.Fatal(err)
	}
	if got := int(binary.NativeEndian.Uint32(buf.Bytes())); got != 123 {
		t.Fatalf("pid = %d, want 123", got)
	}
	if err := writeChildPID(&buf, 0); err == nil {
		t.Fatal("writeChildPID accepted zero pid")
	}
}

func TestReadPIDAck(t *testing.T) {
	if err := readPIDAck(strings.NewReader(vmexecAckPID)); err != nil {
		t.Fatal(err)
	}
	if err := readPIDAck(strings.NewReader("Nope")); err == nil {
		t.Fatal("readPIDAck accepted wrong ack")
	}
	if err := readPIDAck(strings.NewReader("Ack")); err == nil {
		t.Fatal("readPIDAck accepted short ack")
	}
}
