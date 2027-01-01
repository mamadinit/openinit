package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"openinit/internal/v2ray"
	"openinit/internal/version"
)

// idle returns an engine that never touches the system: it has no session.
func idle(t *testing.T) *Engine {
	e := &Engine{store: store{t.TempDir()}, learned: map[netip.Addr]string{}, delays: map[string]map[string]int{}}
	e.set = e.store.loadSettings()
	return e
}

func TestProxyHost(t *testing.T) {
	for in, want := range map[string]string{"": "127.0.0.1", "localhost": "127.0.0.1", " 0.0.0.0 ": "0.0.0.0", "192.168.1.5": "192.168.1.5",
		"[::1]": "::1", "::": "::", "::ffff:10.0.0.1": "10.0.0.1", "example.com": "", "192.168.1": "", "224.0.0.1": "", "fe80::1%eth0": "", "1.2.3.4:80": ""} {
		got, err := normalizeHost(in)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("%q: got %q, %v", in, got, err)
		}
	}
	for host, want := range map[string]string{"0.0.0.0": "127.0.0.1", "::": "127.0.0.1", "127.0.0.1": "127.0.0.1", "192.168.1.5": "192.168.1.5"} {
		if got := LocalProxy(host); got != want {
			t.Errorf("LocalProxy(%s) = %s", host, got)
		}
	}
	if l := lanAddrs("127.0.0.1"); len(l) != 0 {
		t.Errorf("loopback is offered to other devices: %v", l)
	}
	for _, a := range lanAddrs("0.0.0.0") {
		if !netip.MustParseAddr(a).IsPrivate() {
			t.Errorf("%s is not a private address", a)
		}
	}
}

func TestModes(t *testing.T) {
	e := idle(t)
	for mode, want := range map[string][2]bool{ModeTunnel: {true, false}, ModeProxy: {false, true}, ModeBoth: {true, true}} {
		if err := e.UpdateSettings(`{"mode": "` + mode + `"}`); err != nil {
			t.Fatal(err)
		}
		if s := e.Settings(); [2]bool{s.Tunnels(), s.Proxies()} != want {
			t.Errorf("%s: tunnel %v, proxy %v", mode, s.Tunnels(), s.Proxies())
		}
	}
	if e.UpdateSettings(`{"mode": "none"}`) == nil {
		t.Error("an unknown mode was accepted")
	}
}

// Settings of an older version have no proxy host.
func TestOldSettings(t *testing.T) {
	e := idle(t)
	s := e.Settings()
	b, _ := json.Marshal(s)
	var m map[string]any
	json.Unmarshal(b, &m)
	delete(m, "proxy_host")
	m["proxy_port"] = 2080
	if err := e.store.writeJSON(e.store.dir+"/settings.json", m); err != nil {
		t.Fatal(err)
	}
	if s := e.store.loadSettings(); s.ProxyPort != 2080 || s.ProxyHost != "127.0.0.1" {
		t.Errorf("got %s:%d", s.ProxyHost, s.ProxyPort)
	}
}

func TestEditManyAtOnce(t *testing.T) {
	e := idle(t)
	do := func(list, op, text string) {
		t.Helper()
		if err := e.EditList(list, op, text); err != nil {
			t.Fatal(err)
		}
	}
	do("vpn_domains", "add", "b.example")
	do("direct_domains", "add-list", "# mine\na.example, b.example\nhttps://c.example/x a.example\n")
	if s := e.Settings(); !slices.Equal(s.DirectDomains, []string{"a.example", "b.example", "c.example"}) || len(s.VPNDomains) != 0 {
		t.Errorf("direct %v, vpn %v", s.DirectDomains, s.VPNDomains)
	}
	do("direct_domains", "set", "d.example")
	if err := e.EditList("direct_domains", "set", "e.example\n***"); err == nil || !strings.Contains(err.Error(), "***") {
		t.Errorf("a wrong entry is not named: %v", err)
	}
	if s := e.Settings(); !slices.Equal(s.DirectDomains, []string{"d.example"}) {
		t.Errorf("a refused list changed something: %v", s.DirectDomains)
	}
	do("direct_domains", "set", "")
	if s := e.Settings(); len(s.DirectDomains) != 0 {
		t.Errorf("not emptied: %v", s.DirectDomains)
	}
	do("exclude_apps", "set", "name:one.exe\nname:two.exe")
	if s := e.Settings(); len(s.ExcludeApps) != 2 {
		t.Errorf("apps %v", s.ExcludeApps)
	}
}

