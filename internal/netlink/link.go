//go:build linux

package netlink

import (
	"fmt"
	"net"

	"github.com/jsimonetti/rtnetlink"
	"golang.org/x/sys/unix"
)

// LinkSet applies link state and optional MTU to a network interface by name.
func (s *Session) LinkSet(name string, up bool, mtu *uint32) error {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return fmt.Errorf("interface %s: %w", name, err)
	}
	return s.conn.Link.Set(linkSetMessage(uint32(iface.Index), up, mtu))
}

// LinkSetUp brings a network interface up by name.
func (s *Session) LinkSetUp(name string) error {
	return s.LinkSet(name, true, nil)
}

func linkSetMessage(index uint32, up bool, mtu *uint32) *rtnetlink.LinkMessage {
	flags := uint32(0)
	if up {
		flags = unix.IFF_UP
	}
	msg := &rtnetlink.LinkMessage{
		Family: unix.AF_UNSPEC,
		Index:  index,
		Flags:  flags,
		Change: ^uint32(0),
	}
	if mtu != nil {
		msg.Attributes = &rtnetlink.LinkAttributes{MTU: *mtu}
	}
	return msg
}

// LinkSetMTU sets the MTU of a network interface.
func (s *Session) LinkSetMTU(name string, mtu uint32) error {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return fmt.Errorf("interface %s: %w", name, err)
	}
	return s.conn.Link.Set(&rtnetlink.LinkMessage{
		Family: unix.AF_UNSPEC,
		Index:  uint32(iface.Index),
		Attributes: &rtnetlink.LinkAttributes{
			MTU: mtu,
		},
	})
}
