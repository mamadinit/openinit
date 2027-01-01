package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"openinit/internal/mark"
	"openinit/internal/netcfg"
	"openinit/internal/v2ray"
	"openinit/internal/version"
)

// coreOptions fills in what every run of the V2Ray core needs.
func (e *Engine) coreOptions(dir string, src v2ray.Source) (v2ray.Options, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.plainAddr == "" {
		// A port has to be free for UDP and TCP, and Windows reserves many of
		// them for one of the two.
		var err error
		for range 50 {
			var c net.PacketConn
			if c, err = net.ListenPacket("udp4", "127.0.0.1:0"); err != nil {
				continue
			}
			addr := c.LocalAddr().String()
			c.Close()
			if err = e.plain.Listen(addr); err == nil {
				e.plainAddr = addr
				break
			}
		}
		if err != nil {
			return v2ray.Options{}, err
		}
	}
	o := v2ray.Options{Binary: e.cfg.V2Ray, Dir: dir, DNS: e.plainAddr, Source: src, Interface: netcfg.Physical(src.Addrs())}
	if runtime.GOOS == "linux" {
		o.Mark = mark.OwnDirect
	}
	return o, nil
}

func (e *Engine) startV2Ray(s *session) error {
	netcfg.SetDevice(netcfg.CoreDev)
	if s.profile.Source == nil || s.profile.Source.Len() == 0 {
		return errors.New("this subscription has no servers; update it first")
	}
	o, err := e.coreOptions(filepath.Join(e.cfg.RunDir, "core"), *s.profile.Source)
	if err != nil {
		return err
	}
	o.Dev, o.Server = netcfg.CoreDev, s.profile.Selected
	e.mu.Lock()
	delays := e.delays[s.profile.ID]
	for name, d := range delays {
		if d > 0 {
			o.Prefer = append(o.Prefer, name)
		}
	}
	slices.SortFunc(o.Prefer, func(a, b string) int { return delays[a] - delays[b] })
	e.mu.Unlock()
	p, err := v2ray.Start(o)
	if err == nil {
		s.proc = p
	}
	return err
}

// helper runs f with a core that carries no traffic.
func (e *Engine) helper(f func(dir string) error) error {
	dir, err := os.MkdirTemp(e.cfg.RunDir, "test-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	return f(dir)
}

func (e *Engine) listServers(src v2ray.Source) (out []v2ray.Server, err error) {
	err = e.helper(func(dir string) error {
		o, err := e.coreOptions(dir, src)
		if err != nil {
			return err
		}
		p, err := v2ray.Start(o)
		if err != nil {
			return err
		}
		defer p.Stop()
		out, err = p.Servers()
		if err == nil && len(out) == 0 {
			err = errors.New("none of the servers can be used")
		}
		return err
	})
	return
}

func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 || strings.ContainsAny(name, "\n\r\x00") {
		return "", errors.New("the profile needs a name")
	}
	return name, nil
}

// clip shortens a name from a link, which can be anything.
func clip(name string) string {
	name = strings.Join(strings.Fields(strings.ReplaceAll(name, "\x00", "")), " ")
	if r := []rune(name); len(r) > 60 {
		name = string(r[:60])
	}
	return name
}

