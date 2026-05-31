package main

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/tmc/vz-container/proto"
)

func TestAgentCopyInUsesVsockCopyRPC(t *testing.T) {
	host, guest := net.Pipe()
	defer guest.Close()

	stream := &copyStreamClient{}
	client := &copySandboxClient{stream: stream}
	agent := &AgentClient{
		client: client,
		listenCopy: func(port uint32) (copyListener, error) {
			return &recordingCopyListener{conn: host}, nil
		},
	}

	gotc := make(chan []byte, 1)
	sentComplete := false
	stream.recv = func() (*pb.CopyResponse, error) {
		if sentComplete {
			return nil, io.EOF
		}
		data, err := io.ReadAll(guest)
		if err != nil {
			return nil, err
		}
		gotc <- data
		sentComplete = true
		return &pb.CopyResponse{Status: pb.CopyResponse_COMPLETE}, nil
	}

	err := agent.CopyInWith(context.Background(), "/tmp/file", CopyInOptions{
		Mode:          0600,
		CreateParents: true,
	}, strings.NewReader("copy data"))
	if err != nil {
		t.Fatalf("CopyInWith: %v", err)
	}

	req := client.req
	if req.GetDirection() != pb.CopyRequest_COPY_IN {
		t.Fatalf("direction = %v, want COPY_IN", req.GetDirection())
	}
	if req.GetPath() != "/tmp/file" || req.GetMode() != 0600 || !req.GetCreateParents() || req.GetVsockPort() == 0 {
		t.Fatalf("request = %+v", req)
	}
	if string(<-gotc) != "copy data" {
		t.Fatalf("copied data mismatch")
	}
}

func TestAgentCopyOutUsesVsockCopyRPC(t *testing.T) {
	host, guest := net.Pipe()
	defer guest.Close()

	stream := &copyStreamClient{}
	client := &copySandboxClient{stream: stream}
	agent := &AgentClient{
		client: client,
		listenCopy: func(port uint32) (copyListener, error) {
			return &recordingCopyListener{conn: host}, nil
		},
	}

	recv := 0
	stream.recv = func() (*pb.CopyResponse, error) {
		switch recv {
		case 0:
			recv++
			go func() {
				_, _ = guest.Write([]byte("guest data"))
				_ = guest.Close()
			}()
			return &pb.CopyResponse{
				Status:    pb.CopyResponse_METADATA,
				TotalSize: uint64(len("guest data")),
			}, nil
		case 1:
			recv++
			return &pb.CopyResponse{Status: pb.CopyResponse_COMPLETE}, nil
		default:
			return nil, io.EOF
		}
	}

	var got string
	err := agent.CopyOutTo(context.Background(), "/tmp/file", func(info CopyOutInfo, r io.Reader) error {
		if info.Archive || info.TotalSize != uint64(len("guest data")) || info.Name != "file" {
			t.Fatalf("info = %+v", info)
		}
		data, err := io.ReadAll(r)
		got = string(data)
		return err
	})
	if err != nil {
		t.Fatalf("CopyOutTo: %v", err)
	}

	req := client.req
	if req.GetDirection() != pb.CopyRequest_COPY_OUT {
		t.Fatalf("direction = %v, want COPY_OUT", req.GetDirection())
	}
	if req.GetPath() != "/tmp/file" || req.GetVsockPort() == 0 {
		t.Fatalf("request = %+v", req)
	}
	if got != "guest data" {
		t.Fatalf("copied data = %q, want guest data", got)
	}
}

func TestAgentCopyControlReturnsRPCError(t *testing.T) {
	stream := &copyStreamClient{
		recv: func() (*pb.CopyResponse, error) {
			return nil, status.Error(codes.NotFound, "copy: path not found")
		},
	}
	agent := &AgentClient{client: &copySandboxClient{stream: stream}}

	err := agent.copyControl(context.Background(), &pb.CopyRequest{Direction: pb.CopyRequest_COPY_OUT}, nil)
	if code := status.Code(err); code != codes.NotFound {
		t.Fatalf("copyControl code = %v, want %v (err=%v)", code, codes.NotFound, err)
	}
}

type copySandboxClient struct {
	pb.SandboxContextClient
	req    *pb.CopyRequest
	stream pb.SandboxContext_CopyClient
	err    error
}

func (c *copySandboxClient) Copy(ctx context.Context, req *pb.CopyRequest, opts ...grpc.CallOption) (pb.SandboxContext_CopyClient, error) {
	c.req = req
	return c.stream, c.err
}

type copyStreamClient struct {
	grpc.ClientStream
	recv func() (*pb.CopyResponse, error)
}

func (c *copyStreamClient) Recv() (*pb.CopyResponse, error) {
	return c.recv()
}

type recordingCopyListener struct {
	conn net.Conn
}

func (l *recordingCopyListener) Accept() (net.Conn, error) {
	return l.conn, nil
}

func (l *recordingCopyListener) Close() error {
	if l.conn != nil {
		return l.conn.Close()
	}
	return nil
}
