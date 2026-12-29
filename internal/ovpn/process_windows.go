package ovpn

import (
	"net"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"openinit/internal/winproc"
)

func listenManagement(string) (net.Listener, []string, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	return ln, []string{"--management", "127.0.0.1", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)}, nil
}

// fromProcess checks who is at the other end. Any local program can connect to
// a TCP port, and this one is trusted with passwords.
func fromProcess(c net.Conn, pid int) bool {
	peer := c.RemoteAddr().(*net.TCPAddr).AddrPort()
	return winproc.TCPOwner(peer) == uint32(pid)
}

func platformArgs(dev string) []string {
	// Without this openvpn hands out the address over an emulated DHCP server,
	// which takes seconds and needs a running DHCP client.
	return []string{"--dev", "tun", "--dev-node", dev, "--ip-win32", "netsh"}
}

// hookCommand quotes for openvpn's own parser, where a backslash escapes.
func hookCommand(hook, file string) string {
	q := func(s string) string { return `"` + strings.ReplaceAll(s, `\`, `\\`) + `"` }
	return q(hook) + " up-hook " + q(file)
}

func processAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

func (p *Process) terminate() { p.send("signal SIGTERM") }
