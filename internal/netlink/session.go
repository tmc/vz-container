//go:build linux

// Package netlink provides native Linux netlink operations for
// network interface, address, and route management using rtnetlink.
package netlink

import (
	"fmt"

	"github.com/jsimonetti/rtnetlink"
)

// Session wraps an rtnetlink connection for performing network operations.
type Session struct {
	conn *rtnetlink.Conn
}

// Open creates a new netlink session.
func Open() (*Session, error) {
	conn, err := rtnetlink.Dial(nil)
	if err != nil {
		return nil, fmt.Errorf("rtnetlink dial: %w", err)
	}
	return &Session{conn: conn}, nil
}

// Close releases the netlink session resources.
func (s *Session) Close() error {
	return s.conn.Close()
}
