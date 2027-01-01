// Package core ties the pieces together: one engine owns the VPN session, the
// firewall, DNS, the proxy, app rules and the hotspot.
package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"openinit/internal/apps"
	"openinit/internal/dnsfwd"
	"openinit/internal/hotspot"
	"openinit/internal/mark"
	"openinit/internal/netcfg"
	"openinit/internal/ovpn"
	"openinit/internal/policy"
	"openinit/internal/proxy"
	"openinit/internal/v2ray"
)

const (
	Disconnected  = "disconnected"
	Connecting    = "connecting"
	NeedAuth      = "auth"
	Connected     = "connected"
	Reconnecting  = "reconnecting"
	Disconnecting = "disconnecting"
	Blocked       = "blocked" // the VPN died and the kill switch holds traffic back
)

// Error carries a stable code that user interfaces can translate.
type Error struct{ Code, Msg string }

func (e *Error) Error() string { return e.Msg }

func fail(code string, err error) error { return &Error{code, err.Error()} }

type AuthRequest struct {
	Type      string `json:"type"` // "Auth" or "Private Key"
	Username  string `json:"username"`
	Challenge string `json:"challenge"`
	Echo      bool   `json:"echo"`
	Failed    bool   `json:"failed"`
}

type State struct {
	Status      string       `json:"status"`
	ProfileID   string       `json:"profile_id"`
	ProfileName string       `json:"profile_name"`
	Since       int64        `json:"since"`
	Mode        string       `json:"mode"`
	Step        string       `json:"step"`
	Server      string       `json:"server"`
	IP          string       `json:"ip"`
	IP6         string       `json:"ip6"`
	Rx          uint64       `json:"rx"`
	Tx          uint64       `json:"tx"`
	ErrorCode   string       `json:"error_code"`
	Error       string       `json:"error"`
	LastProblem string       `json:"last_problem"`
	OtherVPN    string       `json:"other_vpn"`
	Auth        *AuthRequest `json:"auth"`
	ProxyHost   string       `json:"proxy_host"`
	ProxyPort   int          `json:"proxy_port"`
	ProxyLAN    []string     `json:"proxy_lan"` // where other devices reach the proxy
	Hotspot     bool         `json:"hotspot"`
	HotspotIf   string       `json:"hotspot_if"`
}

// transport is the program that carries the tunnel: openvpn or the V2Ray core.
type transport interface {
	Events() <-chan ovpn.Event
	Auth(authType, user, pass, otp string, challenge bool) error
	Restart()
	Stop()
}

type session struct {
	proc    transport // nil until it runs
	profile Profile

	up       map[string]string // nil until the first connect
	dns      []string
	extra    []netip.Prefix
	vpnNets  []netip.Prefix
	direct   []netip.Prefix
	ipv6     bool
	gateway4 netip.Addr
	gateway6 netip.Addr
	since    time.Time
	rejected map[string]bool // by auth type
	stopping bool
}

type Config struct {
	StateDir, RunDir string
	OpenVPN          string
	V2Ray            string // the mihomo binary
	Hook             string
	CgroupRoot       string // Linux only, like CgroupBase
	CgroupBase       string
	StartHotspot     func(hotspot.Options) (hotspot.Hotspot, error)
	OnChange         func(kind string)
}

type Engine struct {
	tries atomic.Uint32
	cfg   Config
	store store

	op sync.Mutex // one operation at a time; taken before mu

	mu      sync.Mutex
	set     Settings
	state   State
	sess    *session
	pol     *policy.Policy
	learned map[netip.Addr]string // address -> name it was resolved from
	logs    []string
	applied *netcfg.Plan // nil when nothing is installed
	scopes  []string
	hs      hotspot.Hotspot

	dns       *dnsfwd.Server
	plain     *dnsfwd.Server // resolver for the V2Ray core, always outside the VPN
	plainAddr string
	delays    map[string]map[string]int // last test, by profile and server
	proxy     *proxy.Server
	proxyAddr string // where the proxy listens now
	proxyOpen bool   // the system's firewall lets other devices in
	tracker   *apps.Tracker
	tracking  bool
}

