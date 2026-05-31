//go:build linux

package netlink

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestLinkSetMessage(t *testing.T) {
	mtu := uint32(1500)
	tests := []struct {
		name        string
		up          bool
		mtu         *uint32
		wantFlags   uint32
		wantMTU     uint32
		wantHasAttr bool
	}{
		{name: "up", up: true, wantFlags: unix.IFF_UP},
		{name: "down"},
		{name: "up with mtu", up: true, mtu: &mtu, wantFlags: unix.IFF_UP, wantMTU: mtu, wantHasAttr: true},
		{name: "down with mtu", mtu: &mtu, wantMTU: mtu, wantHasAttr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := linkSetMessage(7, tt.up, tt.mtu)
			if msg.Index != 7 {
				t.Fatalf("Index = %d, want 7", msg.Index)
			}
			if msg.Flags != tt.wantFlags {
				t.Fatalf("Flags = %#x, want %#x", msg.Flags, tt.wantFlags)
			}
			if msg.Change != ^uint32(0) {
				t.Fatalf("Change = %#x, want all bits", msg.Change)
			}
			if gotHasAttr := msg.Attributes != nil; gotHasAttr != tt.wantHasAttr {
				t.Fatalf("Attributes present = %v, want %v", gotHasAttr, tt.wantHasAttr)
			}
			if tt.wantHasAttr && msg.Attributes.MTU != tt.wantMTU {
				t.Fatalf("MTU = %d, want %d", msg.Attributes.MTU, tt.wantMTU)
			}
		})
	}
}
