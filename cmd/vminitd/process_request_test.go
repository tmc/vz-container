package main

import (
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRequiredContainerID(t *testing.T) {
	empty := ""
	containerID := "ctr"
	tests := []struct {
		name    string
		id      *string
		want    string
		wantErr bool
	}{
		{name: "missing", wantErr: true},
		{name: "empty", id: &empty},
		{name: "container", id: &containerID, want: containerID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := requiredContainerID(tt.id)
			if tt.wantErr {
				if code := status.Code(err); code != codes.InvalidArgument {
					t.Fatalf("requiredContainerID() code = %v, want %v", code, codes.InvalidArgument)
				}
				if msg := status.Convert(err).Message(); msg != rootProcessNotImplemented {
					t.Fatalf("requiredContainerID() message = %q, want %q", msg, rootProcessNotImplemented)
				}
				return
			}
			if err != nil {
				t.Fatalf("requiredContainerID() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("requiredContainerID() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestProcessStatusError(t *testing.T) {
	err := processStatusError(fmt.Errorf("wrap: %w", processErrorf(codes.NotFound, "container ctr not found")))
	if code := status.Code(err); code != codes.NotFound {
		t.Fatalf("processStatusError code = %v, want %v", code, codes.NotFound)
	}
	if got, want := status.Convert(err).Message(), "wrap: container ctr not found"; got != want {
		t.Fatalf("processStatusError message = %q, want %q", got, want)
	}
}