func New(c Config) (*Engine, error) {
	for _, d := range []string{c.StateDir, c.RunDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	e := &Engine{cfg: c, store: store{c.StateDir}, learned: map[netip.Addr]string{}}
	e.set = e.store.loadSettings()
	e.state = State{Status: Disconnected}
	e.rebuildPolicy(nil)
	e.dns = &dnsfwd.Server{Dev: netcfg.Dev, Upstreams: e.upstreams, Learn: e.learn,
		Policy: func() *policy.Policy { e.mu.Lock(); defer e.mu.Unlock(); return e.pol },
		NoIPv6: func(cl policy.Class) bool {
			e.mu.Lock()
			defer e.mu.Unlock()
			return e.sess != nil && !e.sess.ipv6 && (cl == policy.VPN || e.set.Split == SplitAll || !e.set.Tunnels())
		}}
	e.proxy = &proxy.Server{Dev: netcfg.Dev, Lookup: e.dns.Lookup}
	e.tracker = apps.New(apps.Options{Root: c.CgroupRoot, Base: c.CgroupBase, OnChange: e.scopesChanged, Direct: e.isDirect})
	e.plain = &dnsfwd.Server{Direct: true, Upstreams: e.upstreams, Policy: e.dns.Policy}
	e.delays = map[string]map[string]int{}
	netcfg.Cleanup()
	go netcfg.Watch(e.networkChanged)
	go e.watchHotspot()
	go e.refreshSubscriptions()
	return e, nil
}

func (e *Engine) notify(kind string) {
	if e.cfg.OnChange != nil {
		e.cfg.OnChange(kind)
	}
}

func (e *Engine) logf(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	log.Print(msg)
	e.addLog("openinit: " + msg)
}

func (e *Engine) addLog(line string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.logs = append(e.logs, time.Now().Format("15:04:05 ")+line)
	if len(e.logs) > 1200 {
		e.logs = slices.Clone(e.logs[200:])
	}
}

func (e *Engine) Logs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.logs)
}

// rebuildPolicy must be called with mu held (or before the engine is shared).
func (e *Engine) rebuildPolicy(servers []string) {
	e.pol = policy.New(e.set.IranDirect, e.set.DirectDomains, e.set.VPNDomains, servers, filepath.Join(e.cfg.StateDir, "lists"))
}

func (e *Engine) setState(f func(s *State)) {
	e.mu.Lock()
	f(&e.state)
	e.mu.Unlock()
	e.notify("state")
}

func (e *Engine) State() State {
	lan := []string{}
	if s := e.Settings(); s.Proxies() {
		lan = lanAddrs(s.ProxyHost)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.state
	s.Mode = e.set.Mode
	s.ProxyHost, s.ProxyPort, s.ProxyLAN = e.set.ProxyHost, e.set.ProxyPort, lan
	if e.hs != nil {
		s.Hotspot, s.HotspotIf = true, e.hs.Interface()
	}
	if e.sess != nil && e.sess.up != nil {
		s.Since = e.sess.since.Unix()
		s.Rx, s.Tx = netcfg.Traffic()
	}
	return s
}

// lanAddrs lists the addresses at which other devices can reach a proxy that
// listens on host, the most likely one first.
func lanAddrs(host string) []string {
	out := []string{}
	a, err := netip.ParseAddr(host)
	if err != nil || a.IsLoopback() {
		return out
	}
	if !a.IsUnspecified() {
		return append(out, host)
	}
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || strings.HasPrefix(i.Name, "openinit") {
			continue
		}
		addrs, _ := i.Addrs()
		for _, n := range addrs {
			if n, ok := n.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
				out = append(out, n.IP.String())
			}
		}
	}
	// Home networks use 192.168; 172.16 and up mostly belong to virtual machines.
	rank := func(s string) int {
		first, _, _ := strings.Cut(s, ".")
		return slices.Index([]string{"192", "10", "172"}, first)
	}
	slices.SortStableFunc(out, func(a, b string) int { return rank(a) - rank(b) })
	return out[:min(len(out), 3)]
}

// ---- profiles ----

func (e *Engine) Profiles() []Profile {
	l := e.store.profiles()
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range l {
		l[i] = l[i].public()
		for j := range l[i].Servers {
			l[i].Servers[j].Delay = e.delays[l[i].ID][l[i].Servers[j].Name]
		}
	}
	return l
}

func (e *Engine) Import(name, config, user, pass string) (Profile, []string, error) {
	p, warnings, err := newProfile(name, config, user, pass)
	if err != nil {
		return p, nil, fail("config", err)
	}
	if err := e.store.saveProfile(p); err != nil {
		return p, nil, fail("internal", err)
	}
	e.notify("profiles")
	return p.public(), warnings, nil
}

func (e *Engine) DeleteProfile(id string) error {
	e.op.Lock()
	defer e.op.Unlock()
	e.mu.Lock()
	busy := e.sess != nil && e.sess.profile.ID == id
	e.mu.Unlock()
	if busy {
		return fail("busy", errors.New("disconnect before deleting this profile"))
	}
	if _, err := e.store.profile(id); err != nil {
		return fail("no_profile", err)
	}
	path, _ := e.store.profilePath(id)
	if err := os.Remove(path); err != nil {
		return fail("internal", err)
	}
	e.notify("profiles")
	e.mu.Lock()
	delete(e.delays, id)
	e.mu.Unlock()
	return nil
}

func (e *Engine) RenameProfile(id, name string) error {
	return e.editProfile(id, func(p *Profile) error {
		name = strings.TrimSpace(name)
		if name == "" || len(name) > 200 || strings.ContainsAny(name, "\n\r\x00") {
			return errors.New("the profile needs a name")
		}
		p.Name = name
		return nil
	})
}

// SetCredentials stores a login. An empty password forgets the saved one.
func (e *Engine) SetCredentials(id, user, pass string) error {
	return e.editProfile(id, func(p *Profile) error {
		p.Username, p.Password = user, pass
		return nil
	})
}

