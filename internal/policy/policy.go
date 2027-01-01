// Package policy decides which way a domain or address should go.
package policy

import (
	"bufio"
	_ "embed"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/net/idna"
)

type Class int

const (
	Default Class = iota
	Direct
	VPN
)

//go:embed lists/iran-ipv4.txt
var iran4 string

//go:embed lists/iran-ipv6.txt
var iran6 string

//go:embed lists/iran-domains.txt
var iranDomains string

// Policy is immutable once built.
type Policy struct {
	IranDirect    bool
	Iran4, Iran6  []netip.Prefix // sorted, only filled when IranDirect
	iranDomains   map[string]bool
	directDomains map[string]bool
	vpnDomains    map[string]bool
	servers       map[string]bool
}

// Update files, relative to the lists directory, override the built-in ones.
const (
	File4 = "iran-ipv4.txt"
	File6 = "iran-ipv6.txt"
)

func New(iranDirect bool, direct, vpn, servers []string, listDir string) *Policy {
	p := &Policy{IranDirect: iranDirect, directDomains: domainSet(direct),
		vpnDomains: domainSet(vpn), servers: domainSet(servers)}
	if iranDirect {
		p.Iran4 = load(filepath.Join(listDir, File4), iran4, true)
		p.Iran6 = load(filepath.Join(listDir, File6), iran6, false)
		p.iranDomains = domainSet(lines(iranDomains))
	}
	return p
}

func load(path, builtin string, v4 bool) []netip.Prefix {
	if data, err := os.ReadFile(path); err == nil {
		if l, err := ParsePrefixes(string(data), v4); err == nil {
			return l
		}
	}
	l, err := ParsePrefixes(builtin, v4)
	if err != nil {
		panic(err) // the embedded list is covered by a test
	}
	return l
}

// ParsePrefixes reads one CIDR per line and refuses lists that look wrong,
// since a bad one would silently send traffic outside the VPN.
func ParsePrefixes(text string, v4 bool) ([]netip.Prefix, error) {
	var out []netip.Prefix
	minBits := 8
	if !v4 {
		minBits = 16
	}
	for _, l := range lines(text) {
		p, err := netip.ParsePrefix(l)
		if err != nil {
			return nil, err
		}
		if p.Addr().Is4() != v4 || p.Bits() < minBits {
			return nil, fmt.Errorf("unexpected range %s", l)
		}
		out = append(out, p.Masked())
	}
	if len(out) < 50 {
		return nil, fmt.Errorf("list is too short (%d ranges)", len(out))
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	return out, nil
}

func lines(s string) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" && l[0] != '#' {
			out = append(out, l)
		}
	}
	return out
}

func domainSet(l []string) map[string]bool {
	m := make(map[string]bool, len(l))
	for _, d := range l {
		m[strings.ToLower(strings.TrimSuffix(d, "."))] = true
	}
	return m
}

// NormalizeDomain turns user input such as "https://Example.com/x" or
// "*.example.com" into "example.com".
func NormalizeDomain(s string) (string, error) {
	s = strings.TrimSpace(s)
	if _, rest, ok := strings.Cut(s, "://"); ok {
		s = rest
	}
	s, _, _ = strings.Cut(s, "/")
	if h, _, ok := strings.Cut(s, ":"); ok {
		s = h
	}
	s = strings.Trim(strings.TrimPrefix(s, "*."), ".")
	a, err := idna.Lookup.ToASCII(s)
	if err != nil || a == "" || strings.ContainsAny(a, " \t\"'\\") {
		return "", fmt.Errorf("%q is not a valid domain", s)
	}
	return a, nil
}

// ParseDomains reads many domains from a text: one per line, or separated by
// spaces or commas. Lines that start with # are comments. What is not a domain
// is returned in bad.
func ParseDomains(text string) (out, bad []string) {
	out = []string{}
	for _, l := range lines(strings.TrimPrefix(text, "\ufeff")) {
		for _, w := range strings.FieldsFunc(l, func(r rune) bool { return strings.ContainsRune(" \t,;،\"'", r) }) {
			d := w
			for _, prefix := range []string{"domain:", "full:"} { // as in V2Ray's rules
				d = strings.TrimPrefix(d, prefix)
			}
			if n, err := NormalizeDomain(d); err == nil {
				out = append(out, n)
			} else {
				bad = append(bad, w)
			}
		}
	}
	return out, bad
}

// match reports whether name or one of its parents is in the set, and how
// many labels matched, so that the more specific rule can win.
func match(m map[string]bool, name string) int {
	if len(m) == 0 {
		return 0
	}
	for {
		if m[name] {
			return strings.Count(name, ".") + 1
		}
		_, parent, ok := strings.Cut(name, ".")
		if !ok {
			return 0
		}
		name = parent
	}
}

// Domain classifies a host name. The more specific user rule wins, then the
// Iran list, then the default.
func (p *Policy) Domain(name string) Class {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	v, d := match(p.vpnDomains, name), match(p.directDomains, name)
	switch {
	case v > 0 && v >= d:
		return VPN
	case d > 0:
		return Direct
	case match(p.iranDomains, name) > 0:
		return Direct
	}
	return Default
}

// Local reports names that only the local network can resolve.
func Local(name string) bool {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	if !strings.Contains(name, ".") {
		return name != ""
	}
	for _, s := range []string{".lan", ".local", ".home.arpa", ".internal", ".localdomain", ".home",
		".10.in-addr.arpa", ".168.192.in-addr.arpa", ".254.169.in-addr.arpa"} {
		if strings.HasSuffix(name, s) {
			return true
		}
	}
	return false
}

// Server reports whether name is a VPN server, which must stay resolvable
// while the tunnel is down.
func (p *Policy) Server(name string) bool {
	return p.servers[strings.ToLower(strings.TrimSuffix(name, "."))]
}

var private = func() []netip.Prefix {
	var l []netip.Prefix
	for _, s := range append(slices.Clone(Private4), Private6...) {
		l = append(l, netip.MustParsePrefix(s))
	}
	return l
}()

var (
	Private4 = []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/3"}
	Private6 = []string{"::1/128", "fc00::/7", "fe80::/10", "ff00::/8"}
)

func IsPrivate(a netip.Addr) bool {
	a = a.Unmap()
	return slices.ContainsFunc(private, func(p netip.Prefix) bool { return p.Contains(a) })
}

// Addr classifies an address with no known name.
func (p *Policy) Addr(a netip.Addr) Class {
	a = a.Unmap()
	l := p.Iran4
	if a.Is6() {
		l = p.Iran6
	}
	i, found := slices.BinarySearchFunc(l, a, func(x netip.Prefix, a netip.Addr) int { return x.Addr().Compare(a) })
	if found || (i > 0 && l[i-1].Contains(a)) {
		return Direct
	}
	return Default
}
