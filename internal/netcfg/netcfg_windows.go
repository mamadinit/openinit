package netcfg

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tailscale/wf"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"

	"openinit/internal/mark"
	"openinit/internal/policy"
)

const (
	Dev     = "openinit"       // name of our TAP adapter, which openvpn uses
	CoreDev = "openinit-v2ray" // adapter that the V2Ray core creates
	DNSPort = 53               // Windows cannot be given another port
	dnsIP   = "127.77.0.53"

	// Unusual metrics identify our routes, so that they can be found again
	// after a crash. They never decide anything: our routes win by being more
	// specific, or are meant to lose.
	directMetric = 4917
	tunnelMetric = 4918
)

type route struct {
	luid   winipcfg.LUID
	dst    netip.Prefix
	next   netip.Addr
	metric uint32
}

type gateway struct {
	luid  winipcfg.LUID
	index uint32
	next  netip.Addr
}

var (
	mu       sync.Mutex
	servers  []netip.Addr
	firewall *wf.Session
	current  *Plan
	permits  int // live rules added since the firewall was built
	sublayer wf.SublayerID
)

var device atomic.Value // the adapter in use: Dev or CoreDev

// SetDevice chooses the adapter for the next connection.
func SetDevice(name string) { device.Store(name) }

// Device returns the adapter in use.
func Device() string {
	if d, ok := device.Load().(string); ok {
		return d
	}
	return Dev
}

// Physical names the network adapter that leads to the internet, or to a server
// in a private network, which can be behind another one.
func Physical(servers []netip.Addr) string {
	tun, _, _ := tunnelLUID()
	for _, a := range servers {
		if r := local(a, tun); r != nil {
			if i, err := r.InterfaceLUID.Interface(); err == nil {
				return i.Alias()
			}
		}
	}
	g, ok := physical(windows.AF_INET, tun)
	if !ok {
		if g, ok = physical(windows.AF_INET6, tun); !ok {
			return ""
		}
	}
	i, err := g.luid.Interface()
	if err != nil {
		return ""
	}
	return i.Alias()
}

// ---- interfaces ----

var errMissing = errors.New("the openinit network adapter is missing")

// local returns the system's own route to a private address, if there is one
// besides the default route.
func local(a netip.Addr, tun winipcfg.LUID) (best *winipcfg.MibIPforwardRow2) {
	if !a.Is4() || !a.IsPrivate() {
		return nil
	}
	rows, _ := winipcfg.GetIPForwardTable2(windows.AF_INET)
	bits := 1
	for i := range rows {
		r := &rows[i]
		if p := r.DestinationPrefix.Prefix(); r.InterfaceLUID != tun && r.Metric != directMetric && p.Bits() > bits && p.Contains(a) {
			best, bits = r, p.Bits()
		}
	}
	return best
}

func init() {
	mark.Local = func(a netip.Addr) uint32 {
		tun, _, _ := tunnelLUID()
		if r := local(a, tun); r != nil {
			return r.InterfaceIndex
		}
		return 0
	}
}

func tunnelLUID() (winipcfg.LUID, uint32, error) { return adapter(Device()) }

func adapter(name string) (winipcfg.LUID, uint32, error) {
	ifs, err := winipcfg.GetAdaptersAddresses(windows.AF_UNSPEC, winipcfg.GAAFlagIncludeAllInterfaces)
	if err != nil {
		return 0, 0, err
	}
	for _, i := range ifs {
		if i.FriendlyName() == name {
			return i.LUID, max(i.IfIndex, i.IPv6IfIndex), nil
		}
	}
	return 0, 0, errMissing
}

// physical finds the default gateway outside our tunnel.
func physical(family winipcfg.AddressFamily, tun winipcfg.LUID) (gateway, bool) {
	rows, err := winipcfg.GetIPForwardTable2(family)
	if err != nil {
		return gateway{}, false
	}
	best, found := uint32(0), false
	var g gateway
	for i := range rows {
		r := &rows[i]
		if r.InterfaceLUID == tun || r.DestinationPrefix.Prefix().Bits() != 0 {
			continue
		}
		iface, err := r.InterfaceLUID.IPInterface(family)
		if err != nil || !iface.Connected {
			continue
		}
		if m := r.Metric + iface.Metric; !found || m < best {
			best, found = m, true
			g = gateway{r.InterfaceLUID, r.InterfaceIndex, r.NextHop.Addr().WithZone("")}
		}
	}
	return g, found
}

