package netcfg

import (
	"bytes"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"sync"

	"openinit/internal/mark"
	"openinit/internal/policy"
)

const (
	Dev        = "openinit0"
	Table      = "openinit"
	tableVPN   = "51880" // default route through the tunnel
	tableExtra = "51881" // private networks the server announced
	DNSPort    = 15353
)

var rulePrefs = []string{"5200", "5201", "5205", "5206", "5215"}

var mu sync.Mutex

func run(stdin, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(out.String())
		if len(msg) > 400 {
			msg = msg[:400]
		}
		return fmt.Errorf("%s: %w: %s", name, err, msg)
	}
	return nil
}

func writeSet[T fmt.Stringer](b *strings.Builder, name, typ, flags string, all []T, keep func(T) bool) {
	fmt.Fprintf(b, " set %s {\n  type %s\n%s", name, typ, flags)
	var e []string
	for _, x := range all {
		if keep(x) {
			e = append(e, x.String())
		}
	}
	if len(e) > 0 {
		fmt.Fprintf(b, "  elements = { %s }\n", strings.Join(e, ", "))
	}
	b.WriteString(" }\n")
}

// Ruleset renders the nftables table. App rules live in their own chain,
// which SetAppScopes fills.
func (p Plan) Ruleset() string {
	var b strings.Builder
	f := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	isVPN := fmt.Sprintf("meta mark & 0x%x == 0x%x", mark.Mask, mark.VPN)
	isDirect := fmt.Sprintf("meta mark 0x%x", mark.Direct) // openinit's own sockets already have the right source
	dns := "meta l4proto { tcp, udp } th dport 53"

	f("add table inet %s\ndelete table inet %s\ntable inet %s {", Table, Table, Table)
	interval := "  flags interval\n  auto-merge\n"
	net4 := func(x netip.Prefix) bool { return x.Addr().Is4() }
	net6 := func(x netip.Prefix) bool { return !x.Addr().Is4() }
	writeSet(&b, "directnet4", "ipv4_addr", interval, p.DirectNets, net4)
	writeSet(&b, "directnet6", "ipv6_addr", interval, p.DirectNets, net6)
	writeSet(&b, "vpnnet4", "ipv4_addr", interval, p.VPNNets, net4)
	writeSet(&b, "vpnnet6", "ipv6_addr", interval, p.VPNNets, net6)
	writeSet(&b, "direct4", "ipv4_addr", "", p.DirectAddrs, netip.Addr.Is4)
	writeSet(&b, "direct6", "ipv6_addr", "", p.DirectAddrs, netip.Addr.Is6)
	writeSet(&b, "vpn4", "ipv4_addr", "", p.VPNAddrs, netip.Addr.Is4)
	writeSet(&b, "vpn6", "ipv6_addr", "", p.VPNAddrs, netip.Addr.Is6)

	f(" chain to_vpn {\n  meta mark set 0x%x ct mark set meta mark accept\n }", mark.VPN)
	f(" chain to_direct {\n  meta mark set 0x%x ct mark set meta mark accept\n }", mark.Direct)
	f(` chain listed {
  ip daddr @vpn4 goto to_vpn
  ip6 daddr @vpn6 goto to_vpn
  ip daddr @direct4 goto to_direct
  ip6 daddr @direct6 goto to_direct
  ip daddr @vpnnet4 goto to_vpn
  ip6 daddr @vpnnet6 goto to_vpn
  ip daddr @directnet4 goto to_direct
  ip6 daddr @directnet6 goto to_direct
 }
 chain vpn_unless_direct {
  jump listed
  goto to_vpn
 }`)
	// Defined before "apps", which refers to it.
	if p.OnlyListed {
		f(" chain app_match {\n  goto vpn_unless_direct\n }")
		f(" chain classify {\n  jump listed\n  goto to_direct\n }")
	} else {
		f(" chain app_match {\n  goto to_direct\n }")
		f(" chain classify {\n  goto vpn_unless_direct\n }")
	}
	f(" chain apps {\n%s }", strings.Join(appRules("  ", p.AppScopes), ""))
	private := fmt.Sprintf("  ip daddr { %s } accept\n  ip6 daddr { %s } accept",
		strings.Join(policy.Private4, ", "), strings.Join(policy.Private6, ", "))

	// Decisions are made once per connection and remembered in the ct mark.
	restore := fmt.Sprintf("  ct mark & 0x%x == { 0x%x, 0x%x } meta mark set ct mark & 0x%x accept",
		mark.Mask, mark.Direct, mark.VPN, mark.Mask)

	f(" chain output {\n  type route hook output priority mangle; policy accept;")
	f("  meta mark { 0x%x, 0x%x } ct mark set meta mark accept", mark.OwnDirect, mark.OwnVPN)
	f("  oifname \"lo\" accept")
	f("%s", restore)
	if p.Tunnel {
		f("  ct direction reply accept")
		f("  fib daddr type { local, broadcast, multicast } accept")
		f("  %s accept", dns)
		f("%s", private)
		f("  jump apps")
		f("  goto classify")
	}
	f(" }")

	f(" chain prerouting {\n  type filter hook prerouting priority mangle; policy accept;")
	// Packets that arrive through the tunnel stay unmarked: a mark would route
	// replies for hotspot clients and containers straight back into it.
	f("  iifname \"%s\" tcp flags syn tcp option maxseg size set 1360", p.Dev)
	f("  iifname \"%s\" ct state new ct mark set 0x%x accept", p.Dev, mark.VPN)
	f("  iifname \"%s\" accept", p.Dev)
	f("%s", restore)
	f("  iifname \"lo\" accept")
	// Replies to incoming connections must leave the way they came.
	f("  fib daddr type local ct state new ct mark set 0x%x accept", mark.Direct)
	f("  fib daddr type { local, broadcast, multicast } accept")
	f("  ct direction reply accept")
	if p.HotspotIf != "" {
		f("  iifname \"%s\" %s accept", p.HotspotIf, dns)
	}
	f("%s", private)
	if p.HotspotIf != "" {
		if p.HotspotVPN {
			f("  iifname \"%s\" goto vpn_unless_direct", p.HotspotIf)
		} else {
			f("  iifname \"%s\" goto to_direct", p.HotspotIf)
		}
	}
	if p.Tunnel { // containers and virtual machines
		f("  goto classify")
	}
	f(" }")

	f(" chain dns_output {\n  type nat hook output priority dstnat; policy accept;")
	if p.Tunnel {
		f("  meta mark { 0x%x, 0x%x } accept", mark.OwnDirect, mark.OwnVPN)
		f("  oifname \"lo\" accept")
		f("  fib daddr type local accept")
		f("  %s redirect to :%d", dns, DNSPort)
	}
	f(" }")
	f(" chain dns_prerouting {\n  type nat hook prerouting priority dstnat - 5; policy accept;")
	if p.HotspotIf != "" {
		f("  iifname \"%s\" %s redirect to :%d", p.HotspotIf, dns, DNSPort)
	}
	f(" }")

	f(` chain postrouting {
  type nat hook postrouting priority srcnat; policy accept;
  oifname "%s" masquerade
  %s oifname != "lo" fib saddr type local masquerade
 }
 chain clamp {
  type filter hook postrouting priority mangle; policy accept;
  oifname "%s" tcp flags syn tcp option maxseg size set 1360
 }`, p.Dev, isDirect, p.Dev)

	f(` chain refuse {
  meta l4proto tcp reject with tcp reset
  reject with icmpx admin-prohibited
 }`)
	// Leak guard: VPN traffic may only ever leave through the tunnel. This has to
	// sit in postrouting, because an output chain still sees the interface from
	// before the packet was rerouted.
	leak := fmt.Sprintf("%s oifname != { \"%s\", \"lo\" }", isVPN, p.Dev)
	f(" chain guard {\n  type filter hook postrouting priority filter; policy accept;\n  %s drop\n }", leak)
	f(" chain guard_forward {\n  type filter hook forward priority filter; policy accept;\n  %s jump refuse\n }", leak)
	// Refuse at once what the tunnel cannot carry, so that apps do not hang.
	f(" chain guard_output {\n  type filter hook output priority filter; policy accept;")
	if p.Down {
		f("  %s oifname != \"lo\" jump refuse", isVPN)
	} else if !p.IPv6 {
		f("  meta nfproto ipv6 %s oifname != \"lo\" jump refuse", isVPN)
	}
	f(" }")
	f("}")
	return b.String()
}

