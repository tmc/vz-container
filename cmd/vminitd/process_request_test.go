package main

import (
	"errors"
	"testing"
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
				if !errors.Is(err, errRootProcessNotImplemented) {
					t.Fatalf("requiredContainerID() error = %v, want %v", err, errRootProcessNotImplemented)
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