func TestUsage(t *testing.T) {
	var p Profile
	p.setUsage("upload=1; download=2; total=0; expire=")
	if !p.Usage || p.Used != 3 || p.Total != 0 || p.Expires != 0 {
		t.Errorf("unlimited: %+v", p)
	}
	p.setUsage("")
	if p.Usage || p.Used != 0 {
		t.Errorf("nothing reported: %+v", p)
	}
	body := "#profile-title: base64:VGVzdA==\n# Subscription-Userinfo: upload=5; download=5; total=100; expire=4\nvless://u@h:1#x\n"
	e := &Engine{}
	e.readUsage(&p, body, http.Header{})
	if p.Used != 10 || p.Total != 100 || p.Expires != 4 {
		t.Errorf("from a comment: %+v", p)
	}
	if got := title(comment(body, "profile-title")); got != "Test" {
		t.Errorf("title %q", got)
	}
}

func TestManualIsPrivate(t *testing.T) {
	p := Profile{Kind: KindServer, Manual: &v2ray.ProxyServer{Server: "h", Password: "secret"}, Source: &v2ray.Source{Proxies: []any{"secret"}}}
	b, _ := json.Marshal(p.public())
	if strings.Contains(string(b), "secret") || !p.public().Saved || p.Manual.Password != "secret" {
		t.Errorf("%s", b)
	}
}

func TestDue(t *testing.T) {
	now := time.Now()
	ago := func(d time.Duration) Profile { return Profile{URL: "https://x", Updated: now.Add(-d).Unix()} }
	failed := func(d time.Duration, vpn bool) attempt { return attempt{now.Add(-d), vpn, true} }
	for _, c := range []struct {
		what             string
		p                Profile
		last             attempt
		inUse, connected bool
		want             bool
	}{
		{"no address", Profile{}, attempt{}, true, true, false},
		{"never checked", Profile{URL: "https://x"}, attempt{}, false, false, true},
		{"checked recently", ago(50 * time.Minute), attempt{}, false, true, false},
		{"after an hour", ago(61 * time.Minute), attempt{}, false, false, true},
		{"in use", ago(21 * time.Minute), attempt{}, true, true, true},
		{"in use, recently", ago(19 * time.Minute), attempt{}, true, true, false},
		{"in use without an answer", ago(6 * time.Minute), attempt{}, true, false, true},
		{"the clock was wrong", ago(-9 * time.Hour), attempt{}, false, false, true},
		{"failed just now", ago(2 * time.Hour), failed(time.Minute, false), false, false, false},
		{"failed a while ago", ago(2 * time.Hour), failed(6*time.Minute, true), false, true, true},
		{"failed before the VPN was up", ago(2 * time.Hour), failed(time.Minute, false), false, true, true},
		{"failed through the VPN", ago(2 * time.Hour), failed(time.Minute, true), false, true, false},
	} {
		if got := due(c.p, c.last, now, c.inUse, c.connected); got != c.want {
			t.Errorf("%s: %v", c.what, got)
		}
	}
}

// Every subscription is looked at without being asked for, also while nothing
// is connected. The same list costs one download and no run of the core.
func TestSubscriptionsRefreshThemselves(t *testing.T) {
	e := idle(t)
	used, broken := 1, false
	const body = "proxies:\n- {name: a, type: http, server: 192.0.2.1, port: 80}\n"
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Subscription-Userinfo", fmt.Sprintf("upload=0; download=%d; total=9", used))
		fmt.Fprint(w, body)
	}))
	defer web.Close()
	src, err := v2ray.Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"aa", "bb"} {
		e.store.saveProfile(Profile{ID: id, Kind: KindSubscription, Name: id, URL: web.URL, Source: &src, ListedBy: version.String,
			Servers: []v2ray.Server{{Name: "a"}}, Selected: "a", Updated: 1})
	}
	last := map[string]attempt{}
	check := func(what string, want uint64) {
		t.Helper()
		e.refreshDue(last)
		for _, p := range e.store.profiles() {
			if p.Used != want || len(p.Servers) != 1 || p.Selected != "a" || time.Since(time.Unix(p.Updated, 0)) > time.Minute == !broken {
				t.Errorf("%s: %+v", what, p)
			}
		}
	}
	check("first look", 1)
	used = 2
	check("not again so soon", 1)
	age := func() {
		for _, p := range e.store.profiles() {
			p.Updated = 1
			e.store.saveProfile(p)
		}
	}
	age()
	broken = true
	check("the service is down", 1)
	if l := strings.Join(e.Logs(), "\n"); strings.Count(l, "could not be updated") != 2 || strings.Contains(l, web.URL) {
		t.Errorf("log: %s", l)
	}
	broken, last = false, map[string]attempt{}
	check("it is back", 2)
}
