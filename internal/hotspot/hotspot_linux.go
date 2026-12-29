package hotspot

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"openinit/internal/netcfg"
)

const (
	nm       = "org.freedesktop.NetworkManager"
	nmPath   = dbus.ObjectPath("/org/freedesktop/NetworkManager")
	apIf     = "oi-ap0"
	connName = "openinit-hotspot"
)

type access struct {
	name   string
	addr   netip.Addr
	bus    *dbus.Conn
	active dbus.ObjectPath
	made   bool // we created the interface
}

func (h *access) Interface() string   { return h.name }
func (h *access) Address() netip.Addr { return h.addr }
func (h *access) Share(bool) error    { return nil }

func get[T any](bus *dbus.Conn, path dbus.ObjectPath, prop string) (T, error) {
	var zero T
	v, err := bus.Object(nm, path).GetProperty(prop)
	if err != nil {
		return zero, err
	}
	t, ok := v.Value().(T)
	if !ok {
		return zero, fmt.Errorf("unexpected type for %s", prop)
	}
	return t, nil
}

// wifi returns the first Wi-Fi device NetworkManager manages.
func wifi(bus *dbus.Conn) (path dbus.ObjectPath, name string, busy bool, err error) {
	var devs []dbus.ObjectPath
	if err = bus.Object(nm, nmPath).Call(nm+".GetDevices", 0).Store(&devs); err != nil {
		return "", "", false, fmt.Errorf("NetworkManager is not available: %w", err)
	}
	for _, d := range devs {
		if t, _ := get[uint32](bus, d, nm+".Device.DeviceType"); t != 2 {
			continue
		}
		state, _ := get[uint32](bus, d, nm+".Device.State")
		n, _ := get[string](bus, d, nm+".Device.Interface")
		if state < 20 || n == apIf { // unmanaged
			continue
		}
		return d, n, state >= 40, nil
	}
	return "", "", false, errors.New("no usable Wi-Fi adapter was found; is Wi-Fi turned on?")
}

var channelRe = regexp.MustCompile(`channel (\d+) \((\d+) MHz\)`)

// Start runs an access point through NetworkManager.
func Start(bus *dbus.Conn, o Options) (Hotspot, error) {
	if err := Validate(o); err != nil {
		return nil, err
	}
	dev, name, busy, err := wifi(bus)
	if err != nil {
		return nil, err
	}
	h := &access{name: name, bus: bus}
	w := map[string]dbus.Variant{
		"ssid": dbus.MakeVariant([]byte(o.SSID)),
		"mode": dbus.MakeVariant("ap"),
	}
	switch o.Band {
	case "5":
		w["band"] = dbus.MakeVariant("a")
	default:
		w["band"] = dbus.MakeVariant("bg")
	}
	if busy {
		// The adapter is a client of another network: add a second, virtual
		// interface on the same channel instead of dropping that connection.
		out, _ := exec.Command("iw", "dev", name, "info").Output()
		m := channelRe.FindSubmatch(out)
		if m == nil {
			return nil, errors.New("could not read the current Wi-Fi channel")
		}
		ch, _ := strconv.Atoi(string(m[1]))
		mhz, _ := strconv.Atoi(string(m[2]))
		w["band"] = dbus.MakeVariant("bg")
		if mhz > 3000 {
			w["band"] = dbus.MakeVariant("a")
		}
		w["channel"] = dbus.MakeVariant(uint32(ch))
		if err := h.addInterface(name); err != nil {
			return nil, err
		}
		if dev, err = h.waitDevice(); err != nil {
			h.Stop()
			return nil, err
		}
	}
	settings := map[string]map[string]dbus.Variant{
		"connection": {
			"id": dbus.MakeVariant(connName), "type": dbus.MakeVariant("802-11-wireless"),
			"autoconnect": dbus.MakeVariant(false),
		},
		"802-11-wireless": w,
		"802-11-wireless-security": {
			"key-mgmt": dbus.MakeVariant("wpa-psk"), "psk": dbus.MakeVariant(o.Password),
			"proto": dbus.MakeVariant([]string{"rsn"}), "pairwise": dbus.MakeVariant([]string{"ccmp"}),
			"group": dbus.MakeVariant([]string{"ccmp"}), "pmf": dbus.MakeVariant(int32(1)),
		},
		"ipv4": {"method": dbus.MakeVariant("shared")},
		"ipv6": {"method": dbus.MakeVariant("disabled")},
	}
	// Volatile and bound to us: nothing is written to disk and the hotspot
	// cannot outlive the daemon.
	opts := map[string]dbus.Variant{"persist": dbus.MakeVariant("volatile"),
		"bind-activation": dbus.MakeVariant("dbus-client")}
	var conn dbus.ObjectPath
	var result map[string]dbus.Variant
	err = bus.Object(nm, nmPath).Call(nm+".AddAndActivateConnection2", 0, settings, dev, dbus.ObjectPath("/"), opts).
		Store(&conn, &h.active, &result)
	if err == nil {
		err = h.waitActive()
	}
	if err != nil {
		h.Stop()
		if busy {
			err = fmt.Errorf("%w. The adapter may not allow a hotspot on the channel of the Wi-Fi network it is connected to; "+
				"disconnect Wi-Fi or use a cable and try again", err)
		}
		return nil, err
	}
	h.allow(true)
	return h, nil
}

