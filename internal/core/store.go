package core

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"openinit/internal/apps"
	"openinit/internal/hotspot"
	"openinit/internal/ovpn"
	"openinit/internal/policy"
	"openinit/internal/v2ray"
)

const (
	ModeTunnel  = "tunnel"
	ModeProxy   = "proxy"
	ModeBoth    = "both"   // the tunnel, and the proxy port next to it
	SplitAll    = "all"    // everything uses the VPN except ExcludeApps
	SplitListed = "listed" // only IncludeApps and VPNDomains use the VPN
)

type HotspotSettings struct {
	SSID     string `json:"ssid"`
	Password string `json:"password"`
	Band     string `json:"band"`
	ViaVPN   bool   `json:"via_vpn"`
}

type Settings struct {
	Mode          string          `json:"mode"`
	KillSwitch    bool            `json:"kill_switch"`
	IranDirect    bool            `json:"iran_direct"`
	Split         string          `json:"split"`
	ExcludeApps   []string        `json:"exclude_apps"`
	IncludeApps   []string        `json:"include_apps"`
	DirectDomains []string        `json:"direct_domains"`
	VPNDomains    []string        `json:"vpn_domains"`
	VPNDNS        []string        `json:"vpn_dns"`
	DirectDNS     []string        `json:"direct_dns"`
	ProxyHost     string          `json:"proxy_host"` // the address the proxy listens on
	ProxyPort     int             `json:"proxy_port"`
	Hotspot       HotspotSettings `json:"hotspot"`
	AutoConnect   bool            `json:"auto_connect"`
	LastProfile   string          `json:"last_profile"`
}

func defaults() Settings {
	return Settings{Mode: ModeTunnel, KillSwitch: true, IranDirect: true, Split: SplitAll,
		ExcludeApps: []string{}, IncludeApps: []string{}, DirectDomains: []string{}, VPNDomains: []string{},
		VPNDNS: []string{}, DirectDNS: []string{}, ProxyHost: "127.0.0.1", ProxyPort: 1080,
		Hotspot: HotspotSettings{SSID: "openinit", Password: randomPassword(), Band: "2.4", ViaVPN: true}}
}

func randomPassword() string {
	const letters = "abcdefghjkmnpqrstuvwxyz23456789" // no look-alikes; 31 symbols
	b := make([]byte, 0, 12)
	buf := make([]byte, 1)
	for len(b) < 12 {
		rand.Read(buf)
		if buf[0] < 248 { // 8*31, avoids bias
			b = append(b, letters[buf[0]%31])
		}
	}
	return string(b)
}

// normalize validates user input and brings lists into a canonical form.
func (s *Settings) normalize() error {
	if !slices.Contains([]string{ModeTunnel, ModeProxy, ModeBoth}, s.Mode) {
		return errors.New("mode must be tunnel, proxy or both")
	}
	if s.Split != SplitAll && s.Split != SplitListed {
		return errors.New("split must be all or listed")
	}
	if s.ProxyPort < 1024 || s.ProxyPort > 65535 {
		return errors.New("the proxy port must be between 1024 and 65535")
	}
	host, err := normalizeHost(s.ProxyHost)
	if err != nil {
		return err
	}
	s.ProxyHost = host
	if !slices.Contains([]string{"2.4", "5"}, s.Hotspot.Band) {
		return errors.New("the hotspot band must be 2.4 or 5")
	}
	if err := hotspot.Validate(hotspot.Options{SSID: s.Hotspot.SSID, Password: s.Hotspot.Password}); err != nil {
		return err
	}
	for _, l := range []*[]string{&s.ExcludeApps, &s.IncludeApps} {
		for _, m := range *l {
			if err := apps.ValidMatcher(m); err != nil {
				return err
			}
		}
		*l = uniq(*l)
	}
	for _, l := range []*[]string{&s.DirectDomains, &s.VPNDomains} {
		for i, d := range *l {
			n, err := policy.NormalizeDomain(d)
			if err != nil {
				return err
			}
			(*l)[i] = n
		}
		*l = uniq(*l)
	}
	for _, l := range []*[]string{&s.VPNDNS, &s.DirectDNS} {
		for _, d := range *l {
			if a, err := netip.ParseAddr(d); err != nil || a.IsLoopback() || a.Zone() != "" {
				return fmt.Errorf("%q is not a valid DNS server address", d)
			}
		}
		*l = uniq(*l)
	}
	return nil
}

// normalizeHost checks the address the proxy is to listen on.
func normalizeHost(s string) (string, error) {
	s = strings.Trim(strings.TrimSpace(s), "[]")
	if s == "" || strings.EqualFold(s, "localhost") {
		return "127.0.0.1", nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" || a.IsMulticast() {
		return "", fmt.Errorf("%q is not an address the proxy can listen on; use 127.0.0.1, 0.0.0.0 or an address of this computer", s)
	}
	return a.Unmap().String(), nil
}

// LocalProxy is the address at which programs on this computer reach a proxy
// that listens on host.
func LocalProxy(host string) string {
	if a, err := netip.ParseAddr(host); err != nil || a.IsUnspecified() {
		return "127.0.0.1"
	}
	return host
}

