package main

import (
	"bytes"
	"testing"
)

func TestExecFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	if err := writeExecFrame(&buf, execFrameStdout, []byte("hello")); err != nil {
		t.Fatalf("writeExecFrame: %v", err)
	}

	typ, data, err := readExecFrame(&buf)
	if err != nil {
		t.Fatalf("readExecFrame: %v", err)
	}
	if typ != execFrameStdout {
		t.Fatalf("type = %d, want %d", typ, execFrameStdout)
	}
	if string(data) != "hello" {
		t.Fatalf("data = %q, want hello", data)
	}
}

func TestExecFrameEmptyPayload(t *testing.T) {
	var buf bytes.Buffer
	if err := writeExecFrame(&buf, execFrameCloseStdin, nil); err != nil {
		t.Fatalf("writeExecFrame: %v", err)
	}

	typ, data, err := readExecFrame(&buf)
	if err != nil {
		t.Fatalf("readExecFrame: %v", err)
	}
	if typ != execFrameCloseStdin {
		t.Fatalf("type = %d, want %d", typ, execFrameCloseStdin)
	}
	if len(data) != 0 {
		t.Fatalf("data length = %d, want 0", len(data))
	}
}
