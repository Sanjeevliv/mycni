package routing

import (
	"errors"
	"fmt"
	"net"
)

const (
	DefaultVXLANName = "mycni.vxlan"
	DefaultVXLANVNI  = 1
	DefaultVXLANPort = 4789
)

// VXLANConfig holds configuration options for the VXLAN routing backend.
type VXLANConfig struct {
	Name string
	VNI  int
	Port int
	MTU  int
}

// VXLANBackend programs an L2-over-UDP VXLAN overlay across cluster nodes.
type VXLANBackend struct {
	cfg        VXLANConfig
	vxlanIndex int
	vtepMAC    net.HardwareAddr
}

// NewVXLANBackend creates a VXLANBackend with defaults applied for unset fields.
func NewVXLANBackend(cfg VXLANConfig) *VXLANBackend {
	if cfg.Name == "" {
		cfg.Name = DefaultVXLANName
	}
	if cfg.VNI <= 0 {
		cfg.VNI = DefaultVXLANVNI
	}
	if cfg.Port <= 0 {
		cfg.Port = DefaultVXLANPort
	}
	if cfg.MTU <= 0 {
		cfg.MTU = DefaultVXLANMTU
	}
	return &VXLANBackend{cfg: cfg}
}

// Name returns the routing backend identifier.
func (v *VXLANBackend) Name() string {
	return "vxlan"
}

// NewBackend instantiates the requested routing backend ("direct" or "vxlan").
func NewBackend(name string, mtu int) (Backend, error) {
	switch name {
	case "", "direct":
		return NewDirectBackend(), nil
	case "vxlan":
		return NewVXLANBackend(VXLANConfig{MTU: mtu}), nil
	default:
		return nil, fmt.Errorf("unsupported routing backend %q: must be \"direct\" or \"vxlan\"", name)
	}
}

// PeerVXLANParams validates a peer NodeInfo and extracts its VXLAN dataplane parameters.
// When the peer has not yet published a VTEP MAC annotation, ready is false and err is nil.
func PeerVXLANParams(peer NodeInfo) (vtepIP net.IP, vtepMAC net.HardwareAddr, nodeIP net.IP, ready bool, err error) {
	if peer.PodCIDR == nil || peer.NodeIP == nil || peer.NodeIP.To4() == nil {
		return nil, nil, nil, false, errors.New("peer PodCIDR and IPv4 NodeIP are required")
	}
	if len(peer.VtepMAC) == 0 {
		return nil, nil, nil, false, nil
	}
	vtepIP = VtepIP(peer.PodCIDR)
	if vtepIP == nil {
		return nil, nil, nil, false, errors.New("invalid peer PodCIDR for VTEP IP derivation")
	}
	return vtepIP, peer.VtepMAC, peer.NodeIP.To4(), true, nil
}
