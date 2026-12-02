//go:build !linux

package routing

import (
	"errors"
	"net"
)

func EnsureDirectRoute(linkIndex int, dst *net.IPNet, gw net.IP) error {
	return errors.New("routing is only supported on Linux")
}

func DeleteDirectRoute(dst *net.IPNet) error {
	return nil
}

// Init returns an unsupported error on non-Linux hosts.
func (d *DirectBackend) Init(local NodeInfo) (NodeInfo, error) {
	return local, errors.New("direct routing is only supported on Linux")
}

// AddPeer returns an unsupported error on non-Linux hosts.
func (d *DirectBackend) AddPeer(peer NodeInfo) error {
	return errors.New("direct routing is only supported on Linux")
}

// RemovePeer is a no-op on non-Linux hosts.
func (d *DirectBackend) RemovePeer(peer NodeInfo) error {
	return nil
}
