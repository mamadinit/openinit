// Package netcfg installs the routing and firewall state that steers traffic.
//
// On Linux that is one nftables table plus policy routing rules. On Windows it
// is a set of routes, a dynamic WFP session and a DNS policy rule. In both
// cases nothing that belongs to the system is modified, so removing what was
// added restores it completely.
package netcfg

import "net/netip"

// Plan is the complete desired state.
type Plan struct {
	Dev        string
	Tunnel     bool // steer the whole system, not just marked sockets
	OnlyListed bool // default is direct; listed apps and domains use the VPN
	IPv6       bool // the VPN carries IPv6
	Down       bool // the tunnel is gone and the kill switch holds

	DirectNets, VPNNets   []netip.Prefix // public ranges
	ExtraNets             []netip.Prefix // private ranges behind the VPN
	DirectAddrs, VPNAddrs []netip.Addr   // learned from DNS

	// Linux: cgroups of the listed apps, relative to the cgroup root.
	// Windows: their executables.
	AppScopes []string

	// Next hops inside the tunnel and the VPN servers. Only Windows needs them;
	// Linux routes by packet mark.
	Gateway4, Gateway6 netip.Addr
	Servers            []netip.Addr

	HotspotIf  string // empty when no hotspot is running
	HotspotVPN bool
}
