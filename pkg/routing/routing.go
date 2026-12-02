package routing

import (
	"net"

	corev1 "k8s.io/api/core/v1"
)

const (
	RouteProtocolMyCNI = 77
	AnnotationVtepMAC  = "mycni.io/vtep-mac"
	DefaultMTU         = 1500
	VXLANOverhead      = 50
	DefaultVXLANMTU    = DefaultMTU - VXLANOverhead
)

// NodeInfo holds networking metadata for a cluster node.
type NodeInfo struct {
	Name    string
	NodeIP  net.IP
	PodCIDR *net.IPNet
	VtepMAC net.HardwareAddr
}

// Backend defines the cross-node routing programming interface.
type Backend interface {
	Name() string
	Init(local NodeInfo) (NodeInfo, error)
	AddPeer(peer NodeInfo) error
	RemovePeer(peer NodeInfo) error
}

// VtepIP returns the IPv4 network address of podCIDR used as the node VTEP IP.
func VtepIP(podCIDR *net.IPNet) net.IP {
	if podCIDR == nil || podCIDR.IP == nil {
		return nil
	}
	ip4 := podCIDR.IP.Mask(podCIDR.Mask).To4()
	if ip4 == nil {
		return nil
	}
	cp := make(net.IP, net.IPv4len)
	copy(cp, ip4)
	return cp
}

// ExtractNodeInfo extracts NodeInfo from a Kubernetes v1.Node.
func ExtractNodeInfo(node *corev1.Node) (NodeInfo, bool) {
	if node == nil || node.Spec.PodCIDR == "" {
		return NodeInfo{}, false
	}
	_, podCIDR, err := net.ParseCIDR(node.Spec.PodCIDR)
	if err != nil || podCIDR == nil {
		return NodeInfo{}, false
	}
	podCIDR.IP = podCIDR.IP.Mask(podCIDR.Mask).To4()
	if podCIDR.IP == nil {
		return NodeInfo{}, false
	}

	var vtepMAC net.HardwareAddr
	if rawMAC := node.Annotations[AnnotationVtepMAC]; rawMAC != "" {
		if parsed, macErr := net.ParseMAC(rawMAC); macErr == nil {
			vtepMAC = parsed
		}
	}

	for _, addr := range node.Status.Addresses {
		if addr.Type == corev1.NodeInternalIP {
			if ip := net.ParseIP(addr.Address); ip != nil && ip.To4() != nil {
				return NodeInfo{
					Name:    node.Name,
					NodeIP:  ip.To4(),
					PodCIDR: podCIDR,
					VtepMAC: vtepMAC,
				}, true
			}
		}
	}
	return NodeInfo{}, false
}

// DirectBackend programs direct L3 kernel routes to peer PodCIDRs via node InternalIPs.
type DirectBackend struct {
	linkIndex int
}

// NewDirectBackend returns a new DirectBackend instance.
func NewDirectBackend() *DirectBackend {
	return &DirectBackend{}
}

// Name returns the routing backend identifier.
func (d *DirectBackend) Name() string {
	return "direct"
}
