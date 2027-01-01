package mark

import (
	"errors"
	"math/bits"
	"net/netip"
	"strings"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/windows"
)

// Windows has no packet marks. A socket is tied to an interface instead, and
// the marks only say which one.
var physical4, physical6, tunnel atomic.Uint32

// SetInterfaces records the current interface indexes; 0 means none.
func SetInterfaces(phys4, phys6, tun uint32) {
	physical4.Store(phys4)
	physical6.Store(phys6)
	tunnel.Store(tun)
}

// Local returns the interface of a private address that is not behind the usual
// one, such as a virtual machine or a second network; 0 if there is none.
// The netcfg package provides it.
var Local = func(netip.Addr) uint32 { return 0 }

const (
	ipUnicastIf   = 31
	ipv6UnicastIf = 31
)

// Control returns a net.Dialer control function that sends the socket's
// traffic through the tunnel or the physical network.
func Control(mark int, _ string) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		v6 := strings.HasSuffix(network, "6")
		i4, i6 := physical4.Load(), physical6.Load()
		if mark&Mask == VPN {
			i4, i6 = tunnel.Load(), tunnel.Load()
			if i4 == 0 {
				return errors.New("the VPN is not connected")
			}
		} else if a, err := netip.ParseAddrPort(address); err == nil && a.Addr().Is4() && a.Addr().IsPrivate() {
			if i := Local(a.Addr()); i != 0 {
				i4 = i
			}
		}
		var serr error
		err := c.Control(func(fd uintptr) {
			h := windows.Handle(fd)
			if v6 {
				serr = windows.SetsockoptInt(h, windows.IPPROTO_IPV6, ipv6UnicastIf, int(i6))
				// A dual-stack socket needs the IPv4 option too. Others refuse it.
				windows.SetsockoptInt(h, windows.IPPROTO_IP, ipUnicastIf, int(bits.ReverseBytes32(i4)))
				return
			}
			serr = windows.SetsockoptInt(h, windows.IPPROTO_IP, ipUnicastIf, int(bits.ReverseBytes32(i4)))
		})
		return errors.Join(err, serr)
	}
}