func (e *Engine) editProfile(id string, f func(*Profile) error) error {
	p, err := e.store.profile(id)
	if err != nil {
		return fail("no_profile", err)
	}
	if err := f(&p); err != nil {
		return fail("invalid", err)
	}
	if err := e.store.saveProfile(p); err != nil {
		return fail("internal", err)
	}
	e.notify("profiles")
	return nil
}

// ---- settings ----

func (e *Engine) Settings() Settings {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.set.clone()
}

func (s Settings) clone() Settings {
	for _, l := range []*[]string{&s.ExcludeApps, &s.IncludeApps, &s.DirectDomains, &s.VPNDomains, &s.VPNDNS, &s.DirectDNS} {
		*l = append([]string{}, *l...)
	}
	return s
}

// UpdateSettings merges a JSON object into the settings and applies the result
// to the running session.
func (e *Engine) UpdateSettings(patch string) error {
	return e.changeSettings(func(s *Settings) error {
		d := json.NewDecoder(strings.NewReader(patch))
		d.DisallowUnknownFields()
		return d.Decode(s)
	})
}

func without(l, gone []string) []string {
	set := make(map[string]bool, len(gone))
	for _, x := range gone {
		set[x] = true
	}
	return slices.DeleteFunc(l, func(x string) bool { return set[x] })
}

// EditList changes a list setting. "add" and "remove" take one entry, "add-list"
// and "set" a text with many; "set" replaces what was there.
func (e *Engine) EditList(list, op, value string) error {
	return e.changeSettings(func(s *Settings) error {
		lists := map[string]*[]string{"exclude_apps": &s.ExcludeApps, "include_apps": &s.IncludeApps,
			"direct_domains": &s.DirectDomains, "vpn_domains": &s.VPNDomains}
		l := lists[list]
		if l == nil {
			return errors.New("unknown list " + list)
		}
		if op == "set" || op == "add-list" {
			parse := apps.ParseList
			if strings.HasSuffix(list, "_domains") {
				parse = policy.ParseDomains
			}
			values, bad := parse(value)
			if len(bad) > 0 {
				more := ""
				if len(bad) > 5 {
					more = fmt.Sprintf(" and %d more", len(bad)-5)
				}
				return &Error{"bad_list", "not valid: " + strings.Join(bad[:min(len(bad), 5)], ", ") + more}
			}
			// A domain in both lists would be ambiguous.
			other := map[string]*[]string{"direct_domains": &s.VPNDomains, "vpn_domains": &s.DirectDomains}[list]
			if other != nil {
				*other = without(*other, values)
			}
			if op == "set" {
				*l = values
			} else {
				*l = append(*l, values...)
			}
			return nil
		}
		if strings.HasSuffix(list, "_domains") {
			n, err := policy.NormalizeDomain(value)
			if err != nil {
				return err
			}
			value = n
		}
		remove := func(l *[]string) { *l = slices.DeleteFunc(*l, func(x string) bool { return x == value }) }
		switch op {
		case "add":
			// A domain in both lists would be ambiguous.
			if list == "direct_domains" {
				remove(&s.VPNDomains)
			} else if list == "vpn_domains" {
				remove(&s.DirectDomains)
			}
			*l = append(*l, value)
		case "remove":
			if !slices.Contains(*l, value) {
				return fmt.Errorf("%s is not in the list", value)
			}
			remove(l)
		default:
			return errors.New("unknown operation " + op)
		}
		return nil
	})
}

func (e *Engine) changeSettings(f func(*Settings) error) error {
	e.op.Lock()
	defer e.op.Unlock()
	s := e.Settings()
	old := e.Settings()
	if err := f(&s); err != nil {
		if ce := (*Error)(nil); errors.As(err, &ce) {
			return err
		}
		return fail("invalid", err)
	}
	if err := s.normalize(); err != nil {
		return fail("invalid", err)
	}
	if err := e.store.saveSettings(s); err != nil {
		return fail("internal", err)
	}
	e.applySettings(s)
	err := e.converge()
	if err != nil { // e.g. the proxy port is taken: go back to what worked
		e.logf("could not apply the new settings: %v", err)
		e.store.saveSettings(old)
		e.applySettings(old)
		if e2 := e.converge(); e2 != nil {
			e.logf("could not restore the old settings: %v", e2)
		}
	}
	e.notify("settings")
	e.notify("state")
	return err
}

func (e *Engine) applySettings(s Settings) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.set = s
	var servers []string
	if e.sess != nil {
		servers = e.sess.profile.Remotes
	}
	e.rebuildPolicy(servers)
}

// ---- connection ----

