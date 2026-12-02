//go:build linux

package routing

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"

	"github.com/vishvananda/netlink"
)

// Init ensures the local VXLAN VTEP interface exists, has its /32 VTEP IP, and is UP.
func (v *VXLANBackend) Init(local NodeInfo) (NodeInfo, error) {
	if local.NodeIP == nil || local.NodeIP.To4() == nil {
		return local, errors.New("local IPv4 NodeIP is required for VXLAN init")
	}
	vtepIP := VtepIP(local.PodCIDR)
	if vtepIP == nil {
		return local, errors.New("valid local IPv4 PodCIDR is required for VXLAN init")
	}

	underlay, err := findUnderlayLink(local.NodeIP)
	if err != nil {
		return local, fmt.Errorf("vxlan backend init failed: %w", err)
	}

	localIP4 := local.NodeIP.To4()
	desired := &netlink.Vxlan{
		LinkAttrs: netlink.LinkAttrs{
			Name: v.cfg.Name,
			MTU:  v.cfg.MTU,
		},
		VxlanId:      v.cfg.VNI,
		VtepDevIndex: underlay.Attrs().Index,
		SrcAddr:      localIP4,
		Port:         v.cfg.Port,
		Learning:     false,
	}

	if existing, err := netlink.LinkByName(v.cfg.Name); err == nil {
		ex, ok := existing.(*netlink.Vxlan)
		matches := ok &&
			ex.VxlanId == desired.VxlanId &&
			ex.Port == desired.Port &&
			ex.VtepDevIndex == desired.VtepDevIndex &&
			ex.SrcAddr != nil && ex.SrcAddr.Equal(desired.SrcAddr) &&
			!ex.Learning
		if !matches {
			if err := netlink.LinkDel(existing); err != nil {
				return local, fmt.Errorf("failed to delete mismatched VXLAN link %q: %w", v.cfg.Name, err)
			}
			if err := netlink.LinkAdd(desired); err != nil {
				return local, fmt.Errorf("failed to create VXLAN link %q: %w", v.cfg.Name, err)
			}
		}
	} else {
		if err := netlink.LinkAdd(desired); err != nil {
			return local, fmt.Errorf("failed to create VXLAN link %q: %w", v.cfg.Name, err)
		}
	}

	link, err := netlink.LinkByName(v.cfg.Name)
	if err != nil {
		return local, fmt.Errorf("failed to retrieve VXLAN link %q: %w", v.cfg.Name, err)
	}

	if link.Attrs().MTU != v.cfg.MTU {
		if err := netlink.LinkSetMTU(link, v.cfg.MTU); err != nil {
			return local, fmt.Errorf("failed to set MTU on VXLAN link %q: %w", v.cfg.Name, err)
		}
	}

	vtepAddrNet := &net.IPNet{IP: vtepIP, Mask: net.CIDRMask(32, 32)}
	if err := ensureVTEPAddress(link, vtepAddrNet); err != nil {
		return local, err
	}

	if err := netlink.LinkSetUp(link); err != nil {
		return local, fmt.Errorf("failed to set VXLAN link %q UP: %w", v.cfg.Name, err)
	}

	link, err = netlink.LinkByName(v.cfg.Name)
	if err != nil {
		return local, fmt.Errorf("failed to refresh VXLAN link %q: %w", v.cfg.Name, err)
	}

	v.vxlanIndex = link.Attrs().Index
	v.vtepMAC = link.Attrs().HardwareAddr
	local.VtepMAC = link.Attrs().HardwareAddr
	return local, nil
}

func ensureVTEPAddress(link netlink.Link, vtepNet *net.IPNet) error {
	addrs, err := netlink.AddrList(link, netlink.FAMILY_V4)
	if err != nil {
		return fmt.Errorf("failed to list addresses on %q: %w", link.Attrs().Name, err)
	}
	for _, addr := range addrs {
		if addr.IP != nil && addr.IP.Equal(vtepNet.IP) && addr.Mask.String() == vtepNet.Mask.String() {
			return nil
		}
	}
	if err := netlink.AddrAdd(link, &netlink.Addr{IPNet: vtepNet}); err != nil &&
		!os.IsExist(err) && !errors.Is(err, syscall.EEXIST) {
		return fmt.Errorf("failed to add VTEP address %v to %q: %w", vtepNet, link.Attrs().Name, err)
	}
	return nil
}