// nearby reports whether the system has its own route to a, more specific than
// the default one: a server on the local network, for example.
func nearby(a netip.Addr, tun winipcfg.LUID) bool {
	fam := winipcfg.AddressFamily(windows.AF_INET)
	if a.Is6() {
		fam = windows.AF_INET6
	}
	rows, _ := winipcfg.GetIPForwardTable2(fam)
	for i := range rows {
		r := &rows[i]
		if p := r.DestinationPrefix.Prefix(); r.InterfaceLUID != tun && r.Metric != directMetric && p.Bits() > 1 && p.Contains(a) {
			return true
		}
	}
	return false
}

// Prepare makes sure that our network adapter exists. openvpn is the path of
// openvpn.exe, whose tapctl.exe creates it.
func Prepare(openvpn string) error {
	if _, _, err := tunnelLUID(); err == nil {
		return nil
	}
	out, err := hidden(filepath.Join(filepath.Dir(openvpn), "tapctl.exe"), "create", "--hwid", `root\tap0901`, "--name", Dev).CombinedOutput()
	if err != nil {
		return fmt.Errorf("could not create the network adapter: %w: %s", err, strings.TrimSpace(string(out)))
	}
	for range 50 {
		if _, _, err = tunnelLUID(); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

func hidden(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	return c
}

// TunnelExists reports whether openvpn has the adapter open. The adapter itself
// is always there.
func TunnelExists() bool {
	l, _, err := tunnelLUID()
	if err != nil {
		return false
	}
	i, err := l.Interface()
	return err == nil && i.OperStatus == winipcfg.IfOperStatusUp
}

// waitAddress waits until the tunnel can be used. openvpn reports success a
// little before Windows has finished checking the address.
// stopForwarding makes Windows accept answers from the tunnel although the best
// route to their sender is another one, which is normal when only some sockets
// use the tunnel. An adapter that forwards drops them, and the V2Ray core
// creates it like that.
func stopForwarding(tun winipcfg.LUID) error {
	i, err := tun.IPInterface(windows.AF_INET)
	if err != nil || !i.ForwardingEnabled {
		return err
	}
	i.ForwardingEnabled = false
	return i.Set()
}

func waitAddress(tun winipcfg.LUID) error {
	for range 100 {
		rows, _ := winipcfg.GetUnicastIPAddressTable(windows.AF_UNSPEC)
		for i := range rows {
			a := rows[i].Address.Addr()
			if rows[i].InterfaceLUID == tun && !a.IsLinkLocalUnicast() && rows[i].DadState == winipcfg.DadStatePreferred {
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("the tunnel did not get its address")
}

func Traffic() (rx, tx uint64) {
	if l, _, err := tunnelLUID(); err == nil {
		if i, err := l.Interface(); err == nil {
			return i.InOctets, i.OutOctets
		}
	}
	return 0, 0
}

// OtherVPN names a foreign tunnel that already carries the default route.
func OtherVPN() string {
	tun, _, _ := tunnelLUID()
	g, ok := physical(windows.AF_INET, tun)
	if !ok {
		return ""
	}
	i, err := g.luid.Interface()
	if err != nil {
		return ""
	}
	switch i.Type {
	case winipcfg.IfTypePropVirtual, winipcfg.IfTypePPP, winipcfg.IfTypeTunnel:
		return i.Alias()
	}
	return ""
}

// ---- applying ----

// Apply installs firewall and routes. Rules go first, so that there is no
// moment without protection.
func (p Plan) Apply() error {
	mu.Lock()
	defer mu.Unlock()
	return p.apply()
}

// ApplyRoutes is part of Apply on Windows.
func (p Plan) ApplyRoutes() error { return nil }

func (p Plan) apply() error {
	tun, tunIndex, err := tunnelLUID()
	// The adapter of the V2Ray core is gone when the core is.
	if err != nil && !(p.Down && errors.Is(err, errMissing)) {
		return err
	}
	if p.Down {
		tunIndex = 0
	} else if err := waitAddress(tun); err != nil {
		return err
	}
	if !p.Down && (!p.Tunnel || p.OnlyListed) {
		if err := stopForwarding(tun); err != nil {
			return fmt.Errorf("adapter: %w", err)
		}
	}
	servers = unique(append(servers, p.Servers...))
	current = &p
	if err := p.applyFirewall(tun); err != nil {
		return fmt.Errorf("firewall: %w", err)
	}
	want, phys4, phys6 := p.routes(tun)
	mark.SetInterfaces(phys4.index, phys6.index, tunIndex)
	return setRoutes(want)
}

func unique(l []netip.Addr) []netip.Addr {
	slices.SortFunc(l, netip.Addr.Compare)
	return slices.Compact(l)
}

func host(a netip.Addr) netip.Prefix { return netip.PrefixFrom(a, a.BitLen()) }

// suspended reports that everything has to use the VPN for now: Internet
// Connection Sharing can only translate addresses towards one network.
func (p Plan) suspended() bool { return p.HotspotIf != "" && p.HotspotVPN }

func (p Plan) routes(tun winipcfg.LUID) (map[route]bool, gateway, gateway) {
	want := map[route]bool{}
	phys4, ok4 := physical(windows.AF_INET, tun)
	phys6, ok6 := physical(windows.AF_INET6, tun)
	direct := func(n netip.Prefix) {
		if n.Addr().Is4() && ok4 {
			want[route{phys4.luid, n, phys4.next, directMetric}] = true
		} else if n.Addr().Is6() && ok6 {
			want[route{phys6.luid, n, phys6.next, directMetric}] = true
		}
	}
	vpn := func(n netip.Prefix) {
		if p.Down {
			return
		}
		if n.Addr().Is4() && p.Gateway4.IsValid() {
			want[route{tun, n, p.Gateway4, tunnelMetric}] = true
		} else if n.Addr().Is6() && p.IPv6 && p.Gateway6.IsValid() {
			want[route{tun, n, p.Gateway6, tunnelMetric}] = true
		}
	}
	for _, a := range servers {
		if !nearby(a, tun) {
			direct(host(a))
		}
	}
	for _, n := range p.ExtraNets {
		vpn(n)
	}
	if !p.Tunnel || p.OnlyListed {
		// Sockets that are tied to the tunnel need a route there. Its metric
		// keeps everything else away.
		vpn(netip.MustParsePrefix("0.0.0.0/0"))
		vpn(netip.MustParsePrefix("::/0"))
	}
	if !p.Tunnel {
		return want, phys4, phys6
	}
	for _, n := range p.VPNNets {
		vpn(n)
	}
	for _, a := range p.VPNAddrs {
		vpn(host(a))
	}
	if !p.OnlyListed {
		for _, s := range []string{"0.0.0.0/1", "128.0.0.0/1", "::/1", "8000::/1"} {
			vpn(netip.MustParsePrefix(s))
		}
		if !p.suspended() {
			for _, n := range p.DirectNets {
				if n.Addr().Is4() || p.IPv6 {
					direct(n)
				}
			}
			for _, a := range p.DirectAddrs {
				if a.Is4() || p.IPv6 {
					direct(host(a))
				}
			}
		}
	}
	return want, phys4, phys6
}

// setRoutes compares with the real table, because Windows drops routes on its
// own when an interface goes down.
func setRoutes(want map[route]bool) error {
	have := map[route]bool{}
	for _, fam := range []winipcfg.AddressFamily{windows.AF_INET, windows.AF_INET6} {
		rows, err := winipcfg.GetIPForwardTable2(fam)
		if err != nil {
			return err
		}
		for i := range rows {
			w := &rows[i]
			if w.Metric != directMetric && w.Metric != tunnelMetric {
				continue
			}
			if k := (route{w.InterfaceLUID, w.DestinationPrefix.Prefix(), w.NextHop.Addr().WithZone(""), w.Metric}); want[k] {
				have[k] = true
			} else {
				w.Delete()
			}
		}
	}
	var missing []route
	for k := range want {
		if !have[k] {
			missing = append(missing, k)
		}
	}
	return addRoutes(missing)
}

func addRoutes(l []route) error {
	var first error
	for _, r := range l {
		err := r.luid.AddRoute(r.dst, r.next, r.metric)
		if err != nil && !errors.Is(err, windows.ERROR_OBJECT_ALREADY_EXISTS) && first == nil {
			first = fmt.Errorf("route %s via %s: %w", r.dst, r.next, err)
		}
	}
	return first
}

// AddServers keeps the VPN servers reachable outside the tunnel. It has to be
// called before openvpn contacts them.
func AddServers(addrs []netip.Addr) error {
	mu.Lock()
	defer mu.Unlock()
	servers = unique(append(servers, addrs...))
	return addDirect(addrs)
}

func addDirect(addrs []netip.Addr) error {
	tun, _, err := tunnelLUID()
	if err != nil && !errors.Is(err, errMissing) {
		return err
	}
	var l []route
	for _, a := range addrs {
		if nearby(a, tun) {
			continue
		}
		fam := winipcfg.AddressFamily(windows.AF_INET)
		if a.Is6() {
			fam = windows.AF_INET6
		}
		if g, ok := physical(fam, tun); ok {
			l = append(l, route{g.luid, host(a), g.next, directMetric})
		}
	}
	return addRoutes(l)
}

// AddAddrs adds addresses learned from DNS.
func AddAddrs(vpn bool, addrs []netip.Addr) error {
	mu.Lock()
	defer mu.Unlock()
	p := current
	if p == nil || !p.Tunnel {
		return nil
	}
	if vpn {
		p.VPNAddrs = append(p.VPNAddrs, addrs...)
		if !p.OnlyListed || p.Down {
			return nil
		}
		tun, _, err := tunnelLUID()
		if err != nil {
			return err
		}
		var l []route
		for _, a := range addrs {
			if a.Is4() && p.Gateway4.IsValid() {
				l = append(l, route{tun, host(a), p.Gateway4, tunnelMetric})
			} else if a.Is6() && p.IPv6 {
				l = append(l, route{tun, host(a), p.Gateway6, tunnelMetric})
			}
		}
		return addRoutes(l)
	}
	p.DirectAddrs = append(p.DirectAddrs, addrs...)
	if p.OnlyListed || p.suspended() {
		return nil
	}
	if permits++; permits > 200 { // fold the single rules into the main ones
		return p.apply()
	}
	var nets []netip.Prefix
	var usable []netip.Addr
	for _, a := range addrs {
		if a.Is4() || p.IPv6 {
			nets, usable = append(nets, host(a)), append(usable, a)
		}
	}
	return errors.Join(permitNets(firewall, "learned", nets), addDirect(usable))
}

// SetAppScopes tells the firewall which programs may bypass the VPN.
func SetAppScopes(paths []string) error {
	mu.Lock()
	defer mu.Unlock()
	if current == nil {
		return nil
	}
	current.AppScopes = paths
	if !current.Tunnel || current.OnlyListed {
		return nil
	}
	return current.apply()
}

// Clear removes everything this package installed.
func Clear() {
	mu.Lock()
	defer mu.Unlock()
	servers, current = nil, nil
	setRoutes(nil)
	if firewall != nil {
		firewall.Close()
		firewall = nil
	}
	mark.SetInterfaces(0, 0, 0)
}

// Cleanup removes leftovers of a daemon that did not exit cleanly. The
// firewall session needs none, Windows ends it with the process.
func Cleanup() {
	Clear()
	SetSystemDNS(false)
	AllowIncoming(false)
}

// Watch calls f when the physical network changes, e.g. after switching Wi-Fi.
func Watch(f func()) {
	var last [2]gateway
	for range time.Tick(2 * time.Second) {
		mu.Lock()
		active := current != nil
		mu.Unlock()
		if !active {
			last = [2]gateway{}
			continue
		}
		tun, _, err := tunnelLUID()
		if err != nil {
			continue
		}
		var now [2]gateway
		now[0], _ = physical(windows.AF_INET, tun)
		now[1], _ = physical(windows.AF_INET6, tun)
		if now != last && last != [2]gateway{} {
			f()
		}
		last = now
	}
}

// ---- firewall ----

// NoSuchAddress reports that a listener failed because the address does not
// belong to this computer.
func NoSuchAddress(err error) bool { return errors.Is(err, windows.WSAEADDRNOTAVAIL) }

const incomingRule = "openinit proxy"

// AllowIncoming lets devices in private networks through Windows Firewall to
// this program, or stops doing so. Windows never asks on behalf of a service.
func AllowIncoming(on bool) error {
	hidden("netsh", "advfirewall", "firewall", "delete", "rule", "name="+incomingRule).Run()
	if !on {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	out, err := hidden("netsh", "advfirewall", "firewall", "add", "rule", "name="+incomingRule, "dir=in", "action=allow",
		"program="+self, "profile=any", "remoteip=LocalSubnet,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

const (
	weightBlock  = 1
	weightPermit = 10
	weightNoDNS  = 20
	weightSelf   = 30
)

var connectLayers = map[string]wf.LayerID{"4": wf.LayerALEAuthConnectV4, "6": wf.LayerALEAuthConnectV6}

func newGUID() windows.GUID {
	g, err := windows.GenerateGUID()
	if err != nil {
		panic(err)
	}
	return g
}

func addRule(s *wf.Session, layer wf.LayerID, name string, weight uint64, action wf.Action, m ...*wf.Match) error {
	return s.AddRule(&wf.Rule{ID: wf.RuleID(newGUID()), Name: "openinit " + name, Layer: layer, Sublayer: sublayer,
		Weight: weight, Conditions: m, Action: action})
}

// permitNets allows connections to these networks outside the tunnel.
func permitNets(s *wf.Session, name string, nets []netip.Prefix) error {
	var by [2][]*wf.Match
	for _, n := range nets {
		i := 0
		if n.Addr().Is6() {
			i = 1
		}
		by[i] = append(by[i], &wf.Match{Field: wf.FieldIPRemoteAddress, Op: wf.MatchTypeEqual, Value: n})
	}
	for i, layer := range []wf.LayerID{wf.LayerALEAuthConnectV4, wf.LayerALEAuthConnectV6} {
		// Conditions on the same field are alternatives.
		for chunk := range slices.Chunk(by[i], 250) {
			if err := addRule(s, layer, name, weightPermit, wf.ActionPermit, chunk...); err != nil {
				return err
			}
		}
	}
	return nil
}

// applyFirewall installs the leak guard: while the whole system uses the VPN,
// a program may only connect through the tunnel or to exempt destinations.
func (p Plan) applyFirewall(tun winipcfg.LUID) error {
	old := firewall
	permits = 0
	if !p.Tunnel || p.OnlyListed {
		firewall = nil
		if old != nil {
			old.Close()
		}
		return nil
	}
	s, err := wf.New(&wf.Options{Name: "openinit", Description: "openinit leak guard", Dynamic: true})
	if err != nil {
		return err
	}
	sublayer = wf.SublayerID(newGUID())
	if err := p.fillFirewall(s, tun); err != nil {
		s.Close()
		return err
	}
	firewall = s
	if old != nil {
		old.Close()
	}
	return nil
}

func (p Plan) fillFirewall(s *wf.Session, tun winipcfg.LUID) error {
	if err := s.AddSublayer(&wf.Sublayer{ID: sublayer, Name: "openinit", Weight: 0xffff}); err != nil {
		return err
	}
	var own []string
	if self, err := os.Executable(); err == nil {
		own = append(own, self, filepath.Join(filepath.Dir(self), "mihomo.exe"))
	}
	own = append(own, OpenVPN())
	apps := func(name string, weight uint64, layer wf.LayerID, files []string) error {
		for _, f := range files {
			id, err := wf.AppID(f)
			if err != nil {
				continue // not installed any more
			}
			if err := addRule(s, layer, name, weight, wf.ActionPermit,
				&wf.Match{Field: wf.FieldALEAppID, Op: wf.MatchTypeEqual, Value: id}); err != nil {
				return err
			}
		}
		return nil
	}
	for _, layer := range connectLayers {
		if err := errors.Join(
			apps("self", weightSelf, layer, own),
			addRule(s, layer, "loopback", weightSelf, wf.ActionPermit,
				&wf.Match{Field: wf.FieldFlags, Op: wf.MatchTypeFlagsAllSet, Value: wf.ConditionFlagIsLoopback}),
			// Names must not be asked outside the tunnel, not even at the router.
			addRule(s, layer, "no DNS leaks", weightNoDNS, wf.ActionBlock,
				&wf.Match{Field: wf.FieldIPRemotePort, Op: wf.MatchTypeEqual, Value: uint16(53)}),
			apps("app", weightPermit, layer, p.AppScopes),
			addRule(s, layer, "block", weightBlock, wf.ActionBlock),
		); err != nil {
			return err
		}
		if tun == 0 {
			continue
		}
		if err := addRule(s, layer, "tunnel", weightSelf, wf.ActionPermit,
			&wf.Match{Field: wf.FieldIPLocalInterface, Op: wf.MatchTypeEqual, Value: uint64(tun)}); err != nil {
			return err
		}
	}
	var nets []netip.Prefix
	for _, n := range slices.Concat(policy.Private4, policy.Private6) {
		nets = append(nets, netip.MustParsePrefix(n))
	}
	if !p.suspended() {
		nets = append(nets, p.DirectNets...)
		for _, a := range p.DirectAddrs {
			nets = append(nets, host(a))
		}
	}
	return permitNets(s, "direct", nets)
}

// OpenVPN returns the path of openvpn.exe: next to us, or where its own
// installer puts it.
func OpenVPN() string {
	var dirs []string
	if self, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Join(filepath.Dir(self), "openvpn"))
	}
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\OpenVPN`, registry.QUERY_VALUE|registry.WOW64_64KEY); err == nil {
		if v, _, err := k.GetStringValue(""); err == nil {
			dirs = append(dirs, filepath.Join(v, "bin"))
		}
		k.Close()
	}
	dirs = append(dirs, filepath.Join(os.Getenv("ProgramFiles"), "OpenVPN", "bin"))
	for _, d := range dirs {
		if f := filepath.Join(d, "openvpn.exe"); fileExists(f) {
			return f
		}
	}
	return "openvpn.exe"
}

func fileExists(f string) bool {
	_, err := os.Stat(f)
	return err == nil
}

// ---- DNS ----

// DNSListen returns where the DNS forwarder has to listen.
func DNSListen() []string { return []string{dnsIP + ":53"} }

const (
	nrptLocal  = `SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig`
	nrptPolicy = `SOFTWARE\Policies\Microsoft\Windows NT\DNSClient\DnsPolicyConfig`
	nrptRule   = `{0b9ff1a5-7f0c-4d0e-9d6a-0e11a1700053}`
)

// SetSystemDNS adds a name resolution policy that sends every query to our
// forwarder, whatever the adapters say.
func SetSystemDNS(on bool) {
	for _, base := range []string{nrptLocal, nrptPolicy} {
		if !on {
			registry.DeleteKey(registry.LOCAL_MACHINE, base+`\`+nrptRule)
			continue
		}
		if base == nrptPolicy {
			// Windows ignores the local rules when group policy has any.
			k, err := registry.OpenKey(registry.LOCAL_MACHINE, base, registry.ENUMERATE_SUB_KEYS)
			if err != nil {
				continue
			}
			names, _ := k.ReadSubKeyNames(-1)
			k.Close()
			if len(names) == 0 {
				continue
			}
		}
		k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, base+`\`+nrptRule, registry.SET_VALUE)
		if err != nil {
			continue
		}
		k.SetDWordValue("Version", 2)
		k.SetStringsValue("Name", []string{"."})
		k.SetStringValue("GenericDNSServers", dnsIP)
		k.SetDWordValue("ConfigOptions", 8)
		k.Close()
	}
	if m, err := mgr.Connect(); err == nil {
		if s, err := m.OpenService("Dnscache"); err == nil {
			s.Control(svc.ParamChange)
			s.Close()
		}
		m.Disconnect()
	}
	windows.NewLazySystemDLL("dnsapi.dll").NewProc("DnsFlushResolverCache").Call()
}

// SystemDNS reads the resolvers the physical network handed out.
func SystemDNS() []string {
	tun, _, _ := tunnelLUID()
	var l []string
	for _, fam := range []winipcfg.AddressFamily{windows.AF_INET, windows.AF_INET6} {
		if g, ok := physical(fam, tun); ok {
			l = append(l, adapterDNS(g.luid)...)
		}
	}
	return l // the caller drops duplicates
}

// TunnelDNS returns the VPN's name servers. openvpn does not pass them to the
// up script on Windows; it sets them on the adapter before running it.
func TunnelDNS() []string {
	tun, _, err := tunnelLUID()
	if err != nil {
		return nil
	}
	return adapterDNS(tun)
}

func adapterDNS(luid winipcfg.LUID) []string {
	var l []string
	addrs, _ := luid.DNS()
	for _, a := range addrs {
		// fec0:: are placeholders Windows invents.
		if a = a.WithZone(""); !a.IsLoopback() && !strings.HasPrefix(a.String(), "fec0:") {
			l = append(l, a.String())
		}
	}
	return l
}
