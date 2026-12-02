//go:build linux

package routing

import (
	"errors"
	"fmt"
	"net"

	"github.com/vishvananda/netlink"
)

// EnsureDirectRoute adds or replaces an L3 route to a peer node's PodCIDR.
func EnsureDirectRoute(linkIndex int, dst *net.IPNet, gw net.IP) error {
	if dst == nil || gw == nil {
		return errors.New("destination CIDR and gateway IP are required")
	}
	return netlink.RouteReplace(&netlink.Route{
		LinkIndex: linkIndex,
		Dst:       dst,
		Gw:        gw.To4(),
		Protocol:  netlink.RouteProtocol(RouteProtocolMyCNI),
		Scope:     netlink.SCOPE_UNIVERSE,
	})
}

// DeleteDirectRoute removes the route for a given destination CIDR.
func DeleteDirectRoute(dst *net.IPNet) error {
	if dst == nil {
		return nil
	}
	routes, err := netlink.RouteList(nil, netlink.FAMILY_V4)
	if err != nil {
		return fmt.Errorf("failed to list routes: %w", err)
	}
	for _, r := range routes {
		if int(r.Protocol) == RouteProtocolMyCNI && r.Dst != nil && r.Dst.String() == dst.String() {
			rCopy := r
			_ = netlink.RouteDel(&rCopy)
		}
	}
	return nil
}

func findUnderlayLink(nodeIP net.IP) (netlink.Link, error) {
	links, err := netlink.LinkList()
	if err != nil {
		return nil, fmt.Errorf("failed to list links: %w", err)
	}

	if nodeIP != nil {
		for _, l := range links {
			if l.Attrs().Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, err := netlink.AddrList(l, netlink.FAMILY_V4)
			if err != nil {
				continue
			}
			for _, addr := range addrs {
				if addr.IP != nil && addr.IP.Equal(nodeIP) {
					return l, nil
				}
			}
		}
	}

	routes, err := netlink.RouteList(nil, netlink.FAMILY_V4)
	if err == nil {
		for _, r := range routes {
			if r.Dst == nil || r.Dst.String() == "0.0.0.0/0" {
				link, err := netlink.LinkByIndex(r.LinkIndex)
				if err == nil {
					return link, nil
				}
			}
		}
	}

	return nil, fmt.Errorf("unable to find underlay link for node IP %v", nodeIP)
}

// Init discovers the underlay interface used for direct peer routes.
func (d *DirectBackend) Init(local NodeInfo) (NodeInfo, error) {
	link, err := findUnderlayLink(local.NodeIP)
	if err != nil {
		return local, fmt.Errorf("direct backend init failed: %w", err)
	}
	d.linkIndex = link.Attrs().Index
	return local, nil
}

// AddPeer installs or updates a direct L3 route to the peer's PodCIDR via its NodeIP.
func (d *DirectBackend) AddPeer(peer NodeInfo) error {
	if d.linkIndex == 0 {
		return errors.New("direct backend not initialized")
	}
	return EnsureDirectRoute(d.linkIndex, peer.PodCIDR, peer.NodeIP)
}

// RemovePeer deletes the direct L3 route for the peer's PodCIDR.
func (d *DirectBackend) RemovePeer(peer NodeInfo) error {
	return DeleteDirectRoute(peer.PodCIDR)
}