// Apply installs the firewall table. It replaces the old one atomically.
func (p Plan) Apply() error {
	mu.Lock()
	defer mu.Unlock()
	err := run(p.Ruleset(), "nft", "-f", "-")
	if err != nil && len(p.AppScopes) > 0 {
		// An app may have quit, taking its cgroup with it. The tracker adds the
		// remaining ones back.
		p.AppScopes = nil
		err = run(p.Ruleset(), "nft", "-f", "-")
	}
	return err
}

// ApplyRoutes installs the routing side. The tunnel device must exist.
func (p Plan) ApplyRoutes() error {
	mu.Lock()
	defer mu.Unlock()
	clearRoutes()
	fw := func(m int) string { return fmt.Sprintf("0x%x/0x%x", m, mark.Mask) }
	for _, fam := range []string{"-4", "-6"} {
		v6 := fam == "-6"
		if v6 && !haveIPv6() {
			continue
		}
		cmds := [][]string{
			{"rule", "add", "pref", rulePrefs[0], "fwmark", fw(mark.Direct), "lookup", "main"},
			{"rule", "add", "pref", rulePrefs[2], "lookup", "main", "suppress_prefixlength", "0"},
			{"rule", "add", "pref", rulePrefs[3], "lookup", tableExtra},
		}
		// Without IPv6 in the VPN, marked IPv6 packets fall through to the main
		// table and the leak guard refuses them at once, so apps retry on IPv4.
		if !v6 || p.IPv6 {
			cmds = append(cmds,
				[]string{"route", "replace", "default", "dev", p.Dev, "table", tableVPN},
				[]string{"rule", "add", "pref", rulePrefs[1], "fwmark", fw(mark.VPN), "lookup", tableVPN})
			if p.Tunnel && !p.OnlyListed {
				cmds = append(cmds, []string{"rule", "add", "pref", rulePrefs[4], "lookup", tableVPN})
			}
		}
		for _, n := range p.ExtraNets {
			if n.Addr().Is6() == v6 && (!v6 || p.IPv6) {
				cmds = append(cmds, []string{"route", "replace", n.String(), "dev", p.Dev, "table", tableExtra})
			}
		}
		for _, c := range cmds {
			if err := run("", "ip", append([]string{fam}, c...)...); err != nil {
				clearRoutes()
				return err
			}
		}
	}
	setSrcValidMark()
	// Without a mark, strict reverse-path filtering would drop replies on the
	// tunnel whenever it is not the default route. 2 is loose mode.
	os.WriteFile("/proc/sys/net/ipv4/conf/"+p.Dev+"/rp_filter", []byte("2"), 0o644)
	return nil
}

