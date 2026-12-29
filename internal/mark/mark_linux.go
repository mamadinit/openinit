package mark

import "syscall"

// Control returns a net.Dialer control function that marks the socket and,
// when dev is set, binds it to that interface.
func Control(mark int, dev string) func(network, address string, c syscall.RawConn) error {
	return func(_, _ string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_MARK, mark)
			if serr == nil && dev != "" {
				serr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, dev)
			}
		})
		if err != nil {
			return err
		}
		return serr
	}
}
