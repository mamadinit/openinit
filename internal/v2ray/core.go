package v2ray

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"openinit/internal/ovpn"
)

const (
	mainGroup = "openinit-main"
	autoGroup = "openinit-auto"
	// Auto stands for the fastest server.
	Auto = ""
	// Hidden mark on the second variant of a Reality server, see variants.
	oldSuffix = "\u2063\u2063"

	// The core takes this address for the tunnel; the other one is the next hop.
	Address = "198.18.0.1"
	Gateway = "198.18.0.2"
)

// stagger is the time between two servers when many are tried at once.
const stagger = 12 * time.Millisecond

// TestURLs answer with an empty page. A server works if one is reachable through it.
var TestURLs = []string{"http://www.gstatic.com/generate_204", "http://cp.cloudflare.com/generate_204"}

type Options struct {
	Binary string
	Dir    string // private working directory; replaced on start
	Dev    string // name of the tunnel device; empty: only test servers
	DNS    string // resolver for the names of the servers, outside the VPN
	// How the core's own connections stay outside the tunnel.
	Mark      int    // Linux
	Interface string // Windows
	Source    Source
	Server    string   // Auto or a name
	Prefer    []string // servers to try first

	single []string // links that get a list each, see Check
}

type Server struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// Milliseconds; 0: not tested, -1: did not answer.
	Delay int `json:"delay"`
}

// Process is a running core. It reports with the events of an openvpn process,
// so that the engine can treat both alike.
type Process struct {
	opts   Options
	cmd    *exec.Cmd
	http   *http.Client
	secret string
	events chan ovpn.Event
	done   chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
	poke   chan struct{} // look now

	mu     sync.Mutex
	server string
	auto   bool   // the core chooses
	last   string // the server that worked last
	giveUp func() // ends the search for a server
	again  bool   // search again, even if the server works
	up     bool   // a server was found and works
	lists  []list
}

// list is one provider of the core: servers that share options.
type list struct {
	name     string
	content  string
	insecure bool
	old      bool
}

// lists splits a source into providers. Every Reality server comes in two
// variants: newer Xray servers insist on a post-quantum key exchange and older
// ones fail with it. Testing tells which one a server needs.
func (s Source) lists() []list {
	const pq = "support-x25519mlkem768"
	var out []list
	add := func(name string, links []string, insecure bool) {
		if len(links) == 0 {
			return
		}
		out = append(out, list{name: name, content: strings.Join(links, "\n") + "\n", insecure: insecure})
		var old []string
		for _, l := range links {
			if o := strings.Replace(l, "&"+pq+"=true", "&"+pq+"=false", 1); o != l {
				old = append(old, o)
			}
		}
		if len(old) > 0 {
			out = append(out, list{name: name + "-old", content: strings.Join(old, "\n") + "\n", insecure: insecure, old: true})
		}
	}
	add("links", s.Links, false)
	add("insecure", s.Insecure, true)
	if len(s.Proxies) > 0 {
		doc := func(l []any) string { b, _ := json.Marshal(map[string]any{"proxies": l}); return string(b) }
		out = append(out, list{name: "proxies", content: doc(s.Proxies)})
		var old []any
		for _, p := range s.Proxies {
			m, _ := p.(map[string]any)
			r, ok := m["reality-opts"].(map[string]any)
			if !ok || r[pq] != true {
				continue
			}
			c, rc := map[string]any{}, map[string]any{}
			for k, v := range m {
				c[k] = v
			}
			for k, v := range r {
				rc[k] = v
			}
			rc[pq], c["reality-opts"] = false, rc
			old = append(old, c)
		}
		if len(old) > 0 {
			out = append(out, list{name: "proxies-old", content: doc(old), old: true})
		}
	}
	return out
}

func (o Options) lists() []list {
	if o.single == nil {
		return o.Source.lists()
	}
	var out []list
	for i, l := range o.single {
		c, _ := clean(l)
		out = append(out, list{name: strconv.Itoa(i), content: c + "\n"})
	}
	return out
}

