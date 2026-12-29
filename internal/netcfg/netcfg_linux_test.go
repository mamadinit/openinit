package netcfg

import (
	"net/netip"
	"os"
	"testing"

	"openinit/internal/policy"
)

// Run with: unshare -Urn --map-root-user go test ./internal/netcfg
func TestKernelAcceptsEveryPlan(t *testing.T) {
	if os.Geteuid() != 0 || os.Getenv("OPENINIT_NETNS_TEST") == "" {
		t.Skip("needs a private network namespace")
	}
	run("", "ip", "link", "set", "lo", "up")
	if err := run("", "ip", "tuntap", "add", "dev", "openinit0", "mode", "tun"); err != nil {
		t.Fatal(err)
	}
	run("", "ip", "link", "set", "openinit0", "up")
	pol := policy.New(true, nil, nil, nil, "")
	for i := 0; i < 64; i++ {
		p := Plan{Dev: "openinit0", Tunnel: i&1 != 0, OnlyListed: i&2 != 0, IPv6: i&4 != 0, HotspotVPN: i&8 != 0,
			DirectNets:  append(pol.Iran4, pol.Iran6...),
			ExtraNets:   []netip.Prefix{netip.MustParsePrefix("10.77.0.0/16")},
			DirectAddrs: []netip.Addr{netip.MustParseAddr("1.2.3.4"), netip.MustParseAddr("2001:db8::1")}}
		p.Down = i&32 != 0
		if i&16 != 0 {
			p.HotspotIf = "wlan9"
		}
		if err := p.Apply(); err != nil {
			t.Fatalf("plan %d: %v", i, err)
		}
		if err := p.ApplyRoutes(); err != nil {
			t.Fatalf("plan %d routes: %v", i, err)
		}
	}
	if err := AddAddrs(true, []netip.Addr{netip.MustParseAddr("5.6.7.8")}); err != nil {
		t.Error(err)
	}
	if err := SetAppScopes(nil); err != nil {
		t.Error(err)
	}
	Clear()
	Clear()
}
