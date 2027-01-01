// Package dnsfwd is the DNS forwarder. It sends each name to the resolver on
// the right side of the VPN and reports the answers, so that the firewall can
// route by domain.
package dnsfwd

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"

	"openinit/internal/mark"
	"openinit/internal/policy"
)

type Server struct {
	// Direct makes every query go to the resolvers of the physical network.
	Direct    bool
	Dev       string
	Policy    func() *policy.Policy
	Upstreams func(vpn bool) []string // host:port, in order of preference
	// NoIPv6 reports whether IPv6 answers for a class are useless because the
	// VPN has no IPv6.
	NoIPv6 func(c policy.Class) bool
	// Learn is called before the answer is returned, only for names that a rule covers.
	Learn func(name string, c policy.Class, addrs []netip.Addr)

	mu        sync.Mutex
	listeners map[string][]*dns.Server
}

// Listen serves on ip:port over UDP and TCP.
func (s *Server) Listen(addr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listeners[addr] != nil {
		return nil
	}
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		pc.Close()
		return err
	}
	h := dns.HandlerFunc(s.handle)
	pair := []*dns.Server{{PacketConn: pc, Handler: h}, {Listener: l, Handler: h}}
	for _, d := range pair {
		started := make(chan struct{})
		d.NotifyStartedFunc = func() { close(started) }
		go d.ActivateAndServe()
		<-started
	}
	if s.listeners == nil {
		s.listeners = map[string][]*dns.Server{}
	}
	s.listeners[addr] = pair
	return nil
}

// Close stops one listener, or all of them when addr is empty.
func (s *Server) Close(addr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for a, pair := range s.listeners {
		if addr == "" || a == addr {
			for _, d := range pair {
				d.Shutdown()
			}
			delete(s.listeners, a)
		}
	}
}

func (s *Server) handle(w dns.ResponseWriter, q *dns.Msg) {
	r, err := s.Exchange(context.Background(), q)
	if err != nil {
		r = new(dns.Msg)
		r.SetRcode(q, dns.RcodeServerFailure)
	}
	if _, udp := w.RemoteAddr().(*net.UDPAddr); udp {
		size := dns.MinMsgSize
		if o := q.IsEdns0(); o != nil {
			size = max(size, int(o.UDPSize()))
		}
		r.Truncate(size)
	}
	w.WriteMsg(r)
}

func empty(q *dns.Msg, rcode int) *dns.Msg {
	r := new(dns.Msg)
	r.SetRcode(q, rcode)
	r.RecursionAvailable = true
	return r
}

// Exchange answers one query according to the policy.
func (s *Server) Exchange(ctx context.Context, q *dns.Msg) (*dns.Msg, error) {
	if len(q.Question) != 1 {
		return empty(q, dns.RcodeFormatError), nil
	}
	name, qtype := q.Question[0].Name, q.Question[0].Qtype
	// Tells Firefox not to switch to its own encrypted DNS, which would hide
	// names from the domain rules.
	if strings.EqualFold(name, "use-application-dns.net.") {
		return empty(q, dns.RcodeNameError), nil
	}
	p := s.Policy()
	class := p.Domain(name)
	server := p.Server(name)
	viaVPN := !s.Direct && class != policy.Direct && !server && !policy.Local(name)
	if qtype == dns.TypeAAAA && viaVPN && s.NoIPv6(class) {
		return empty(q, dns.RcodeSuccess), nil
	}
	r, err := s.query(ctx, q, viaVPN)
	if err != nil {
		return nil, err
	}
	if class != policy.Default && !server && s.Learn != nil {
		if addrs := addresses(r); len(addrs) > 0 {
			s.Learn(name, class, addrs)
		}
	}
	return r, nil
}

func addresses(r *dns.Msg) []netip.Addr {
	var out []netip.Addr
	add := func(ip net.IP) {
		if a, ok := netip.AddrFromSlice(ip); ok && !policy.IsPrivate(a) {
			out = append(out, a.Unmap())
		}
	}
	svcb := func(v dns.SVCB) {
		for _, kv := range v.Value {
			switch h := kv.(type) {
			case *dns.SVCBIPv4Hint:
				for _, ip := range h.Hint {
					add(ip)
				}
			case *dns.SVCBIPv6Hint:
				for _, ip := range h.Hint {
					add(ip)
				}
			}
		}
	}
	for _, rr := range r.Answer {
		switch v := rr.(type) {
		case *dns.A:
			add(v.A)
		case *dns.AAAA:
			add(v.AAAA)
		case *dns.HTTPS:
			svcb(v.SVCB)
		case *dns.SVCB:
			svcb(*v)
		}
	}
	return out
}

