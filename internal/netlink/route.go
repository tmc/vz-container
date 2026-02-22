//go:build linux

package netlink

import (
	"fmt"
	"net"

	"github.com/jsimonetti/rtnetlink"
	"golang.org/x/sys/unix"
)

// RouteAddDefault adds a default route via the given gateway IP.
func (s *Session) RouteAddDefault(gateway string) error {
	gw := net.ParseIP(gateway)
	if gw == nil {
		return fmt.Errorf("parse gateway %s", gateway)
	}

	return s.conn.Route.Add(&rtnetlink.RouteMessage{
		Family:    unix.AF_INET,
		DstLength: 0, // default route
		Table:     unix.RT_TABLE_MAIN,
		Protocol:  unix.RTPROT_BOOT,
		Scope:     unix.RT_SCOPE_UNIVERSE,
		Type:      unix.RTN_UNICAST,
		Attributes: rtnetlink.RouteAttributes{
			Gateway: gw,
		},
	})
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
