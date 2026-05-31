//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestVMExecProcessJSON(t *testing.T) {
	config := []byte(`{"ociVersion":"1.0.2","process":{"args":["/bin/sh"],"env":["A=B"]}}`)
	got, err := vmexecProcessJSON(config, true)
	if err != nil {
		t.Fatal(err)
	}
	var process struct {
		Args []string `json:"args"`
		Env  []string `json:"env"`
	}
	if err := json.Unmarshal(got, &process); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(process.Args, []string{"/bin/sh"}) {
		t.Fatalf("args = %#v, want %#v", process.Args, []string{"/bin/sh"})
	}
	if !reflect.DeepEqual(process.Env, []string{"A=B"}) {
		t.Fatalf("env = %#v, want %#v", process.Env, []string{"A=B"})
	}
}

func TestWriteVMExecSpecInit(t *testing.T) {
	dir := t.TempDir()
	proc := &ManagedProcess{
		ID:            "ctr",
		ContainerID:   "ctr",
		Configuration: []byte(`{"process":{"args":["/bin/init"]}}`),
	}
	want := []string{"run", "--bundle-path", dir}
	got, err := writeVMExecSpec(dir, proc, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
		t.Fatal(err)
	}
}

func TestWriteVMExecSpecExec(t *testing.T) {
	dir := t.TempDir()
	proc := &ManagedProcess{
		ID:            "exec1",
		ContainerID:   "ctr",
		Configuration: []byte(`{"process":{"args":["/bin/date"]}}`),
		FullOCI:       true,
	}
	processPath := filepath.Join(dir, "process.json")
	want := []string{"exec", "--parent-pid", "42", "--process-path", processPath, "--rootfs-path", "/rootfs"}
	got, err := writeVMExecSpec(dir, proc, 42)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
	data, err := os.ReadFile(processPath)
	if err != nil {
		t.Fatal(err)
	}
	var process struct {
		Args []string `json:"args"`
	}
	if err := json.Unmarshal(data, &process); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(process.Args, []string{"/bin/date"}) {
		t.Fatalf("args = %#v, want %#v", process.Args, []string{"/bin/date"})
	}
}

func TestWriteVMExecSpecExecNeedsParent(t *testing.T) {
	proc := &ManagedProcess{ID: "exec1", ContainerID: "ctr"}
	if _, err := writeVMExecSpec(t.TempDir(), proc, 0); err == nil {
		t.Fatal("writeVMExecSpec succeeded, want error")
	}
}

func TestParseVMExecPID(t *testing.T) {
	var data [4]byte
	binary.NativeEndian.PutUint32(data[:], uint32(123))
	got, err := readVMExecPID(bytes.NewReader(data[:]))
	if err != nil {
		t.Fatal(err)
	}
	if got != 123 {
		t.Fatalf("pid = %d, want 123", got)
	}
	binary.NativeEndian.PutUint32(data[:], 0)
	if _, err := readVMExecPID(bytes.NewReader(data[:])); err == nil {
		t.Fatal("readVMExecPID accepted zero pid")
	}
	if _, err := readVMExecPID(bytes.NewReader([]byte{1})); err == nil {
		t.Fatal("readVMExecPID accepted short read")
	}
}

func TestAckVMExecPID(t *testing.T) {
	var buf bytes.Buffer
	if err := ackVMExecPID(&buf); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != vmexecAckPID {
		t.Fatalf("ack = %q, want %q", got, vmexecAckPID)
	}
}

func TestReadVMExecTTYFD(t *testing.T) {
	var data [4]byte
	binary.NativeEndian.PutUint32(data[:], uint32(7))
	got, err := readVMExecTTYFD(bytes.NewReader(data[:]))
	if err != nil {
		t.Fatal(err)
	}
	if got != 7 {
		t.Fatalf("tty fd = %d, want 7", got)
	}
	binary.NativeEndian.PutUint32(data[:], 0)
	if _, err := readVMExecTTYFD(bytes.NewReader(data[:])); err == nil {
		t.Fatal("readVMExecTTYFD accepted zero fd")
	}
}

func TestAckVMExecTTY(t *testing.T) {
	var buf bytes.Buffer
	if err := ackVMExecTTY(&buf); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != vmexecAckTTY {
		t.Fatalf("ack = %q, want %q", got, vmexecAckTTY)
	}
}

func TestReadVMExecError(t *testing.T) {
	if err := readVMExecError(strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	if err := readVMExecError(strings.NewReader("boom\n")); err == nil {
		t.Fatal("readVMExecError accepted error output")
	}
}

func TestReceiveRuntimeConsole(t *testing.T) {
	listener, path, err := listenRuntimeConsole(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	sendFile, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	defer sendFile.Close()

	errCh := make(chan error, 1)
	go func() {
		conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			errCh <- err
			return
		}
		defer conn.Close()
		_, _, err = conn.WriteMsgUnix([]byte{0}, unix.UnixRights(int(sendFile.Fd())), nil)
		errCh <- err
	}()

	got, err := receiveRuntimeConsole(listener)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
	if got.Fd() == sendFile.Fd() {
		t.Fatalf("received original fd %d, want duplicated fd", got.Fd())
	}
}
