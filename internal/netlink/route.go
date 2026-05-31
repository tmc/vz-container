//go:build linux

package netlink

import (
	"fmt"
	"net"

	"github.com/jsimonetti/rtnetlink"
	"golang.org/x/sys/unix"
)

// RouteAddDefault adds a default route via the named interface. If gateway is
// non-empty, the route uses it as the IPv4 gateway; otherwise it adds a
// link-scoped default route for the interface.
func (s *Session) RouteAddDefault(name, gateway string) error {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return fmt.Errorf("interface %s: %w", name, err)
	}
	msg, err := defaultRouteMessage(uint32(iface.Index), gateway)
	if err != nil {
		return err
	}
	return s.conn.Route.Add(msg)
}

func defaultRouteMessage(ifaceIndex uint32, gateway string) (*rtnetlink.RouteMessage, error) {
	attrs := rtnetlink.RouteAttributes{OutIface: ifaceIndex}
	scope := uint8(unix.RT_SCOPE_LINK)
	if gateway != "" {
		gw := net.ParseIP(gateway).To4()
		if gw == nil {
			return nil, fmt.Errorf("parse gateway %s", gateway)
		}
		attrs.Gateway = gw
		scope = uint8(unix.RT_SCOPE_UNIVERSE)
	}
	return &rtnetlink.RouteMessage{
		Family:     unix.AF_INET,
		DstLength:  0, // default route
		Table:      unix.RT_TABLE_MAIN,
		Protocol:   unix.RTPROT_BOOT,
		Scope:      scope,
		Type:       unix.RTN_UNICAST,
		Attributes: attrs,
	}, nil
}

// RouteAddLink adds a link-scoped route for the given destination CIDR
// via the named interface, optionally with a source IP.
func (s *Session) RouteAddLink(name, dstCIDR, srcIP string) error {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return fmt.Errorf("interface %s: %w", name, err)
	}

	_, dstNet, err := net.ParseCIDR(dstCIDR)
	if err != nil {
		return fmt.Errorf("parse dst %s: %w", dstCIDR, err)
	}

	ones, _ := dstNet.Mask.Size()
	outIdx := uint32(iface.Index)

	attrs := rtnetlink.RouteAttributes{
		Dst:      dstNet.IP,
		OutIface: outIdx,
	}
	if srcIP != "" {
		src := net.ParseIP(srcIP)
		if src == nil {
			return fmt.Errorf("parse src %s", srcIP)
		}
		attrs.Src = src
	}

	return s.conn.Route.Add(&rtnetlink.RouteMessage{
		Family:     unix.AF_INET,
		DstLength:  uint8(ones),
		Table:      unix.RT_TABLE_MAIN,
		Protocol:   unix.RTPROT_BOOT,
		Scope:      unix.RT_SCOPE_LINK,
		Type:       unix.RTN_UNICAST,
		Attributes: attrs,
	})
}
