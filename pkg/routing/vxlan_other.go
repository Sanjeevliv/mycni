//go:build !linux

package routing

import "errors"

// Init returns an unsupported error on non-Linux hosts.
func (v *VXLANBackend) Init(local NodeInfo) (NodeInfo, error) {
	return local, errors.New("vxlan routing is only supported on Linux")
}

// AddPeer returns an unsupported error on non-Linux hosts.
func (v *VXLANBackend) AddPeer(peer NodeInfo) error {
	return errors.New("vxlan routing is only supported on Linux")
}

// RemovePeer is a no-op on non-Linux hosts.
func (v *VXLANBackend) RemovePeer(peer NodeInfo) error {
	return nil
}