// AddPeer programs static ARP, bridge FDB, and an onlink route for a remote VXLAN peer.
func (v *VXLANBackend) AddPeer(peer NodeInfo) error {
	if v.vxlanIndex == 0 {
		return errors.New("vxlan backend not initialized")
	}
	vtepIP, vtepMAC, nodeIP, ready, err := PeerVXLANParams(peer)
	if err != nil {
		return err
	}
	if !ready {
		return nil
	}

	if err := netlink.NeighSet(&netlink.Neigh{
		LinkIndex:    v.vxlanIndex,
		State:        netlink.NUD_PERMANENT,
		Type:         syscall.RTN_UNICAST,
		IP:           vtepIP,
		HardwareAddr: vtepMAC,
	}); err != nil {
		return fmt.Errorf("failed to set static ARP for %s on %s: %w", vtepIP, v.cfg.Name, err)
	}

	if err := netlink.NeighSet(&netlink.Neigh{
		LinkIndex:    v.vxlanIndex,
		Family:       syscall.AF_BRIDGE,
		State:        netlink.NUD_PERMANENT,
		Flags:        netlink.NTF_SELF,
		IP:           nodeIP,
		HardwareAddr: vtepMAC,
	}); err != nil {
		return fmt.Errorf("failed to set FDB entry for %s (%s) on %s: %w", vtepMAC, nodeIP, v.cfg.Name, err)
	}

	if err := netlink.RouteReplace(&netlink.Route{
		LinkIndex: v.vxlanIndex,
		Scope:     netlink.SCOPE_UNIVERSE,
		Dst:       peer.PodCIDR,
		Gw:        vtepIP,
		Flags:     int(netlink.FLAG_ONLINK),
		Protocol:  netlink.RouteProtocol(RouteProtocolMyCNI),
	}); err != nil {
		return fmt.Errorf("failed to replace VXLAN route %s via %s: %w", peer.PodCIDR, vtepIP, err)
	}

	return nil
}

// RemovePeer cleans up the route, FDB entry, and static ARP entry for a removed peer.
func (v *VXLANBackend) RemovePeer(peer NodeInfo) error {
	if v.vxlanIndex == 0 || peer.PodCIDR == nil {
		return nil
	}

	if err := DeleteDirectRoute(peer.PodCIDR); err != nil {
		return err
	}

	if len(peer.VtepMAC) > 0 && peer.NodeIP != nil && peer.NodeIP.To4() != nil {
		if err := ignoreNotFound(netlink.NeighDel(&netlink.Neigh{
			LinkIndex:    v.vxlanIndex,
			Family:       syscall.AF_BRIDGE,
			State:        netlink.NUD_PERMANENT,
			Flags:        netlink.NTF_SELF,
			IP:           peer.NodeIP.To4(),
			HardwareAddr: peer.VtepMAC,
		})); err != nil {
			return fmt.Errorf("failed to delete FDB entry for %s: %w", peer.VtepMAC, err)
		}
	}

	if vtepIP := VtepIP(peer.PodCIDR); vtepIP != nil {
		if err := ignoreNotFound(netlink.NeighDel(&netlink.Neigh{
			LinkIndex:    v.vxlanIndex,
			State:        netlink.NUD_PERMANENT,
			Type:         syscall.RTN_UNICAST,
			IP:           vtepIP,
			HardwareAddr: peer.VtepMAC,
		})); err != nil {
			return fmt.Errorf("failed to delete ARP entry for %s: %w", vtepIP, err)
		}
	}

	return nil
}

func ignoreNotFound(err error) error {
	if err == nil || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
