package netcfg

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// DNSListen returns where the DNS forwarder has to listen. Only the first
// address is essential.
func DNSListen() []string {
	return []string{fmt.Sprintf("127.0.0.1:%d", DNSPort), fmt.Sprintf("[::1]:%d", DNSPort)}
}

// NoSuchAddress reports that a listener failed because the address does not
// belong to this computer.
func NoSuchAddress(err error) bool { return errors.Is(err, syscall.EADDRNOTAVAIL) }

// AllowIncoming has nothing to do here: our table does not filter incoming
// connections, and a firewall that the user set up is theirs to change.
func AllowIncoming(bool) error { return nil }

var resolvedSet bool

// SetSystemDNS points systemd-resolved at the forwarder. The firewall redirect
// covers every other setup.
func SetSystemDNS(on bool) {
	if on {
		for _, c := range [][]string{{"dns", Dev, DNSListen()[0]}, {"domain", Dev, "~."},
			{"dnsovertls", Dev, "no"}, {"dnssec", Dev, "no"}, {"llmnr", Dev, "no"}, {"mdns", Dev, "no"}} {
			exec.Command("resolvectl", c...).Run()
		}
	} else if resolvedSet {
		exec.Command("resolvectl", "revert", Dev).Run()
	}
	resolvedSet = on
	exec.Command("resolvectl", "flush-caches").Run()
}

// TunnelDNS returns the VPN's name servers where openvpn sets them on the
// adapter. Here it only passes them to the up script.
func TunnelDNS() []string { return nil }

// SystemDNS reads the resolvers the network handed out.
func SystemDNS() []string {
	for _, f := range []string{"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf"} {
		data, _ := os.ReadFile(f)
		var l []string
		for line := range strings.Lines(string(data)) {
			if w := strings.Fields(line); len(w) >= 2 && w[0] == "nameserver" {
				if a, err := netip.ParseAddr(w[1]); err == nil && !a.IsLoopback() {
					l = append(l, w[1])
				}
			}
		}
		if len(l) > 0 {
			return l
		}
	}
	return nil
}

// OtherVPN names a foreign tunnel that already carries the default route.
func OtherVPN() string {
	out, _ := exec.Command("ip", "-4", "route", "show", "default").Output()
	line, _, _ := strings.Cut(string(out), "\n")
	f := strings.Fields(line)
	i := slices.Index(f, "dev")
	if i < 0 || i+1 >= len(f) || f[i+1] == Dev {
		return ""
	}
	dir := "/sys/class/net/" + f[i+1]
	ue, _ := os.ReadFile(dir + "/uevent")
	if _, err := os.Stat(dir + "/tun_flags"); err == nil || strings.Contains(string(ue), "DEVTYPE=wireguard") {
		return f[i+1]
	}
	return ""
}

// Traffic returns the bytes received and sent through the tunnel.
func Traffic() (rx, tx uint64) {
	data, _ := os.ReadFile("/proc/net/dev")
	for l := range strings.Lines(string(data)) {
		if name, rest, ok := strings.Cut(l, ":"); ok && strings.TrimSpace(name) == Dev {
			if f := strings.Fields(rest); len(f) > 8 {
				rx, _ = strconv.ParseUint(f[0], 10, 64)
				tx, _ = strconv.ParseUint(f[8], 10, 64)
			}
		}
	}
	return
}

// TunnelExists reports whether the tunnel device is there.
func TunnelExists() bool {
	_, err := net.InterfaceByName(Dev)
	return err == nil
}

// Prepare, AddServers and Watch have work to do on Windows only.
func Prepare(string) error          { return nil }
func AddServers([]netip.Addr) error { return nil }
func Watch(func())                  {}

// SetDevice and Physical matter on Windows only.
func SetDevice(string)             {}
func Physical([]netip.Addr) string { return "" }

// CoreDev is the device of the V2Ray core.
const CoreDev = Dev

// Cleanup removes leftovers of a daemon that did not exit cleanly.
func Cleanup() {
	Clear()
	exec.Command("iw", "dev", "oi-ap0", "del").Run()
}