// Check asks the core what it makes of each link. A link that it does not
// understand gives an empty name.
func Check(o Options, links []string) ([]Server, error) {
	o.single, o.Dev = links, ""
	p, err := Start(o)
	if err != nil {
		return nil, err
	}
	defer p.Stop()
	out := make([]Server, len(links))
	for i := range links {
		ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
		var v struct{ Proxies []Server }
		err := p.call(ctx, "GET", "/providers/proxies/"+strconv.Itoa(i), nil, &v)
		cancel()
		if err != nil {
			return nil, err
		}
		if len(v.Proxies) == 1 {
			out[i] = Server{Name: v.Proxies[0].Name, Type: v.Proxies[0].Type}
		}
	}
	return out, nil
}

func (o Options) config(lists []list, control map[string]any) ([]byte, error) {
	providers, names := map[string]any{}, []string{}
	for _, l := range lists {
		override := map[string]any{}
		if l.insecure {
			override["skip-cert-verify"] = true
		}
		if l.old {
			override["additional-suffix"] = oldSuffix
		}
		providers[l.name] = map[string]any{"type": "file", "path": l.name + ".txt", "override": override,
			// Nothing on a list may lead around the VPN.
			"exclude-type": "Direct|Reject|RejectDrop|Compatible|Pass|Dns|Rematch"}
		names = append(names, l.name)
	}
	c := map[string]any{
		"mode": "rule", "log-level": "warning", "ipv6": true, "unified-delay": true, "tcp-concurrent": true,
		"find-process-mode": "off", "allow-lan": false, "geo-auto-update": false,
		"profile":         map[string]any{"store-selected": false, "store-fake-ip": false},
		"proxy-providers": providers,
		"proxy-groups": []any{
			map[string]any{"name": autoGroup, "type": "url-test", "use": names, "url": TestURLs[0], "interval": 300, "tolerance": 50, "timeout": 5000},
			map[string]any{"name": mainGroup, "type": "select", "use": names, "proxies": []string{autoGroup}},
		},
		// Loaded after all servers, so it tells when those are complete.
		"rule-providers": map[string]any{"ready": map[string]any{"type": "file", "behavior": "domain", "format": "text", "path": "ready.list"}},
		// Which traffic gets here is decided by openinit.
		"rules": []string{"MATCH," + mainGroup},
		"dns": map[string]any{"enable": true, "ipv6": true, "enhanced-mode": "normal", "use-system-hosts": true,
			"default-nameserver": []string{"udp://" + o.DNS}, "nameserver": []string{"udp://" + o.DNS},
			"proxy-server-nameserver": []string{"udp://" + o.DNS}},
		"tun": map[string]any{"enable": false},
	}
	if o.Mark != 0 {
		c["routing-mark"] = o.Mark
	}
	if o.Interface != "" {
		c["interface-name"] = o.Interface
	}
	if o.Dev != "" {
		c["tun"] = map[string]any{"enable": true, "device": o.Dev, "stack": "gvisor", "auto-route": false, "auto-detect-interface": false,
			"dns-hijack": []string{}, "mtu": 1500, "inet6-address": []string{}}
	}
	for k, v := range control {
		c[k] = v
	}
	return json.MarshalIndent(c, "", " ") // JSON is YAML too
}