// query asks the upstreams, starting the next one when the previous is slow.
func (s *Server) query(ctx context.Context, q *dns.Msg, vpn bool) (*dns.Msg, error) {
	ups := s.Upstreams(vpn)
	if len(ups) == 0 {
		return nil, errors.New("no DNS server")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	m, dev := mark.OwnDirect, ""
	if vpn {
		m, dev = mark.OwnVPN, s.Dev
	}
	type result struct {
		r   *dns.Msg
		err error
	}
	ch := make(chan result, len(ups))
	ask := func(server string) {
		d := &net.Dialer{Control: mark.Control(m, dev), Timeout: 4 * time.Second}
		c := &dns.Client{Net: "udp", Dialer: d, Timeout: 4 * time.Second, UDPSize: 4096}
		results := make(chan result, 2)
		over := func(proto string) {
			c := *c
			c.Net = proto
			go func() {
				r, _, err := c.ExchangeContext(ctx, q.Copy(), server)
				results <- result{r, err}
			}()
		}
		// TCP follows when the answer was cut, or when UDP seems to get lost:
		// many V2Ray servers do not carry it, and some networks drop it.
		over("udp")
		tcp, pending := false, 1
		wait := time.After(700 * time.Millisecond)
		var best result
		for pending > 0 {
			select {
			case <-wait:
			case res := <-results:
				pending--
				if res.err == nil && !res.r.Truncated {
					ch <- res
					return
				}
				if best.r == nil {
					best = res
				}
			}
			if !tcp {
				tcp = true
				pending++
				over("tcp")
			}
		}
		ch <- best
	}
	next, pending := 0, 0
	start := func() {
		go ask(ups[next])
		next++
		pending++
	}
	start()
	tick := time.NewTicker(1200 * time.Millisecond)
	defer tick.Stop()
	var last result
	for {
		select {
		case res := <-ch:
			pending--
			if res.err == nil && res.r.Rcode != dns.RcodeServerFailure && res.r.Rcode != dns.RcodeRefused {
				return res.r, nil
			}
			if last.r == nil {
				last = res
			}
			if next < len(ups) {
				start()
			} else if pending == 0 {
				return last.r, last.err
			}
		case <-tick.C:
			if next < len(ups) {
				start()
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Lookup resolves a host for the proxy and says which way to reach it.
func (s *Server) Lookup(ctx context.Context, host string) (policy.Class, []netip.Addr, error) {
	p := s.Policy()
	if a, err := netip.ParseAddr(host); err == nil {
		return p.Addr(a), []netip.Addr{a.Unmap()}, nil
	}
	class := p.Domain(host)
	type res struct {
		a   []netip.Addr
		err error
	}
	ask := func(t uint16) chan res {
		ch := make(chan res, 1)
		go func() {
			q := new(dns.Msg)
			q.SetQuestion(dns.Fqdn(host), t)
			q.SetEdns0(4096, false)
			r, err := s.Exchange(ctx, q)
			if err != nil {
				ch <- res{nil, err}
				return
			}
			var l []netip.Addr
			for _, rr := range r.Answer {
				var ip net.IP
				switch v := rr.(type) {
				case *dns.A:
					ip = v.A
				case *dns.AAAA:
					ip = v.AAAA
				}
				if a, ok := netip.AddrFromSlice(ip); ok {
					l = append(l, a.Unmap())
				}
			}
			ch <- res{l, nil}
		}()
		return ch
	}
	c4, c6 := ask(dns.TypeA), ask(dns.TypeAAAA)
	r4, r6 := <-c4, <-c6
	addrs := append(r4.a, r6.a...)
	if len(addrs) == 0 {
		if r4.err != nil {
			return class, nil, r4.err
		}
		return class, nil, errors.New("host not found")
	}
	if class == policy.Default {
		class = p.Addr(addrs[0])
	}
	if policy.IsPrivate(addrs[0]) && policy.Local(host) {
		class = policy.Direct
	}
	return class, addrs, nil
}
