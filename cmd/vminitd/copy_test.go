//go:build linux

package main

import (
	"io"
	"net"
	"os"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/tmc/vz-container/proto"
)

func TestCopyInVsockWritesFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	host, guest := net.Pipe()
	defer host.Close()

	restore := replaceDialHostVsock(func(port uint32) (net.Conn, error) {
		if port != 1234 {
			t.Fatalf("port = %d, want 1234", port)
		}
		return guest, nil
	})
	defer restore()

	stream := &copyServerStream{}
	errc := make(chan error, 1)
	go func() {
		errc <- NewSandboxServer(nil).Copy(&pb.CopyRequest{
			Direction:     pb.CopyRequest_COPY_IN,
			Path:          "out/file.txt",
			Mode:          0600,
			CreateParents: true,
			VsockPort:     1234,
		}, stream)
	}()

	if _, err := host.Write([]byte("copy in data")); err != nil {
		t.Fatalf("write host: %v", err)
	}
	if err := host.Close(); err != nil {
		t.Fatalf("close host: %v", err)
	}
	if err := <-errc; err != nil {
		t.Fatalf("Copy: %v", err)
	}

	data, err := os.ReadFile("out/file.txt")
	if err != nil {
		t.Fatalf("read copied file: %v", err)
	}
	if string(data) != "copy in data" {
		t.Fatalf("copied data = %q", data)
	}
	if len(stream.responses) != 1 || stream.responses[0].GetStatus() != pb.CopyResponse_COMPLETE {
		t.Fatalf("responses = %+v", stream.responses)
	}
}

func TestCopyOutVsockSendsMetadataAndFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("source.txt", []byte("copy out data"), 0644); err != nil {
		t.Fatal(err)
	}

	host, guest := net.Pipe()
	defer host.Close()

	restore := replaceDialHostVsock(func(port uint32) (net.Conn, error) {
		if port != 1235 {
			t.Fatalf("port = %d, want 1235", port)
		}
		return guest, nil
	})
	defer restore()

	datac := make(chan []byte, 1)
	errc := make(chan error, 1)
	go func() {
		data, err := io.ReadAll(host)
		if err != nil {
			errc <- err
			return
		}
		datac <- data
	}()

	stream := &copyServerStream{}
	if err := NewSandboxServer(nil).Copy(&pb.CopyRequest{
		Direction: pb.CopyRequest_COPY_OUT,
		Path:      "source.txt",
		VsockPort: 1235,
	}, stream); err != nil {
		t.Fatalf("Copy: %v", err)
	}

	select {
	case err := <-errc:
		t.Fatalf("read host: %v", err)
	case data := <-datac:
		if string(data) != "copy out data" {
			t.Fatalf("copied data = %q", data)
		}
	}
	if len(stream.responses) != 2 {
		t.Fatalf("response count = %d, want 2", len(stream.responses))
	}
	if stream.responses[0].GetStatus() != pb.CopyResponse_METADATA || stream.responses[0].GetTotalSize() != uint64(len("copy out data")) {
		t.Fatalf("metadata = %+v", stream.responses[0])
	}
	if stream.responses[1].GetStatus() != pb.CopyResponse_COMPLETE {
		t.Fatalf("complete = %+v", stream.responses[1])
	}
}

func replaceDialHostVsock(fn func(uint32) (net.Conn, error)) func() {
	old := dialHostVsock
	dialHostVsock = fn
	return func() {
		dialHostVsock = old
	}
}

type copyServerStream struct {
	grpc.ServerStream
	responses []*pb.CopyResponse
}

func (s *copyServerStream) Send(resp *pb.CopyResponse) error {
	s.responses = append(s.responses, resp)
	return nil
}