func (e *Engine) Connect(id string) error {
	e.op.Lock()
	defer e.op.Unlock()
	if id == "" {
		id = e.Settings().LastProfile
		if l := e.store.profiles(); id == "" && len(l) == 1 {
			id = l[0].ID
		}
	}
	p, err := e.store.profile(id)
	if err != nil {
		return fail("no_profile", errors.New("choose a profile first"))
	}
	e.stopProcess()

	e.mu.Lock()
	if !e.set.KillSwitch && e.applied != nil {
		e.mu.Unlock()
		e.teardown()
		e.mu.Lock()
	}
	e.set.LastProfile = p.ID
	set := e.set.clone()
	e.rebuildPolicy(p.Remotes)
	s := &session{profile: p, rejected: map[string]bool{}}
	e.sess = s
	e.state = State{Status: Connecting, ProfileID: p.ID, ProfileName: p.Name, Server: p.Server, OtherVPN: netcfg.OtherVPN()}
	e.mu.Unlock()
	e.store.saveSettings(set)

	e.logf("connecting to %s", p.Name)
	code := "openvpn"
	if p.Kind == KindOpenVPN {
		err = e.startOpenVPN(s)
	} else {
		code = "v2ray"
		err = e.startV2Ray(s)
	}
	if err != nil {
		e.ended(s, err.Error())
		return fail(code, err)
	}
	go e.handle(s)
	e.notify("state")
	return nil
}

func (e *Engine) startOpenVPN(s *session) error {
	netcfg.SetDevice(netcfg.Dev)
	opts := ovpn.Options{Binary: e.cfg.OpenVPN, RunDir: e.cfg.RunDir, Dev: netcfg.Dev, Config: s.profile.Config, Hook: e.cfg.Hook}
	if runtime.GOOS == "windows" {
		opts.PickRemote = e.pickRemote
	}
	if err := netcfg.Prepare(e.cfg.OpenVPN); err != nil {
		return err
	}
	if opts.PickRemote != nil {
		if err := e.prepareServers(s.profile.Config); err != nil {
			return err
		}
	}
	p, err := ovpn.Start(opts)
	if err == nil {
		s.proc = p
	}
	return err
}

// pickRemote resolves a server name and keeps the server reachable outside the
// tunnel. Only Windows needs it: there, routes and not marks separate the two.
func (e *Engine) pickRemote(host string) (string, error) {
	addrs, err := e.resolveServer(host)
	if err != nil {
		return "", err
	}
	if err := netcfg.AddServers(addrs); err != nil {
		return "", err
	}
	// A server may have several addresses. Try another one every time.
	n := e.tries.Add(1) - 1
	return addrs[int(n)%len(addrs)].String(), nil
}

func (e *Engine) resolveServer(host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	_, addrs, err := e.dns.Lookup(ctx, host)
	if err != nil || len(addrs) == 0 {
		// The system also knows the hosts file.
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		if addrs, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host); err != nil {
			return nil, fmt.Errorf("cannot find the server %s: %w", host, err)
		}
		for i := range addrs {
			addrs[i] = addrs[i].Unmap()
		}
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("cannot find the server %s", host)
	}
	slices.SortStableFunc(addrs, func(a, b netip.Addr) int { return a.BitLen() - b.BitLen() }) // IPv4 first
	return addrs, nil
}

