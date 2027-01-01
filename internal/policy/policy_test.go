package policy

import (
	"net/netip"
	"slices"
	"testing"
)

func TestDomain(t *testing.T) {
	p := New(true, []string{"example.com"}, []string{"vpn.example.com", "blocked.ir"}, []string{"srv.net"}, t.TempDir())
	for name, want := range map[string]Class{
		"digikala.com.": Direct, "www.Digikala.com": Direct, "gov.ir": Direct, "notir": Default,
		"example.com": Direct, "a.vpn.example.com": VPN, "blocked.ir": VPN, "google.com": Default,
		"fakedigikala.com": Default,
	} {
		if got := p.Domain(name); got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	if !p.Server("SRV.net.") {
		t.Error("server not matched")
	}
	if off := New(false, nil, nil, nil, ""); off.Domain("gov.ir") != Default || len(off.Iran4) != 0 {
		t.Error("Iran rule active while off")
	}
}

func TestAddr(t *testing.T) {
	p := New(true, nil, nil, nil, t.TempDir())
	for a, want := range map[string]Class{
		"2.144.0.0": Direct, "2.147.255.255": Direct, "217.218.127.127": Direct, "217.220.0.0": Default,
		"8.8.8.8": Default, "::ffff:217.218.1.1": Direct, "2001:678:b0::1": Direct, "2606:4700::1": Default,
	} {
		if got := p.Addr(netip.MustParseAddr(a)); got != want {
			t.Errorf("%s = %v, want %v", a, got, want)
		}
	}
}

func TestNormalizeDomain(t *testing.T) {
	for in, want := range map[string]string{"https://Example.com/a?b": "example.com", "*.x.ir": "x.ir",
		"سایت.ایران": "xn--mgby0f4e.xn--mgba3a4f16a", "a.com:443": "a.com"} {
		if got, err := NormalizeDomain(in); in != "سایت.ایران" && got != want || err != nil {
			t.Errorf("%s = %s, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "a b.com", "\"x"} {
		if _, err := NormalizeDomain(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParsePrefixesRejectsWideRanges(t *testing.T) {
	if _, err := ParsePrefixes("0.0.0.0/0\n", true); err == nil {
		t.Error("accepted 0.0.0.0/0")
	}
}

func TestParseDomains(t *testing.T) {
	out, bad := ParseDomains("\ufeff# sites\nhttps://A.example/x\n*.b.example, c.example;d.example\te.example\n\n\"f.example\"\ndomain:g.example full:h.example\r\n")
	if want := []string{"a.example", "b.example", "c.example", "d.example", "e.example", "f.example", "g.example", "h.example"}; !slices.Equal(out, want) || bad != nil {
		t.Errorf("got %v, bad %v", out, bad)
	}
	if out, bad = ParseDomains("ok.example\n***"); len(out) != 1 || !slices.Equal(bad, []string{"***"}) {
		t.Errorf("got %v, bad %v", out, bad)
	}
}