func (h *access) addInterface(parent string) error {
	exec.Command("iw", "dev", apIf, "del").Run()
	i, err := net.InterfaceByName(parent)
	if err != nil {
		return err
	}
	mac := append(net.HardwareAddr{}, i.HardwareAddr...)
	mac[0] = mac[0]&^1 | 2 // locally administered
	mac[len(mac)-1] ^= 0x55
	out, err := exec.Command("iw", "dev", parent, "interface", "add", apIf, "type", "__ap", "addr", mac.String()).CombinedOutput()
	if err != nil {
		return fmt.Errorf("the Wi-Fi adapter cannot run a hotspot while connected: %s", strings.TrimSpace(string(out)))
	}
	h.name, h.made = apIf, true
	return nil
}

func (h *access) waitDevice() (dbus.ObjectPath, error) {
	for range 40 {
		var p dbus.ObjectPath
		if h.bus.Object(nm, nmPath).Call(nm+".GetDeviceByIpIface", 0, apIf).Store(&p) == nil {
			if st, _ := get[uint32](h.bus, p, nm+".Device.State"); st >= 30 {
				return p, nil
			} else if st == 10 {
				h.bus.Object(nm, p).SetProperty(nm+".Device.Managed", dbus.MakeVariant(true))
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return "", errors.New("NetworkManager did not accept the hotspot interface")
}

func (h *access) waitActive() error {
	for range 150 {
		st, err := get[uint32](h.bus, h.active, nm+".Connection.Active.State")
		if err != nil || st >= 3 {
			return errors.New("NetworkManager could not start the hotspot")
		}
		if st == 2 {
			if i, err := net.InterfaceByName(h.name); err == nil {
				addrs, _ := i.Addrs()
				for _, a := range addrs {
					if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() {
						h.addr = p.Addr()
						return nil
					}
				}
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("the hotspot did not start in time")
}

// Alive reports whether NetworkManager still runs the hotspot.
func (h *access) Alive() bool {
	st, err := get[uint32](h.bus, h.active, nm+".Connection.Active.State")
	return err == nil && st == 2
}

func (h *access) Stop() {
	h.allow(false)
	if h.active != "" && h.active != "/" {
		h.bus.Object(nm, nmPath).Call(nm+".DeactivateConnection", 0, h.active)
	}
	if h.made {
		exec.Command("iw", "dev", apIf, "del").Run()
	}
}

// allow lets the hotspot through firewalls that drop forwarded traffic by
// default, as Docker and ufw do.
func (h *access) allow(on bool) {
	if h.name == "" {
		return
	}
	for _, r := range [][]string{
		{"FORWARD", "-i", h.name},
		{"FORWARD", "-o", h.name, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED"},
		{"INPUT", "-i", h.name, "-p", "udp", "-m", "multiport", "--dports", fmt.Sprintf("53,67,%d", netcfg.DNSPort)},
		{"INPUT", "-i", h.name, "-p", "tcp", "-m", "multiport", "--dports", fmt.Sprintf("53,%d", netcfg.DNSPort)},
	} {
		rest := append(r[1:], "-m", "comment", "--comment", "openinit", "-j", "ACCEPT")
		for i := 0; i < 5 && exec.Command("iptables", append([]string{"-w", "-D", r[0]}, rest...)...).Run() == nil; i++ {
		}
		if on {
			exec.Command("iptables", append([]string{"-w", "-I", r[0]}, rest...)...).Run()
		}
	}
}

var stationRe = regexp.MustCompile(`(?m)^Station ([0-9a-f:]{17}) `)

// Clients lists the devices that are connected right now.
func (h *access) Clients() []Client {
	out, _ := exec.Command("iw", "dev", h.name, "station", "dump").Output()
	leases, _ := os.ReadFile("/var/lib/NetworkManager/dnsmasq-" + h.name + ".leases")
	return parseClients(string(out), string(leases))
}

func parseClients(stations, leases string) []Client {
	list := []Client{}
	for _, m := range stationRe.FindAllStringSubmatch(stations, -1) {
		c := Client{MAC: m[1]}
		for l := range strings.Lines(leases) {
			if f := strings.Fields(l); len(f) >= 4 && f[1] == c.MAC {
				c.IP = f[2]
				if f[3] != "*" {
					c.Name = f[3]
				}
			}
		}
		list = append(list, c)
	}
	return list
}