// AddServers adds every share link in text as a profile of its own. A Clash
// file becomes one list. name applies if there is only one result.
func (e *Engine) AddServers(text, name string) ([]Profile, error) {
	if v2ray.IsSubscription(text) {
		return nil, fail("is_subscription", errors.New("this is the address of a subscription, not a server"))
	}
	if len(text) > maxList {
		return nil, fail("config", errors.New("the text is too long"))
	}
	links := v2ray.SplitLinks(text)
	if len(links) == 0 {
		src, err := v2ray.Parse(text)
		if err != nil {
			return nil, fail("bad_link", err)
		}
		if name == "" {
			name = "Clash"
		}
		p := Profile{ID: newID(), Kind: KindSubscription, Name: clip(name), Source: &src, Updated: time.Now().Unix()}
		if p.Servers, err = e.listServers(src); err != nil {
			return nil, fail("bad_link", err)
		}
		return e.addProfiles([]Profile{p})
	}
	if len(links) > 200 {
		return nil, fail("bad_link", errors.New("these are too many servers to add one by one; add the subscription instead"))
	}
	var checked []v2ray.Server
	err := e.helper(func(dir string) error {
		o, err := e.coreOptions(dir, v2ray.Source{})
		if err == nil {
			checked, err = v2ray.Check(o, links)
		}
		return err
	})
	if err != nil {
		return nil, fail("v2ray", err)
	}
	var out []Profile
	for i, l := range links {
		if checked[i].Name == "" {
			continue
		}
		src, err := v2ray.Parse(l)
		if err != nil {
			continue
		}
		p := Profile{ID: newID(), Kind: KindServer, Name: clip(checked[i].Name), Link: l, Source: &src, Server: v2ray.Host(l), Servers: []v2ray.Server{checked[i]}}
		if len(links) == 1 && strings.TrimSpace(name) != "" {
			if p.Name, err = validName(name); err != nil {
				return nil, fail("invalid", err)
			}
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, fail("bad_link", errors.New("this link is incomplete or of a kind that is not supported"))
	}
	return e.addProfiles(out)
}

// addProfiles saves new profiles. A link that is already there is not added again.
func (e *Engine) addProfiles(l []Profile) ([]Profile, error) {
	have := e.store.profiles()
	for i, p := range l {
		old := slices.IndexFunc(have, func(h Profile) bool {
			return h.Kind == p.Kind && ((p.Link != "" && h.Link == p.Link) || (p.URL != "" && h.URL == p.URL))
		})
		if old >= 0 {
			if p.Kind == KindSubscription {
				p.ID, p.Name, p.Selected = have[old].ID, have[old].Name, have[old].Selected
			} else {
				p = have[old]
			}
		}
		if err := e.store.saveProfile(p); err != nil {
			return nil, fail("internal", err)
		}
		l[i] = p.public()
	}
	e.notify("profiles")
	return l, nil
}

// ---- subscriptions ----

const maxList = 8 << 20

// AddSubscription adds a list of servers that is kept up to date.
func (e *Engine) AddSubscription(address, name string) (Profile, error) {
	address = strings.TrimSpace(address)
	if !v2ray.IsSubscription(address) {
		if v2ray.IsLink(address) {
			return Profile{}, fail("is_server", errors.New("this is the link of a single server, not a subscription"))
		}
		return Profile{}, fail("bad_link", errors.New("the address of a subscription starts with https://"))
	}
	p := Profile{ID: newID(), Kind: KindSubscription, URL: address}
	title, err := e.fetchInto(&p)
	if err != nil {
		return Profile{}, err
	}
	if name = clip(name); name == "" {
		name = clip(title)
	}
	if name == "" {
		name = p.Server
	}
	p.Name = name
	l, err := e.addProfiles([]Profile{p})
	if err != nil {
		return Profile{}, err
	}
	return l[0], nil
}

// UpdateSubscription downloads the list again. A running connection takes the
// new servers over.
func (e *Engine) UpdateSubscription(id string) (Profile, error) {
	p, err := e.store.profile(id)
	if err != nil {
		return p, fail("no_profile", err)
	}
	if p.URL == "" {
		return p, fail("invalid", errors.New("this profile has no address to update from"))
	}
	if _, err := e.fetchInto(&p); err != nil {
		return p, err
	}
	e.op.Lock()
	defer e.op.Unlock()
	now, err := e.store.profile(id) // it may have been renamed or deleted meanwhile
	if err != nil {
		return p, fail("no_profile", err)
	}
	p.Name, p.Selected = now.Name, now.Selected
	gone := p.Selected != "" && !slices.ContainsFunc(p.Servers, func(s v2ray.Server) bool { return s.Name == p.Selected })
	if gone {
		e.logf("%s is no longer on the list, using the fastest server", p.Selected)
		p.Selected = ""
	}
	if err := e.store.saveProfile(p); err != nil {
		return p, fail("internal", err)
	}
	if c := e.running(id); c != nil {
		if gone {
			c.Select(v2ray.Auto)
		}
		if err := c.Reload(*p.Source); err != nil {
			e.logf("the connection keeps its old servers: %v", err)
		}
	}
	e.notify("profiles")
	return p.public(), nil
}

// running returns the core that serves this profile, if any.
func (e *Engine) running(id string) *v2ray.Process {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sess == nil || e.sess.stopping || e.sess.profile.ID != id {
		return nil
	}
	c, _ := e.sess.proc.(*v2ray.Process)
	return c
}

// fetchInto downloads the list of p and returns the title it came with.
func (e *Engine) fetchInto(p *Profile) (string, error) {
	u, err := url.Parse(p.URL)
	if err != nil {
		return "", fail("bad_link", errors.New("this address is not valid"))
	}
	p.Server = u.Hostname()
	// Services choose the format by the name of the program. Most send share
	// links to one they do not know; the others know Clash.
	var last error
	for _, agent := range []string{"openinit/" + version.String, "clash.meta"} {
		body, head, err := e.download(p.URL, agent)
		if err != nil {
			return "", fail("download", err)
		}
		src, err := v2ray.Parse(string(body))
		if err == nil {
			var servers []v2ray.Server
			if servers, err = e.listServers(src); err == nil {
				p.Source, p.Servers, p.Updated = &src, servers, time.Now().Unix()
				p.Used, p.Total, p.Expires = quota(head.Get("Subscription-Userinfo"))
				p.Interval = 24
				if h, err := strconv.Atoi(head.Get("Profile-Update-Interval")); err == nil && h > 0 {
					p.Interval = min(h, 24*30)
				}
				return title(head), nil
			}
		}
		last = err
	}
	return "", fail("bad_subscription", last)
}

func (e *Engine) download(address, agent string) ([]byte, http.Header, error) {
	e.mu.Lock()
	up := e.sess != nil && e.sess.up != nil && !e.sess.stopping
	marked := up || e.applied != nil // the kill switch would refuse anything else
	e.mu.Unlock()
	ways := []int{mark.OwnDirect}
	if up {
		ways = []int{mark.OwnVPN, mark.OwnDirect}
	}
	var last error
	for _, m := range ways {
		d := &net.Dialer{Timeout: 10 * time.Second}
		if marked {
			dev := ""
			if m == mark.OwnVPN {
				dev = netcfg.Dev
			}
			d.Control = mark.Control(m, dev)
		}
		tr := &http.Transport{DialContext: d.DialContext, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 10 * time.Second}
		client := &http.Client{Transport: tr, Timeout: 20 * time.Second}
		req, err := http.NewRequest("GET", address, nil)
		if err != nil {
			return nil, nil, errors.New("this address is not valid")
		}
		req.Header.Set("User-Agent", agent)
		r, err := client.Do(req)
		if err != nil {
			var ue *url.Error
			if errors.As(err, &ue) { // its text has the whole address, which is secret
				err = ue.Err
			}
			last = err
			tr.CloseIdleConnections()
			continue
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxList+1))
		r.Body.Close()
		tr.CloseIdleConnections()
		switch {
		case err != nil:
			last = err
		case r.StatusCode != 200:
			last = errors.New("the server answered " + r.Status)
		case len(body) > maxList:
			return nil, nil, errors.New("the list is too long")
		default:
			return body, r.Header, nil
		}
	}
	return nil, nil, last
}

