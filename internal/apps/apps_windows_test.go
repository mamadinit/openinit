package apps

import (
	"net/netip"
	"slices"
	"testing"
)

func TestMatchers(t *testing.T) {
	for m, ok := range map[string]bool{
		`C:\App\app.exe`: true, `dir:C:\App`: true, `name:app.exe`: true,
		`C:\App\..\app.exe`: false, `app.exe`: false, `dir:C:\`: false, `name:a\b.exe`: false, `C:\App\read.txt`: false, "C:\\a\n.exe": false,
	} {
		if (ValidMatcher(m) == nil) != ok {
			t.Errorf("ValidMatcher(%q) should be %v", m, ok)
		}
	}
	for _, c := range []struct {
		m, exe string
		want   bool
	}{
		{`C:\App\app.exe`, `c:\app\APP.EXE`, true},
		{`dir:C:\App`, `C:\App\sub\x.exe`, true},
		{`dir:C:\App`, `C:\Application\x.exe`, false},
		{`name:app.exe`, `D:\y\App.exe`, true},
		{`name:app.exe`, `D:\y\myapp.exe`, false},
	} {
		if matches(c.m, c.exe) != c.want {
			t.Errorf("matches(%q, %q) should be %v", c.m, c.exe, c.want)
		}
	}
}

func TestPacket(t *testing.T) {
	v4 := make([]byte, 40)
	v4[0], v4[9] = 0x45, 6
	copy(v4[12:], []byte{10, 8, 0, 2, 203, 0, 113, 80})
	copy(v4[20:], []byte{0x12, 0x34, 0, 80})
	p, ok := parse(v4)
	if !ok || p.udp {
		t.Fatal("not recognised")
	}
	want := flow{false, netip.MustParseAddrPort("10.8.0.2:4660"), netip.MustParseAddrPort("203.0.113.80:80")}
	if p.flow() != want {
		t.Fatalf("got %v", p.flow())
	}
	p.rewrite(want.remote, want.local)
	if f := p.flow(); f.local != want.remote || f.remote != want.local {
		t.Fatalf("after rewriting: %v", f)
	}

	v6 := make([]byte, 48)
	v6[0], v6[6] = 0x60, 17
	if p, ok := parse(v6); !ok || !p.udp || len(p.src) != 16 {
		t.Error("IPv6 UDP not recognised")
	}
	v4[7] = 1 // a later fragment has no ports
	if _, ok := parse(v4); ok {
		t.Error("fragment accepted")
	}
	for n := range 40 {
		parse(v6[:n]) // must not panic
	}
}

func TestParseList(t *testing.T) {
	out, bad := ParseList("# games\r\nchrome.exe, Telegram ; \"My App.exe\"\r\nC:\\Games\\a, b\\game.exe\r\n\"D:\\x\\y.exe\"\r\ndir:C:\\Games\r\nname:z.exe\r\n")
	want := []string{"name:chrome.exe", "name:Telegram.exe", "name:My App.exe", `C:\Games\a, b\game.exe`, `D:\x\y.exe`, `dir:C:\Games`, "name:z.exe"}
	if !slices.Equal(out, want) || bad != nil {
		t.Errorf("got %q, bad %q", out, bad)
	}
	if out, bad = ParseList("ok.exe\nC:\\a\\read.txt\nx\\y.exe\n"); len(out) != 1 || len(bad) != 2 {
		t.Errorf("got %q, bad %q", out, bad)
	}
}