// Tunnels reports whether the whole system is steered.
func (s Settings) Tunnels() bool { return s.Mode != ModeProxy }

// Proxies reports whether the proxy port is open while connected.
func (s Settings) Proxies() bool { return s.Mode != ModeTunnel }

func uniq(l []string) []string {
	out := []string{}
	for _, s := range l {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

type Profile struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	NeedAuth bool     `json:"need_auth"`
	Remotes  []string `json:"remotes"` // host names only
	Config   string   `json:"config,omitempty"`
	Username string   `json:"username,omitempty"`
	Password string   `json:"password,omitempty"`
	KeyPass  string   `json:"key_password,omitempty"`
	Server   string   `json:"server"` // first remote, for display
	Saved    bool     `json:"has_password"`

	Kind string `json:"kind"` // KindOpenVPN, KindServer or KindSubscription
	// The rest is for V2Ray servers.
	Source   *v2ray.Source  `json:"source,omitempty"`
	URL      string         `json:"url,omitempty"` // as good as a password
	Link     string         `json:"link,omitempty"`
	Servers  []v2ray.Server `json:"servers,omitempty"`
	Selected string         `json:"selected"`            // empty: the fastest
	Online   bool           `json:"online"`              // the list has an address to update from
	Updated  int64          `json:"updated,omitempty"`   // when the list was last known to be current
	ListedBy string         `json:"listed_by,omitempty"` // the version of openinit that read Servers from Source
	Usage    bool           `json:"usage,omitempty"`     // the provider reports the numbers below
	Used     uint64         `json:"used,omitempty"`      // bytes, as the provider counts them
	Total    uint64         `json:"total,omitempty"`
	Expires  int64          `json:"expires,omitempty"`
	// Set for an HTTP or SOCKS server whose details were typed in.
	Manual *v2ray.ProxyServer `json:"manual,omitempty"`
}

const (
	KindOpenVPN      = "openvpn"
	KindServer       = "server"       // a single share link
	KindSubscription = "subscription" // a list of servers
)

// public strips everything a list view must not carry.
func (p Profile) public() Profile {
	p.Saved = p.Password != ""
	p.Config, p.Password, p.KeyPass = "", "", ""
	p.Online = p.URL != ""
	p.URL, p.Link, p.Source, p.ListedBy = "", "", nil, ""
	if p.Manual != nil {
		m := *p.Manual
		p.Saved, m.Password = m.Password != "", ""
		p.Manual = &m
	}
	return p
}

type store struct{ dir string }

func (s store) writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func (s store) loadSettings() Settings {
	set := defaults()
	data, err := os.ReadFile(filepath.Join(s.dir, "settings.json"))
	if err == nil {
		loaded := set
		if json.Unmarshal(data, &loaded) == nil && loaded.normalize() == nil {
			return loaded
		}
	}
	s.saveSettings(set) // keeps the generated hotspot password stable
	return set
}

func (s store) saveSettings(v Settings) error {
	return s.writeJSON(filepath.Join(s.dir, "settings.json"), v)
}

func (s store) profilePath(id string) (string, error) {
	if _, err := hex.DecodeString(id); err != nil || id == "" {
		return "", errors.New("no such profile")
	}
	return filepath.Join(s.dir, "profiles", id+".json"), nil
}

func (s store) profile(id string) (Profile, error) {
	var p Profile
	path, err := s.profilePath(id)
	if err != nil {
		return p, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return p, errors.New("no such profile")
	}
	err = json.Unmarshal(data, &p)
	if p.Kind == "" { // saved by an older version
		p.Kind = KindOpenVPN
	}
	return p, err
}

func (s store) saveProfile(p Profile) error {
	path, err := s.profilePath(p.ID)
	if err != nil {
		return err
	}
	return s.writeJSON(path, p)
}

func (s store) profiles() []Profile {
	list := []Profile{}
	files, _ := filepath.Glob(filepath.Join(s.dir, "profiles", "*.json"))
	for _, f := range files {
		if p, err := s.profile(strings.TrimSuffix(filepath.Base(f), ".json")); err == nil {
			list = append(list, p)
		}
	}
	slices.SortFunc(list, func(a, b Profile) int { return strings.Compare(a.Name, b.Name) })
	return list
}

func newID() string {
	id := make([]byte, 6)
	rand.Read(id)
	return hex.EncodeToString(id)
}

func newProfile(name, config, user, pass string) (Profile, []string, error) {
	c, err := ovpn.ParseConfig(config, nil)
	if err != nil {
		return Profile{}, nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 || strings.ContainsAny(name, "\n\r\x00") {
		return Profile{}, nil, errors.New("the profile needs a name")
	}
	if user == "" {
		user, pass = c.Username, c.Password
	}
	p := Profile{ID: newID(), Kind: KindOpenVPN, Name: name, NeedAuth: c.NeedAuth, Remotes: c.Remotes,
		Config: c.Text, Username: user, Password: pass}
	for l := range strings.Lines(c.Text) {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "remote" {
			p.Server = strings.Trim(f[1], `"`)
			break
		}
	}
	return p, c.Warnings, nil
}
