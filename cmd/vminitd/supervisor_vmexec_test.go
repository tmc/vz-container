//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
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
	want := []string{"exec", "--parent-pid", "42", "--process-path", processPath}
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
	got, err := parseVMExecPID([]byte("123\n"), 99, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != 123 {
		t.Fatalf("pid = %d, want 123", got)
	}
	got, err = parseVMExecPID(nil, 99, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != 99 {
		t.Fatalf("fallback pid = %d, want 99", got)
	}
	if _, err := parseVMExecPID([]byte("bad"), 99, nil); err == nil {
		t.Fatal("parseVMExecPID accepted bad pid")
	}
	if _, err := parseVMExecPID(nil, 99, errors.New("read failed")); err == nil {
		t.Fatal("parseVMExecPID ignored read error")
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