// AddAddrs adds addresses learned from DNS to the live table.
func AddAddrs(vpn bool, addrs []netip.Addr) error {
	name := "direct"
	if vpn {
		name = "vpn"
	}
	var b strings.Builder
	for _, a := range addrs {
		fam := "4"
		if a.Is6() {
			fam = "6"
		}
		fmt.Fprintf(&b, "add element inet %s %s%s { %s }\n", Table, name, fam, a)
	}
	mu.Lock()
	defer mu.Unlock()
	return run(b.String(), "nft", "-f", "-")
}

func appRules(prefix string, paths []string) []string {
	var out []string
	for _, p := range paths {
		if !strings.ContainsAny(p, "\"\n") {
			out = append(out, fmt.Sprintf("%ssocket cgroupv2 level %d \"%s\" goto app_match\n",
				prefix, strings.Count(p, "/")+1, p))
		}
	}
	return out
}

// SetAppScopes replaces the app rules in the live table.
func SetAppScopes(paths []string) error {
	rules := appRules("add rule inet "+Table+" apps ", paths)
	mu.Lock()
	defer mu.Unlock()
	return run("flush chain inet "+Table+" apps\n"+strings.Join(rules, ""), "nft", "-f", "-")
}

// Clear removes everything this package installed. It is safe to call at any time.
func Clear() {
	mu.Lock()
	defer mu.Unlock()
	run("add table inet "+Table+"\ndelete table inet "+Table+"\n", "nft", "-f", "-")
	clearRoutes()
	restoreSrcValidMark()
}

func clearRoutes() {
	for _, fam := range []string{"-4", "-6"} {
		for _, pref := range rulePrefs {
			for i := 0; i < 10 && run("", "ip", fam, "rule", "del", "pref", pref) == nil; i++ {
			}
		}
		run("", "ip", fam, "route", "flush", "table", tableVPN)
		run("", "ip", fam, "route", "flush", "table", tableExtra)
	}
}

func haveIPv6() bool {
	_, err := os.Stat("/proc/sys/net/ipv6/conf/all")
	return err == nil
}

// With strict reverse-path filtering, replies to direct traffic are only
// accepted if the kernel takes the mark into account.
const srcValidMark = "/proc/sys/net/ipv4/conf/all/src_valid_mark"

var changedSrcValid bool

func setSrcValidMark() {
	if old, err := os.ReadFile(srcValidMark); err == nil && strings.TrimSpace(string(old)) == "0" {
		changedSrcValid = os.WriteFile(srcValidMark, []byte("1"), 0o644) == nil
	}
}

func restoreSrcValidMark() {
	if changedSrcValid {
		os.WriteFile(srcValidMark, []byte("0"), 0o644)
		changedSrcValid = false
	}
}