// prepareServers does the same for a proxy the config connects through, which
// openvpn does not ask about.
func (e *Engine) prepareServers(config string) error {
	for l := range strings.Lines(config) {
		if f := strings.Fields(l); len(f) > 1 && (f[0] == "http-proxy" || f[0] == "socks-proxy") {
			if _, err := e.pickRemote(strings.Trim(f[1], `"`)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) current(s *session) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sess == s && !s.stopping
}

func (e *Engine) handle(s *session) {
	for ev := range s.proc.Events() {
		switch ev.Kind {
		case ovpn.EvLog:
			e.addLog(ev.Text)
			if ev.IsError && e.current(s) {
				e.problem(ev.Text)
			}
		case ovpn.EvState:
			if !e.current(s) {
				continue
			}
			if ev.State == "CONNECTED" {
				go e.connected(s, ev) // needs op, which Disconnect may hold while waiting for us
				continue
			}
			e.setState(func(st *State) {
				st.Step = ev.State
				if s.up != nil {
					st.Status = Reconnecting
				} else if st.Status != NeedAuth || ev.State == "AUTH" {
					st.Status = Connecting
				}
			})
		case ovpn.EvAuth:
			e.askAuth(s, ev)
		case ovpn.EvAuthFailed:
			e.mu.Lock()
			s.rejected[ev.AuthType] = true
			e.mu.Unlock()
			e.logf("the server rejected the login")
		case ovpn.EvExit:
			go func() {
				e.op.Lock()
				defer e.op.Unlock()
				if e.current(s) {
					e.ended(s, ev.Text)
				}
			}()
		}
	}
}

// problem records why connecting is slow or failing. OpenVPN follows a useful
// message with generic ones, which must not hide it.
func (e *Engine) problem(text string) {
	for _, generic := range []string{"TLS handshake failed", "TLS object -> incoming", "TLS_ERROR", "OpenSSL: error"} {
		if strings.Contains(text, generic) {
			e.mu.Lock()
			known := e.state.LastProblem != ""
			e.mu.Unlock()
			if known {
				return
			}
		}
	}
	e.setState(func(st *State) { st.LastProblem = text })
}

func (e *Engine) askAuth(s *session, ev ovpn.Event) {
	e.mu.Lock()
	user, pass := s.profile.Username, s.profile.Password
	if ev.AuthType != "Auth" {
		user, pass = "", s.profile.KeyPass
	}
	failed := s.rejected[ev.AuthType]
	e.mu.Unlock()
	if pass != "" && !failed && ev.Challenge == "" {
		s.proc.Auth(ev.AuthType, user, pass, "", false)
		return
	}
	e.setState(func(st *State) {
		st.Status = NeedAuth
		st.Auth = &AuthRequest{Type: ev.AuthType, Username: user, Challenge: ev.Challenge, Echo: ev.Echo, Failed: failed}
	})
}

// SubmitAuth answers the pending AuthRequest.
func (e *Engine) SubmitAuth(user, pass, otp string, remember bool) error {
	e.mu.Lock()
	s, req := e.sess, e.state.Auth
	if s == nil || req == nil {
		e.mu.Unlock()
		return fail("invalid", errors.New("no login is pending"))
	}
	e.state.Auth, e.state.Status = nil, Connecting
	delete(s.rejected, req.Type)
	// Kept in memory for reconnects, on disk only when asked to.
	if req.Type == "Auth" {
		s.profile.Username, s.profile.Password = user, pass
	} else {
		s.profile.KeyPass = pass
	}
	id := s.profile.ID
	e.mu.Unlock()
	if err := s.proc.Auth(req.Type, user, pass, otp, req.Challenge != ""); err != nil {
		e.setState(func(st *State) { st.Auth, st.Status = req, NeedAuth })
		return fail("invalid", err)
	}
	e.editProfile(id, func(p *Profile) error {
		switch {
		case req.Type != "Auth" && remember:
			p.KeyPass = pass
		case req.Type == "Auth":
			p.Username = user
			if remember {
				p.Password = pass
			}
		}
		return nil
	})
	e.notify("state")
	return nil
}

// connected installs routing once the tunnel is up.
func (e *Engine) connected(s *session, ev ovpn.Event) {
	e.op.Lock()
	defer e.op.Unlock()
	if !e.current(s) {
		return
	}
	e.mu.Lock()
	first := s.up == nil
	if ev.Up != nil {
		s.readEnv(ev.Up)
	}
	if first {
		s.since = time.Now()
	}
	noEnv := s.up == nil
	e.mu.Unlock()
	if noEnv {
		e.abort(s, "network", errors.New("openvpn did not report the tunnel settings"))
		return
	}
	if err := e.converge(); err != nil {
		code, ce := "network", (*Error)(nil)
		if errors.As(err, &ce) {
			code = ce.Code
		}
		e.abort(s, code, err)
		return
	}
	v2 := s.profile.Kind != KindOpenVPN
	if v2 {
		e.logf("connected through %s", ev.Remote)
	} else {
		e.logf("connected, address %s", s.up["ifconfig_local"])
	}
	e.setState(func(st *State) {
		st.Status, st.Step, st.Auth, st.LastProblem = Connected, "", nil, ""
		if !v2 { // the address inside a V2Ray tunnel says nothing
			st.IP, st.IP6 = s.up["ifconfig_local"], s.up["ifconfig_ipv6_local"]
		}
		if ev.Remote != "" {
			st.Server = ev.Remote
		}
	})
}

// readEnv extracts what the server pushed from the up script's environment.
func (s *session) readEnv(env map[string]string) {
	s.up = env
	s.ipv6 = env["ifconfig_ipv6_local"] != ""
	s.gateway4, _ = netip.ParseAddr(cmp.Or(env["route_vpn_gateway"], env["ifconfig_remote"]))
	s.gateway6, _ = netip.ParseAddr("fe80::8") // the TAP driver answers for it
	s.dns, s.extra, s.vpnNets, s.direct = nil, nil, nil, nil
	addDNS := func(v string) {
		if a, err := netip.ParseAddr(strings.Trim(v, "[]")); err == nil && !slices.Contains(s.dns, a.String()) {
			s.dns = append(s.dns, a.String())
		}
	}
	for i := 1; env[fmt.Sprintf("foreign_option_%d", i)] != ""; i++ {
		if f := strings.Fields(env[fmt.Sprintf("foreign_option_%d", i)]); len(f) == 3 && strings.HasPrefix(f[1], "DNS") {
			addDNS(f[2])
		}
	}
	var keys []string
	for k := range env {
		if strings.HasPrefix(k, "dns_server_") && strings.Contains(k, "_address_") {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		addDNS(env[k])
	}
	for _, a := range netcfg.TunnelDNS() {
		addDNS(a)
	}
	add := func(p netip.Prefix, viaNet bool) {
		p = p.Masked()
		switch {
		case p.Bits() <= 1: // a default route; the mode decides about that
		case viaNet:
			s.direct = append(s.direct, p)
		case policy.IsPrivate(p.Addr()):
			s.extra = append(s.extra, p)
		default:
			s.vpnNets = append(s.vpnNets, p)
		}
	}
	for i := 1; env[fmt.Sprintf("route_network_%d", i)] != ""; i++ {
		n := strconv.Itoa(i)
		a, err := netip.ParseAddr(env["route_network_"+n])
		mask := net.ParseIP(env["route_netmask_"+n]).To4()
		if err != nil || mask == nil {
			continue
		}
		bits, _ := net.IPMask(mask).Size()
		add(netip.PrefixFrom(a, bits), env["route_gateway_"+n] != "" && env["route_gateway_"+n] == env["route_net_gateway"])
	}
	for i := 1; env[fmt.Sprintf("route_ipv6_network_%d", i)] != ""; i++ {
		if p, err := netip.ParsePrefix(env[fmt.Sprintf("route_ipv6_network_%d", i)]); err == nil && p.Bits() > 3 {
			add(p, false)
		}
	}
}

func (e *Engine) abort(s *session, code string, err error) {
	e.logf("connection failed: %v", err)
	e.stopProcess()
	e.teardown()
	e.mu.Lock()
	e.sess = nil
	e.mu.Unlock()
	e.setState(func(st *State) {
		*st = State{Status: Disconnected, ProfileID: st.ProfileID, ProfileName: st.ProfileName, ErrorCode: code, Error: err.Error()}
	})
}

// ended handles a process that quit by itself. Called with op held.
func (e *Engine) ended(s *session, why string) {
	e.mu.Lock()
	hold := e.applied != nil && e.set.KillSwitch
	code, msg := "openvpn", e.state.LastProblem
	if s.profile.Kind != KindOpenVPN {
		code = "v2ray"
	}
	if msg == "" {
		msg = why
	}
	if s.rejected["Auth"] || s.rejected["Private Key"] {
		code, msg = "auth_failed", "the login was rejected"
	}
	if !hold {
		e.sess = nil
	} else {
		s.stopping = true
	}
	e.mu.Unlock()
	if !hold {
		e.teardown()
	}
	if hold && s.up != nil {
		if err := e.converge(); err != nil {
			e.logf("%v", err)
		}
	}
	e.logf("the VPN stopped: %s", msg)
	e.setState(func(st *State) {
		*st = State{Status: Disconnected, ProfileID: st.ProfileID, ProfileName: st.ProfileName, ErrorCode: code, Error: msg}
		if hold {
			st.Status = Blocked
		}
	})
}

// stopProcess ends openvpn but leaves the firewall as it is.
func (e *Engine) stopProcess() {
	e.mu.Lock()
	s := e.sess
	if s != nil {
		s.stopping = true
	}
	e.mu.Unlock()
	if s != nil && s.proc != nil {
		s.proc.Stop()
	}
}

func (e *Engine) Disconnect() error {
	e.op.Lock()
	defer e.op.Unlock()
	e.disconnect()
	return nil
}

func (e *Engine) disconnect() {
	e.mu.Lock()
	active := e.sess != nil || e.applied != nil
	e.mu.Unlock()
	if active {
		e.setState(func(st *State) { st.Status, st.Auth = Disconnecting, nil })
		e.stopProcess()
		e.teardown()
		e.logf("disconnected")
	}
	e.mu.Lock()
	e.sess = nil
	e.rebuildPolicy(nil)
	e.mu.Unlock()
	e.setState(func(st *State) {
		*st = State{Status: Disconnected, ProfileID: st.ProfileID, ProfileName: st.ProfileName}
	})
}

// Resume reconnects after sleep, when the old session is most likely dead.
func (e *Engine) Resume() {
	e.mu.Lock()
	s := e.sess
	ok := s != nil && !s.stopping && s.up != nil
	e.mu.Unlock()
	if ok {
		e.logf("woke up from sleep, reconnecting")
		s.proc.Restart()
	}
}

func (e *Engine) AutoConnect() {
	s := e.Settings()
	if s.AutoConnect && s.LastProfile != "" {
		if err := e.Connect(s.LastProfile); err != nil {
			e.logf("auto-connect: %v", err)
		}
	}
}

func (e *Engine) Shutdown() {
	e.op.Lock()
	defer e.op.Unlock()
	e.stopHotspot()
	e.disconnect()
}

// ---- applying ----

func (e *Engine) plan() netcfg.Plan {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.sess
	p := netcfg.Plan{Dev: netcfg.Dev, Tunnel: e.set.Tunnels(), OnlyListed: e.set.Split == SplitListed, IPv6: s.ipv6,
		DirectNets: slices.Concat(e.pol.Iran4, e.pol.Iran6, s.direct), VPNNets: s.vpnNets, ExtraNets: s.extra,
		Gateway4: s.gateway4, Gateway6: s.gateway6,
		AppScopes: e.scopes}
	if !netcfg.TunnelExists() || (runtime.GOOS == "windows" && s.stopping) {
		p.Down = true
	}
	for a, name := range e.learned {
		switch e.pol.Domain(name) {
		case policy.Direct:
			p.DirectAddrs = append(p.DirectAddrs, a)
		case policy.VPN:
			p.VPNAddrs = append(p.VPNAddrs, a)
		}
	}
	if e.hs != nil {
		p.HotspotIf, p.HotspotVPN = e.hs.Interface(), e.set.Hotspot.ViaVPN
	}
	return p
}

// converge brings the system in line with settings and session. It does
// nothing until the first connect. Called with op held.
func (e *Engine) converge() error {
	e.mu.Lock()
	ready := e.sess != nil && e.sess.up != nil
	set := e.set.clone()
	hs := e.hs
	e.mu.Unlock()
	if !ready {
		return nil
	}
	p := e.plan()

	if p.Tunnel {
		for i, a := range netcfg.DNSListen() {
			if err := e.dns.Listen(a); err != nil && i == 0 { // others are absent without IPv6
				return fail("dns_port", err)
			}
		}
	}
	// On Windows the hotspot's own DNS service asks the system, and so us.
	if hs != nil && runtime.GOOS == "linux" {
		if err := e.dns.Listen(netip.AddrPortFrom(hs.Address(), netcfg.DNSPort).String()); err != nil {
			return fail("dns_port", err)
		}
	}

	if addr := net.JoinHostPort(set.ProxyHost, strconv.Itoa(set.ProxyPort)); !set.Proxies() {
		e.stopProxy()
	} else if e.proxyAddr != addr {
		e.stopProxy()
		if err := e.proxy.Start(addr); err != nil {
			code := "proxy_port"
			if netcfg.NoSuchAddress(err) {
				code = "proxy_host"
			}
			return fail(code, err)
		}
		e.proxyAddr = addr
		if a, err := netip.ParseAddr(set.ProxyHost); err == nil && !a.IsLoopback() {
			e.proxyOpen = true
			if err := netcfg.AllowIncoming(true); err != nil {
				e.logf("other devices may not reach the proxy, the system's firewall could not be opened: %v", err)
			}
		}
	}

	if err := p.Apply(); err != nil {
		return fail("network", err)
	}
	e.mu.Lock()
	e.applied = &p
	e.mu.Unlock()
	if netcfg.TunnelExists() {
		if err := p.ApplyRoutes(); err != nil {
			return fail("network", err)
		}
	}

	matchers := set.ExcludeApps
	if p.OnlyListed {
		matchers = set.IncludeApps
	}
	if p.Tunnel && len(matchers) > 0 {
		if !e.tracking {
			if err := e.tracker.Start(); err != nil {
				return fail("apps", err)
			}
			e.tracking = true
		}
		if err := e.tracker.Set(matchers, p.OnlyListed); err != nil {
			return fail("apps", err)
		}
	} else if e.tracking {
		e.tracker.Stop()
		e.tracking = false
		e.scopesChanged(nil)
	}
	netcfg.SetSystemDNS(p.Tunnel)
	if hs != nil {
		if runtime.GOOS == "windows" && set.Hotspot.ViaVPN && (!p.Tunnel || p.OnlyListed) {
			return fail("hotspot", errors.New("on Windows the hotspot can share the VPN only when the whole system uses it"))
		}
		if err := hs.Share(set.Hotspot.ViaVPN && !p.Down); err != nil {
			return fail("hotspot", err)
		}
	}
	return nil
}

func (e *Engine) stopProxy() {
	e.proxy.Stop()
	e.proxyAddr = ""
	if e.proxyOpen {
		e.proxyOpen = false
		netcfg.AllowIncoming(false)
	}
}

func (e *Engine) scopesChanged(scopes []string) {
	e.mu.Lock()
	e.scopes = scopes
	installed := e.applied != nil
	e.mu.Unlock()
	if installed {
		if err := netcfg.SetAppScopes(scopes); err != nil {
			log.Printf("app rules: %v", err) // a scope vanished; the next scan fixes it
		}
	}
}

// networkChanged runs when the machine moved to another physical network.
func (e *Engine) networkChanged() {
	e.op.Lock()
	defer e.op.Unlock()
	e.logf("the network changed")
	e.mu.Lock()
	s := e.sess
	e.mu.Unlock()
	if s != nil && !s.stopping {
		if p, ok := s.proc.(*v2ray.Process); ok {
			p.SetInterface(netcfg.Physical(s.profile.Source.Addrs()))
		}
	}
	if err := e.converge(); err != nil {
		e.logf("%v", err)
	}
}

// isDirect classifies an address for the app rules.
func (e *Engine) isDirect(a netip.Addr) bool {
	e.mu.Lock()
	pol := e.pol
	name, known := e.learned[a]
	e.mu.Unlock()
	return pol.Addr(a) == policy.Direct || (known && pol.Domain(name) == policy.Direct)
}

func (e *Engine) teardown() {
	if e.tracking {
		e.tracker.Stop()
		e.tracking = false
	}
	e.stopProxy()
	netcfg.Clear()
	e.mu.Lock()
	e.applied, e.scopes = nil, nil
	e.learned = map[netip.Addr]string{}
	e.mu.Unlock()
	netcfg.SetSystemDNS(false)
	e.dns.Close("")
	e.mu.Lock()
	shared := e.hs
	e.mu.Unlock()
	if shared != nil {
		if err := shared.Share(false); err != nil {
			e.logf("hotspot: %v", err)
		}
	}
}

// ---- DNS ----

func (e *Engine) learn(name string, c policy.Class, addrs []netip.Addr) {
	e.mu.Lock()
	var fresh []netip.Addr
	for _, a := range addrs {
		old, ok := e.learned[a]
		if (!ok || e.pol.Domain(old) != c) && len(e.learned) < 60000 {
			e.learned[a] = name
			fresh = append(fresh, a)
		}
	}
	installed := e.applied != nil
	e.mu.Unlock()
	if installed && len(fresh) > 0 {
		if err := netcfg.AddAddrs(c == policy.VPN, fresh); err != nil {
			log.Printf("domain rules: %v", err)
		}
	}
}

var (
	fallbackVPN    = []string{"1.1.1.1", "8.8.8.8"}
	fallbackDirect = []string{"217.218.155.155", "8.8.8.8"}
)

func (e *Engine) upstreams(vpn bool) []string {
	e.mu.Lock()
	var l []string
	if vpn {
		l = slices.Clone(e.set.VPNDNS)
		if len(l) == 0 && e.sess != nil {
			l = append(slices.Clone(e.sess.dns), fallbackVPN...)
		}
	} else {
		l = slices.Clone(e.set.DirectDNS)
	}
	e.mu.Unlock()
	if !vpn && len(l) == 0 {
		l = append(netcfg.SystemDNS(), fallbackDirect...)
	}
	for i, s := range l {
		l[i] = net.JoinHostPort(s, "53")
	}
	return uniq(l)
}

// ---- hotspot ----

func (e *Engine) StartHotspot() error {
	e.op.Lock()
	defer e.op.Unlock()

	e.stopHotspot()
	s := e.Settings().Hotspot
	h, err := e.cfg.StartHotspot(hotspot.Options{SSID: s.SSID, Password: s.Password, Band: s.Band})
	if err != nil {
		e.logf("hotspot: %v", err)
		return fail("hotspot", err)
	}
	e.mu.Lock()
	e.hs = h
	e.mu.Unlock()
	if err := e.converge(); err != nil {
		// Without the rules the clients would bypass the VPN unnoticed.
		e.stopHotspot()
		return err
	}
	e.logf("hotspot %q started on %s", s.SSID, h.Interface())
	e.notify("state")
	return nil
}

func (e *Engine) StopHotspot() error {
	e.op.Lock()
	defer e.op.Unlock()
	e.stopHotspot()
	return nil
}

func (e *Engine) stopHotspot() {
	e.mu.Lock()
	h := e.hs
	e.hs = nil
	e.mu.Unlock()
	if h == nil {
		return
	}
	addr := h.Address()
	h.Stop()
	e.dns.Close(netip.AddrPortFrom(addr, netcfg.DNSPort).String())
	if err := e.converge(); err != nil {
		e.logf("%v", err)
	}
	e.logf("hotspot stopped")
	e.notify("state")
}

func (e *Engine) HotspotClients() []hotspot.Client {
	e.mu.Lock()
	h := e.hs
	e.mu.Unlock()
	if h == nil {
		return []hotspot.Client{}
	}
	return h.Clients()
}

func (e *Engine) watchHotspot() {
	for range time.Tick(5 * time.Second) {
		e.mu.Lock()
		h := e.hs
		e.mu.Unlock()
		if h != nil && !h.Alive() {
			e.op.Lock()
			if e.hs == h {
				e.stopHotspot()
			}
			e.op.Unlock()
		}
	}
}

// ---- lists ----

const listURL = "https://raw.githubusercontent.com/ipverse/rir-ip/master/country/ir/"

// UpdateLists downloads fresh Iran address ranges, through the VPN if it is up.
func (e *Engine) UpdateLists() (int, error) {
	e.mu.Lock()
	up := e.sess != nil && e.sess.up != nil && !e.sess.stopping
	e.mu.Unlock()
	d := &net.Dialer{Timeout: 15 * time.Second}
	if up {
		d.Control = mark.Control(mark.OwnVPN, netcfg.Dev)
	}
	tr := &http.Transport{DialContext: d.DialContext, ForceAttemptHTTP2: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: time.Minute}
	total := 0
	files := map[string][]byte{}
	for _, f := range []struct {
		url, name string
		v4        bool
	}{{"ipv4-aggregated.txt", policy.File4, true}, {"ipv6-aggregated.txt", policy.File6, false}} {
		r, err := client.Get(listURL + f.url)
		if err != nil {
			return 0, fail("download", err)
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		r.Body.Close()
		if err == nil && r.StatusCode != 200 {
			err = errors.New("the server answered " + r.Status)
		}
		if err != nil {
			return 0, fail("download", err)
		}
		l, err := policy.ParsePrefixes(string(data), f.v4)
		if err != nil {
			return 0, fail("download", err)
		}
		total += len(l)
		files[f.name] = data
	}
	dir := filepath.Join(e.cfg.StateDir, "lists")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, fail("internal", err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return 0, fail("internal", err)
		}
	}
	return total, e.changeSettings(func(*Settings) error { return nil })
}
