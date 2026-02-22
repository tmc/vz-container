//go:build linux

package netlink

import (
	"fmt"
	"net"

	"github.com/jsimonetti/rtnetlink"
	"golang.org/x/sys/unix"
)

// AddrAdd adds an IPv4 address (in CIDR notation) to the named interface.
func (s *Session) AddrAdd(name, cidr string) error {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return fmt.Errorf("interface %s: %w", name, err)
	}

	ip, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return fmt.Errorf("parse cidr %s: %w", cidr, err)
	}

	ones, _ := ipNet.Mask.Size()

	family := uint8(unix.AF_INET)
	if ip.To4() == nil {
		family = unix.AF_INET6
	}

	return s.conn.Address.New(&rtnetlink.AddressMessage{
		Family:       family,
		PrefixLength: uint8(ones),
		Index:        uint32(iface.Index),
		Attributes: &rtnetlink.AddressAttributes{
			Address: ip,
			Local:   ip,
		},
	})
}