// quota reads "upload=1; download=2; total=3; expire=4".
func quota(h string) (used, total uint64, expires int64) {
	for kv := range strings.SplitSeq(h, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(kv), "=")
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || f < 0 || f > 1e18 {
			continue
		}
		switch strings.ToLower(k) {
		case "upload", "download":
			used += uint64(f)
		case "total":
			total = uint64(f)
		case "expire":
			expires = int64(f)
		}
	}
	return
}

func title(h http.Header) string {
	t := h.Get("Profile-Title")
	if b, ok := strings.CutPrefix(t, "base64:"); ok {
		t = v2ray.Decode(b)
	}
	return t
}

// refreshSubscriptions updates the list in use, through the VPN.
func (e *Engine) refreshSubscriptions() {
	for range time.Tick(20 * time.Minute) {
		e.mu.Lock()
		id := ""
		if e.sess != nil && e.sess.up != nil && !e.sess.stopping {
			id = e.sess.profile.ID
		}
		e.mu.Unlock()
		if id == "" {
			continue
		}
		p, err := e.store.profile(id)
		if err != nil || p.URL == "" || time.Since(time.Unix(p.Updated, 0)) < time.Duration(max(p.Interval, 1))*time.Hour {
			continue
		}
		if _, err := e.UpdateSubscription(id); err != nil {
			e.logf("the subscription could not be updated: %v", err)
		}
	}
}

// ---- servers ----

// SelectServer chooses a server of a list; an empty name means the fastest.
func (e *Engine) SelectServer(id, name string) error {
	e.op.Lock()
	defer e.op.Unlock()
	err := e.editProfile(id, func(p *Profile) error {
		if p.Kind != KindSubscription {
			return errors.New("this profile has no list of servers")
		}
		if name != "" && !slices.ContainsFunc(p.Servers, func(s v2ray.Server) bool { return s.Name == name }) {
			return fmt.Errorf("no server named %q", name)
		}
		p.Selected = name
		return nil
	})
	if err != nil {
		return err
	}
	if c := e.running(id); c != nil {
		e.mu.Lock()
		e.sess.profile.Selected = name
		e.mu.Unlock()
		c.Select(name)
	}
	return nil
}

// TestServers measures how fast the servers of a profile answer, outside the VPN.
func (e *Engine) TestServers(id string) ([]v2ray.Server, error) {
	p, err := e.store.profile(id)
	if err != nil {
		return nil, fail("no_profile", err)
	}
	if p.Kind == KindOpenVPN || p.Source == nil {
		return nil, fail("invalid", errors.New("only V2Ray servers can be tested"))
	}
	var out []v2ray.Server
	err = e.helper(func(dir string) error {
		o, err := e.coreOptions(dir, *p.Source)
		if err != nil {
			return err
		}
		c, err := v2ray.Start(o)
		if err != nil {
			return err
		}
		defer c.Stop()
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
		defer cancel()
		if out, err = c.Test(ctx); errors.Is(err, context.DeadlineExceeded) {
			err = nil // a very long list; the rest stays untested
		}
		return err
	})
	if err != nil {
		return nil, fail("v2ray", err)
	}
	m := map[string]int{}
	for _, s := range out {
		m[s.Name] = s.Delay
	}
	e.mu.Lock()
	e.delays[id] = m
	e.mu.Unlock()
	e.notify("profiles")
	return out, nil
}
