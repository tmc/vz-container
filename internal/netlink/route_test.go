//go:build linux

package netlink

import (
	"net"
	"testing"

	"golang.org/x/sys/unix"
)

func TestDefaultRouteMessage(t *testing.T) {
	tests := []struct {
		name      string
		iface     uint32
		gateway   string
		wantScope uint8
		wantGW    net.IP
		wantErr   bool
	}{
		{
			name:      "gateway",
			iface:     2,
			gateway:   "192.168.64.1",
			wantScope: unix.RT_SCOPE_UNIVERSE,
			wantGW:    net.IPv4(192, 168, 64, 1).To4(),
		},
		{
			name:      "link scoped",
			iface:     3,
			wantScope: unix.RT_SCOPE_LINK,
		},
		{
			name:    "bad gateway",
			iface:   2,
			gateway: "not-an-ip",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg, err := defaultRouteMessage(tt.iface, tt.gateway)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("defaultRouteMessage succeeded")
				}
				return
			}
			if err != nil {
				t.Fatalf("defaultRouteMessage: %v", err)
			}
			if msg.Attributes.OutIface != tt.iface {
				t.Fatalf("OutIface = %d, want %d", msg.Attributes.OutIface, tt.iface)
			}
			if msg.Scope != tt.wantScope {
				t.Fatalf("Scope = %d, want %d", msg.Scope, tt.wantScope)
			}
			if string(msg.Attributes.Gateway) != string(tt.wantGW) {
				t.Fatalf("Gateway = %v, want %v", msg.Attributes.Gateway, tt.wantGW)
			}
		})
	}
}