func writeLists(dir string, lists []list) error {
	for _, l := range lists {
		if err := os.WriteFile(filepath.Join(dir, l.name+".txt"), []byte(l.content), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// Start runs the core and waits until it can be controlled.
func Start(o Options) (*Process, error) {
	if _, err := os.Stat(o.Binary); err != nil {
		return nil, errors.New("the V2Ray core (mihomo) is not installed")
	}
	if err := os.RemoveAll(o.Dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, err
	}
	p := &Process{opts: o, server: o.Server, lists: o.lists(), events: make(chan ovpn.Event, 256),
		done: make(chan struct{}), poke: make(chan struct{}, 1)}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	control, dial, secret, err := controller(o.Dir)
	if err != nil {
		return nil, err
	}
	p.secret = secret
	p.http = &http.Client{Transport: &http.Transport{DialContext: dial, MaxIdleConnsPerHost: 8}}
	cfg, err := o.config(p.lists, control)
	if err != nil {
		return nil, err
	}
	file := filepath.Join(o.Dir, "config.yaml")
	if err := errors.Join(writeLists(o.Dir, p.lists), os.WriteFile(filepath.Join(o.Dir, "ready.list"), []byte("ready.invalid\n"), 0o600),
		os.WriteFile(file, cfg, 0o600)); err != nil {
		return nil, err
	}
	p.cmd = exec.Command(o.Binary, "-d", o.Dir, "-f", file)
	p.cmd.Dir = o.Dir
	out, err := p.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	p.cmd.Stderr = p.cmd.Stdout
	exited, err := launch(p.cmd)
	if err != nil {
		return nil, err
	}
	var last lastLine
	logs := make(chan struct{})
	go func() { defer close(logs); p.readLogs(out, &last) }()
	watched := make(chan struct{})
	go func() {
		<-logs // the pipe ends with the process
		state := <-exited
		p.cancel()
		close(p.done)
		<-watched
		msg := last.get()
		if msg == "" {
			msg = state
		}
		p.events <- ovpn.Event{Kind: ovpn.EvExit, Text: msg}
		close(p.events)
		p.http.CloseIdleConnections()
		os.RemoveAll(o.Dir)
	}()
	if err := p.ready(); err != nil {
		close(watched)
		go func() {
			for range p.events {
			}
		}()
		p.Stop()
		if l := last.get(); l != "" {
			err = errors.New(l)
		}
		return nil, err
	}
	go func() { defer close(watched); p.watch() }()
	return p, nil
}

type lastLine struct {
	mu sync.Mutex
	s  string
}

func (l *lastLine) get() string { l.mu.Lock(); defer l.mu.Unlock(); return l.s }

var logRe = regexp.MustCompile(`level=(\w+) msg="(.*)"$`)

func (p *Process) readLogs(r io.Reader, last *lastLine) {
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		level, text := "", sc.Text()
		if m := logRe.FindStringSubmatch(text); m != nil {
			level, text = m[1], strings.ReplaceAll(strings.ReplaceAll(m[2], `\"`, `"`), oldSuffix, "")
		}
		if level == "error" || level == "fatal" {
			last.mu.Lock()
			last.s = text
			last.mu.Unlock()
		}
		p.emit(ovpn.Event{Kind: ovpn.EvLog, Text: text})
	}
}

// emit never blocks the core: without a reader the line is lost.
func (p *Process) emit(ev ovpn.Event) {
	if p.opts.Dev == "" {
		return
	}
	select {
	case p.events <- ev:
	case <-time.After(2 * time.Second):
	}
}

func (p *Process) call(ctx context.Context, method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://core"+path, r)
	if err != nil {
		return err
	}
	if p.secret != "" {
		req.Header.Set("Authorization", "Bearer "+p.secret)
	}
	res, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		var m struct{ Message string }
		json.Unmarshal(data, &m)
		return fmt.Errorf("core: %s %s", res.Status, m.Message)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

func (p *Process) ready() error {
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); {
		ctx, cancel := context.WithTimeout(p.ctx, 2*time.Second)
		var rules struct {
			Providers map[string]struct{ RuleCount int }
		}
		err := p.call(ctx, "GET", "/providers/rules", nil, &rules)
		cancel()
		if err == nil && rules.Providers["ready"].RuleCount > 0 && (p.opts.Dev == "" || deviceExists(p.opts.Dev)) {
			return nil
		}
		select {
		case <-p.done:
			return errors.New("the V2Ray core stopped")
		case <-time.After(60 * time.Millisecond):
		}
	}
	return errors.New("the V2Ray core did not start")
}

type member struct{ list, name string }

// members returns the servers of each list as the core sees them.
func (p *Process) members(ctx context.Context) (servers []Server, variants map[string][]member, err error) {
	variants = map[string][]member{}
	p.mu.Lock()
	lists := p.lists
	p.mu.Unlock()
	for _, l := range lists {
		var v struct {
			Proxies []struct{ Name, Type string }
		}
		if err := p.call(ctx, "GET", "/providers/proxies/"+l.name, nil, &v); err != nil {
			return nil, nil, err
		}
		for _, x := range v.Proxies {
			name := strings.TrimSuffix(x.Name, oldSuffix)
			if !l.old && len(variants[name]) == 0 {
				servers = append(servers, Server{Name: name, Type: x.Type})
			}
			variants[name] = append(variants[name], member{l.name, x.Name})
		}
	}
	return servers, variants, nil
}

// Servers lists what the core understood.
func (p *Process) Servers() ([]Server, error) {
	ctx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
	defer cancel()
	s, _, err := p.members(ctx)
	return s, err
}

// probe measures one member; 0 means that it does not work.
func (p *Process) probe(ctx context.Context, m member, url_ string) int {
	var v struct{ Delay int }
	path := fmt.Sprintf("/providers/proxies/%s/%s/healthcheck?timeout=5000&url=%s", m.list, url.PathEscape(m.name), url.QueryEscape(url_))
	if p.call(ctx, "GET", path, nil, &v) != nil {
		return 0
	}
	return v.Delay
}

// Test measures every server.
func (p *Process) Test(ctx context.Context) ([]Server, error) {
	servers, variants, err := p.members(ctx)
	if err != nil {
		return nil, err
	}
	for _, u := range TestURLs {
		slots := make(chan struct{}, 64) // gentle on slow lines, where too many at once would all look bad
		var wg sync.WaitGroup
		var answered atomic.Bool
		for i := range servers {
			wg.Add(1)
			go func(s *Server) {
				defer wg.Done()
				slots <- struct{}{}
				defer func() { <-slots }()
				if ctx.Err() != nil {
					return // no time left; that says nothing about the server
				}
				if _, d := p.best(ctx, variants[s.Name], u); d > 0 {
					s.Delay = d
					answered.Store(true)
				} else if ctx.Err() == nil {
					s.Delay = -1
				}
			}(&servers[i])
		}
		wg.Wait()
		if answered.Load() || ctx.Err() != nil {
			break // otherwise it may be the page that cannot be reached
		}
	}
	return servers, ctx.Err()
}

// best tries all variants of a server and returns the one that works.
func (p *Process) best(ctx context.Context, l []member, urls ...string) (member, int) {
	for _, u := range urls {
		ch := make([]chan int, len(l))
		for i, m := range l {
			ch[i] = make(chan int, 1)
			go func() { ch[i] <- p.probe(ctx, m, u) }()
		}
		for i, m := range l {
			if d := <-ch[i]; d > 0 {
				return m, d
			}
		}
		if ctx.Err() != nil {
			break
		}
	}
	return member{}, 0
}

// Select changes the server of a running connection.
func (p *Process) Select(name string) {
	p.mu.Lock()
	p.server, p.auto = name, false
	p.mu.Unlock()
	p.Restart()
}

// Reload replaces the servers of a running connection. What runs through a
// server that stays on the list is not interrupted.
func (p *Process) Reload(s Source) error {
	next := s.lists()
	p.mu.Lock()
	same := len(next) == len(p.lists)
	for i := range next {
		same = same && next[i].name == p.lists[i].name
	}
	if same {
		p.lists = next
	}
	p.mu.Unlock()
	if !same {
		return errors.New("the kinds of servers changed; connect again to use the new ones")
	}
	if err := writeLists(p.opts.Dir, next); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(p.ctx, 20*time.Second)
	defer cancel()
	used := p.chosen(ctx, mainGroup)
	if used == autoGroup {
		// The core knows nothing about the new servers at first and might take
		// any of them, so the choice stays fixed until settle has compared them.
		used = p.chosen(ctx, autoGroup)
		p.use(ctx, used)
	}
	for _, l := range next {
		if err := p.call(ctx, "PUT", "/providers/proxies/"+l.name, nil, nil); err != nil {
			return err
		}
	}
	_, variants, err := p.members(ctx)
	if err != nil {
		return err
	}
	stays := slices.ContainsFunc(variants[strings.TrimSuffix(used, oldSuffix)], func(m member) bool { return m.name == used })
	p.mu.Lock()
	up, auto := p.up, p.server == Auto
	p.auto = false
	p.mu.Unlock()
	if !stays || !up {
		p.Restart()
		return nil
	}
	if auto {
		go p.settle()
	}
	p.look() // its address may have changed
	return nil
}

// SetInterface follows the machine to another network. Only Windows needs it.
func (p *Process) SetInterface(name string) {
	if p.opts.Interface == "" || name == "" {
		return
	}
	ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
	defer cancel()
	p.call(ctx, "PATCH", "/configs", map[string]any{"interface-name": name}, nil)
	p.Restart()
}

// pick points the core at a server that works and returns its name.
func (p *Process) pick() (string, bool) {
	ctx, cancel := context.WithCancel(p.ctx)
	defer cancel()
	p.mu.Lock()
	want := p.server
	p.auto, p.again, p.giveUp = false, false, cancel
	p.mu.Unlock()
	servers, variants, err := p.members(ctx)
	if err != nil {
		return "", false
	}
	defer time.AfterFunc(12*time.Second+2*stagger*time.Duration(len(servers)), cancel).Stop()
	var target member
	if want == Auto {
		target = p.first(ctx, servers, variants)
	} else {
		target, _ = p.best(ctx, variants[want], TestURLs...)
	}
	if target.name == "" || p.use(ctx, target.name) != nil {
		return want, false
	}
	name := strings.TrimSuffix(target.name, oldSuffix)
	p.mu.Lock()
	p.last = name
	p.mu.Unlock()
	if want == Auto {
		go p.settle()
	}
	return name, true
}

func (p *Process) use(ctx context.Context, name string) error {
	return p.call(ctx, "PUT", "/proxies/"+mainGroup, map[string]any{"name": name}, nil)
}

// first returns whichever server answers first. Public lists are long and
// mostly dead, so nobody waits for anybody: one more starts every few
// milliseconds, those that worked before at the beginning.
func (p *Process) first(ctx context.Context, servers []Server, variants map[string][]member) member {
	p.mu.Lock()
	prefer := append([]string{p.last}, p.opts.Prefer...)
	p.mu.Unlock()
	rank := func(s Server) int {
		if i := slices.Index(prefer, s.Name); i >= 0 {
			return i
		}
		return len(prefer)
	}
	slices.SortStableFunc(servers, func(a, b Server) int { return rank(a) - rank(b) })
	for _, u := range TestURLs {
		if m := p.race(ctx, servers, variants, u); m.name != "" {
			return m
		}
	}
	return member{}
}

func (p *Process) race(ctx context.Context, servers []Server, variants map[string][]member, u string) member {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := make(chan member, len(servers))
	go func() {
		for _, s := range servers {
			go func() {
				m, _ := p.best(ctx, variants[s.Name], u)
				ch <- m
			}()
			select {
			case <-ctx.Done():
			case <-time.After(stagger):
			}
		}
	}()
	for range servers {
		if m := <-ch; m.name != "" {
			return m
		}
	}
	return member{}
}

// settle measures all servers and leaves the choice to the core, which then
// keeps comparing them.
func (p *Process) settle() {
	ctx, cancel := context.WithTimeout(p.ctx, 90*time.Second)
	defer cancel()
	l, _ := p.Test(ctx)
	p.mu.Lock()
	last := p.last
	p.mu.Unlock()
	name, least := "", 0
	for _, s := range l {
		if s.Delay > 0 && name != last && (name == "" || s.Delay < least || s.Name == last) {
			name, least = s.Name, s.Delay
		}
	}
	if name == "" || p.ctx.Err() != nil {
		return // the first answer has to do
	}
	p.renew(name)
	ctx, cancel = context.WithTimeout(p.ctx, 5*time.Second)
	defer cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.server == Auto && p.use(ctx, autoGroup) == nil {
		p.auto = true
	}
}

// renew makes the automatic choice start from this server. After a Reload the
// core holds on to the one it chose before, with its old address, even if the
// new list has another one under the same name. Fixing the choice for a moment
// replaces it; that only works with a server that answers.
func (p *Process) renew(name string) {
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	_, variants, err := p.members(ctx)
	if err != nil {
		return
	}
	m, _ := p.best(ctx, variants[name], TestURLs...)
	if m.name == "" {
		return
	}
	path := "/proxies/" + autoGroup
	if p.call(ctx, "PUT", path, map[string]any{"name": m.name}, nil) == nil {
		p.chosen(ctx, autoGroup) // takes effect when somebody asks
	}
	p.call(ctx, "DELETE", path, nil, nil)
}

// now names the server that the automatic choice uses.
func (p *Process) now() string {
	ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
	defer cancel()
	return strings.TrimSuffix(p.chosen(ctx, autoGroup), oldSuffix)
}

// chosen returns what a group uses.
func (p *Process) chosen(ctx context.Context, group string) string {
	var v struct{ Now string }
	p.call(ctx, "GET", "/proxies/"+group, nil, &v)
	return v.Now
}

// works checks the server in use.
func (p *Process) works() bool {
	ctx, cancel := context.WithTimeout(p.ctx, 12*time.Second)
	defer cancel()
	for _, u := range TestURLs {
		var v struct{ Delay int }
		if p.call(ctx, "GET", "/proxies/"+mainGroup+"/delay?timeout=5000&url="+url.QueryEscape(u), nil, &v) == nil && v.Delay > 0 {
			return true
		}
	}
	return false
}

func (p *Process) wait(d time.Duration) (poked, alive bool) {
	select {
	case <-p.ctx.Done():
		return false, false
	case <-p.poke:
		return true, true
	case <-time.After(d):
		return false, true
	}
}

// watch brings the connection up and reports when the server stops or starts
// answering. The tunnel itself stays, so nothing can slip past it meanwhile.
func (p *Process) watch() {
	if p.opts.Dev == "" {
		return
	}
	state := func(s, text, server string) {
		ev := ovpn.Event{Kind: ovpn.EvState, State: s, Text: text, Remote: server}
		if s == "CONNECTED" {
			ev.Up = map[string]string{"ifconfig_local": Address, "route_vpn_gateway": Gateway}
		}
		p.emit(ev)
	}
	up, fresh, shown, pause := false, false, "", time.Second
	for {
		p.mu.Lock()
		p.up = up
		p.mu.Unlock()
		if !up {
			state("WAIT", "", "")
			name, ok := p.pick()
			if p.ctx.Err() != nil {
				return
			}
			if !ok {
				p.emit(ovpn.Event{Kind: ovpn.EvLog, Text: "no answer from the server", IsError: true})
				if _, alive := p.wait(pause); !alive {
					return
				}
				pause = min(pause*2, 15*time.Second)
				continue
			}
			up, fresh, shown, pause = true, true, name, time.Second
			p.mu.Lock()
			p.up = true
			p.mu.Unlock()
			state("CONNECTED", "", shown)
		}
		pause := 25 * time.Second
		if fresh {
			pause = 7 * time.Second // the comparison of all servers is done by then
		}
		fresh = false
		if _, alive := p.wait(pause); !alive {
			return
		}
		p.mu.Lock()
		again := p.again
		p.mu.Unlock()
		if again {
			up = false
			p.closeConnections()
			continue
		}
		if !p.works() && !p.works() {
			up = false
			continue
		}
		p.mu.Lock()
		auto := p.auto
		p.mu.Unlock()
		if auto {
			if n := p.now(); n != "" && n != shown {
				shown = n
				state("CONNECTED", "", shown)
			}
		}
	}
}

// closeConnections moves running connections to the new server.
func (p *Process) closeConnections() {
	ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
	defer cancel()
	p.call(ctx, "DELETE", "/connections", nil, nil)
}

func (p *Process) Events() <-chan ovpn.Event { return p.events }

// Auth exists for openvpn only; these servers have their keys in the link.
func (p *Process) Auth(string, string, string, string, bool) error {
	return errors.New("this server does not ask for a login")
}

// look checks the server in use right away.
func (p *Process) look() {
	select {
	case p.poke <- struct{}{}:
	default:
	}
}

// Restart looks for a working server again.
func (p *Process) Restart() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.again = true
	p.look()
	if p.giveUp != nil {
		p.giveUp() // a search that still runs is out of date
	}
}

// Stop ends the core and returns once it is gone.
func (p *Process) Stop() {
	p.cancel()
	terminate(p.cmd)
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		p.cmd.Process.Kill()
		<-p.done
	}
}

func freePort(network string) (int, error) {
	l, err := net.Listen(network, "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
