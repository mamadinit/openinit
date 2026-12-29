// Package apps applies rules to selected programs.
//
// On Linux it gives the firewall a set of cgroups that contain exactly the
// processes of these programs. Windows cannot route by program, so there it
// takes their connections over and dials out on the right interface.
package apps

import "net/netip"

type Options struct {
	Root     string // Linux: cgroup2 mount point
	Base     string // Linux: our own cgroup, relative to Root
	OnChange func(scopes []string)
	// Direct reports whether an address is exempt from the VPN. Windows only.
	Direct func(netip.Addr) bool
}

func New(o Options) *Tracker { return &Tracker{Options: o} }
