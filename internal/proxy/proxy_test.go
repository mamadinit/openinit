package proxy

import (
	"context"
	"net"
	"net/netip"
	"testing"
)

func TestAllowed(t *testing.T) {
	local := context.Background()
	remote := context.WithValue(local, remoteKey{}, true)
	for _, a := range []string{"127.0.0.1", "127.77.0.53", "::1", "0.0.0.0", "::", "::ffff:127.0.0.1"} {
		if allowed(local, netip.MustParseAddr(a)) || allowed(remote, netip.MustParseAddr(a)) {
			t.Errorf("%s can be reached through the proxy", a)
		}
	}
	if a := netip.MustParseAddr("93.184.216.34"); !allowed(local, a) || !allowed(remote, a) {
		t.Error("a site cannot be reached")
	}
	own, _ := net.InterfaceAddrs()
	for _, n := range own {
		if i, ok := n.(*net.IPNet); ok && !i.IP.IsLoopback() {
			a, _ := netip.AddrFromSlice(i.IP)
			if allowed(remote, a) {
				t.Errorf("another device can reach %s, which is this machine", a)
			}
			if !allowed(local, a) {
				t.Errorf("this machine cannot reach %s", a)
			}
		}
	}
}
