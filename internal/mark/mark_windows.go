package mark

import (
	"errors"
	"math/bits"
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

const (
	ipUnicastIf   = 31
	ipv6UnicastIf = 31
)

// Control returns a net.Dialer control function that sends the socket's
// traffic through the tunnel or the physical network.
func Control(mark int, _ string) func(network, address string, c syscall.RawConn) error {
	return func(network, _ string, c syscall.RawConn) error {
		v6 := strings.HasSuffix(network, "6")
		i4, i6 := physical4.Load(), physical6.Load()
		if mark&Mask == VPN {
			i4, i6 = tunnel.Load(), tunnel.Load()
			if i4 == 0 {
				return errors.New("the VPN is not connected")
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
