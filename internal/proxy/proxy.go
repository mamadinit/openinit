// Package proxy serves SOCKS5 and HTTP on one local port and dials out through
// the VPN, or directly for hosts the policy exempts.
package proxy

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"openinit/internal/mark"
	"openinit/internal/policy"
)

type Server struct {
	Dev    string
	Lookup func(ctx context.Context, host string) (policy.Class, []netip.Addr, error)

	ln     net.Listener
	cancel context.CancelFunc
	mu     sync.Mutex
	conns  map[net.Conn]bool
}

func (s *Server) Start(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.ln, s.cancel, s.conns = ln, cancel, map[net.Conn]bool{}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				time.Sleep(50 * time.Millisecond)
				continue
			}
			s.track(c, true)
			go func() {
				defer s.track(c, false)
				defer c.Close()
				s.serve(ctx, c)
			}()
		}
	}()
	return nil
}

func (s *Server) track(c net.Conn, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on {
		s.conns[c] = true
	} else {
		delete(s.conns, c)
	}
}

func (s *Server) Stop() {
	if s.ln == nil {
		return
	}
	s.ln.Close()
	s.cancel()
	s.mu.Lock()
	for c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
	s.ln = nil
}

// dialer returns a dialer for a class as returned by effective.
func (s *Server) dialer(c policy.Class) *net.Dialer {
	d := &net.Dialer{Timeout: 12 * time.Second, KeepAlive: 30 * time.Second}
	switch c {
	case policy.Direct:
		d.Control = mark.Control(mark.OwnDirect, "")
	case policy.VPN:
		d.Control = mark.Control(mark.OwnVPN, s.Dev)
	}
	return d
}

// effective settles the way to reach a: private addresses follow the normal
// routing table, everything that is not exempt uses the VPN.
func effective(c policy.Class, a netip.Addr) policy.Class {
	if policy.IsPrivate(a) {
		return policy.Default
	}
	if c == policy.Direct {
		return policy.Direct
	}
	return policy.VPN
}

var errPrivate = errors.New("address not allowed")

type remoteKey struct{}

// allowed keeps the proxy, which runs as root, from becoming a way to reach
// services that only listen on this machine. For another device that means all
// of our addresses, because a firewall may protect those.
func allowed(ctx context.Context, a netip.Addr) bool {
	a = a.Unmap()
	if a.IsLoopback() || a.IsUnspecified() {
		return false
	}
	if ctx.Value(remoteKey{}) == nil {
		return true
	}
	own, err := net.InterfaceAddrs()
	return err == nil && !slices.ContainsFunc(own, func(n net.Addr) bool {
		i, ok := n.(*net.IPNet)
		return ok && i.IP.Equal(net.IP(a.AsSlice()))
	})
}

func (s *Server) dial(ctx context.Context, hostport string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return nil, err
	}
	class, addrs, err := s.Lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	last := errors.New("no address")
	for _, a := range addrs {
		if !allowed(ctx, a) {
			last = errPrivate
			continue
		}
		c, err := s.dialer(effective(class, a)).DialContext(ctx, "tcp", net.JoinHostPort(a.String(), port))
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

func (s *Server) serve(ctx context.Context, c net.Conn) {
	if a, ok := c.RemoteAddr().(*net.TCPAddr); !ok || !a.IP.IsLoopback() {
		ctx = context.WithValue(ctx, remoteKey{}, true)
	}
	c.SetDeadline(time.Now().Add(20 * time.Second))
	br := bufio.NewReader(c)
	b, err := br.Peek(1)
	if err != nil {
		return
	}
	if b[0] == 5 {
		s.socks(ctx, c, br)
	} else {
		s.http(ctx, c, br)
	}
}

func relay(a net.Conn, ar io.Reader, b net.Conn) {
	a.SetDeadline(time.Time{})
	b.SetDeadline(time.Time{})
	half := func(dst net.Conn, src io.Reader, done chan<- bool) {
		io.Copy(dst, src)
		if t, ok := dst.(*net.TCPConn); ok {
			t.CloseWrite()
		}
		done <- true
	}
	done := make(chan bool, 2)
	go half(b, ar, done)
	go half(a, b, done)
	<-done
	// Give the other direction time to finish, but do not keep dead tunnels.
	t := time.Now().Add(2 * time.Minute)
	a.SetReadDeadline(t)
	b.SetReadDeadline(t)
	<-done
}

func (s *Server) http(ctx context.Context, c net.Conn, br *bufio.Reader) {
	for {
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		fail := func(code int, msg string) {
			fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nContent-Type: text/plain\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
				code, http.StatusText(code), len(msg), msg)
		}
		if req.Method == http.MethodConnect {
			up, err := s.dial(ctx, withPort(req.Host, "443"))
			if err != nil {
				fail(http.StatusBadGateway, "openinit: "+err.Error())
				return
			}
			defer up.Close()
			io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
			relay(c, br, up)
			return
		}
		if req.URL.Host == "" {
			fail(http.StatusBadRequest, "This is the openinit proxy port. Set it as an HTTP or SOCKS5 proxy.")
			return
		}
		up, err := s.dial(ctx, withPort(req.URL.Host, "80"))
		if err != nil {
			fail(http.StatusBadGateway, "openinit: "+err.Error())
			return
		}
		upgrade := req.Header.Get("Upgrade") != ""
		for _, h := range []string{"Proxy-Connection", "Proxy-Authorization"} {
			req.Header.Del(h)
		}
		if upgrade {
			req.Write(up)
			relay(c, br, up)
			up.Close()
			return
		}
		c.SetDeadline(time.Time{})
		req.Close = true
		err = req.Write(up)
		var resp *http.Response
		if err == nil {
			resp, err = http.ReadResponse(bufio.NewReader(up), req)
		}
		if err != nil {
			up.Close()
			fail(http.StatusBadGateway, "openinit: "+err.Error())
			return
		}
		// One upstream connection per request keeps this simple; the client
		// side stays open when the body length is known.
		resp.Close = resp.ContentLength < 0 && len(resp.TransferEncoding) == 0
		resp.Header.Del("Connection")
		err = resp.Write(c)
		resp.Body.Close()
		up.Close()
		if err != nil || resp.Close {
			return
		}
		c.SetDeadline(time.Now().Add(2 * time.Minute))
	}
}

func withPort(host, port string) string {
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host
	}
	return net.JoinHostPort(strings.Trim(host, "[]"), port)
}

// SOCKS5, RFC 1928, without authentication.
func (s *Server) socks(ctx context.Context, c net.Conn, br *bufio.Reader) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(br, head); err != nil {
		return
	}
	if _, err := io.CopyN(io.Discard, br, int64(head[1])); err != nil {
		return
	}
	c.Write([]byte{5, 0})
	req := make([]byte, 3)
	if _, err := io.ReadFull(br, req); err != nil {
		return
	}
	target, err := readAddr(br)
	if err != nil {
		c.Write([]byte{5, 8, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	switch req[1] {
	case 1:
		up, err := s.dial(ctx, target)
		if err != nil {
			code := byte(4)
			if errors.Is(err, errPrivate) {
				code = 2
			}
			c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
			return
		}
		defer up.Close()
		c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
		relay(c, br, up)
	case 3:
		s.associate(ctx, c, br)
	default:
		c.Write([]byte{5, 7, 0, 1, 0, 0, 0, 0, 0, 0})
	}
}

func readAddr(r io.Reader) (string, error) {
	t := make([]byte, 1)
	if _, err := io.ReadFull(r, t); err != nil {
		return "", err
	}
	var host string
	switch t[0] {
	case 1, 4:
		b := make([]byte, 4)
		if t[0] == 4 {
			b = make([]byte, 16)
		}
		if _, err := io.ReadFull(r, b); err != nil {
			return "", err
		}
		a, _ := netip.AddrFromSlice(b)
		host = a.String()
	case 3:
		if _, err := io.ReadFull(r, t); err != nil {
			return "", err
		}
		b := make([]byte, t[0])
		if _, err := io.ReadFull(r, b); err != nil {
			return "", err
		}
		host = string(b)
	default:
		return "", errors.New("bad address type")
	}
	p := make([]byte, 2)
	if _, err := io.ReadFull(r, p); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(p)))), nil
}

func appendAddr(b []byte, a netip.AddrPort) []byte {
	ip := a.Addr().Unmap()
	if ip.Is4() {
		b = append(b, 1)
	} else {
		b = append(b, 4)
	}
	b = append(b, ip.AsSlice()...)
	return binary.BigEndian.AppendUint16(b, a.Port())
}

// associate relays UDP for as long as the control connection stays open.
func (s *Server) associate(ctx context.Context, c net.Conn, br *bufio.Reader) {
	local, peer := c.LocalAddr().(*net.TCPAddr), c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
	in, err := net.ListenUDP("udp", &net.UDPAddr{IP: local.IP})
	if err != nil {
		c.Write([]byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer in.Close()
	c.Write(appendAddr([]byte{5, 0, 0}, in.LocalAddr().(*net.UDPAddr).AddrPort()))
	c.SetDeadline(time.Time{})
	go func() { io.Copy(io.Discard, br); in.Close() }()

	outs := map[policy.Class]*net.UDPConn{}
	defer func() {
		for _, o := range outs {
			o.Close()
		}
	}()
	type route struct {
		class policy.Class
		addr  netip.AddrPort
	}
	routes := map[string]route{}
	var client netip.AddrPort
	buf := make([]byte, 65535)
	for {
		n, from, err := in.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		if !client.IsValid() && from.Addr().Unmap() == peer {
			client = from
		}
		if from != client || n < 4 || buf[2] != 0 { // no fragments
			continue
		}
		r := strings.NewReader(string(buf[3:n]))
		target, err := readAddr(r)
		if err != nil {
			continue
		}
		rt, ok := routes[target]
		if !ok {
			host, port, _ := net.SplitHostPort(target)
			class, addrs, err := s.Lookup(ctx, host)
			if err != nil || len(addrs) == 0 || !allowed(ctx, addrs[0]) {
				continue
			}
			pn, _ := strconv.Atoi(port)
			rt = route{effective(class, addrs[0]), netip.AddrPortFrom(addrs[0], uint16(pn))}
			routes[target] = rt
		}
		out := outs[rt.class]
		if out == nil {
			lc := net.ListenConfig{Control: s.dialer(rt.class).Control}
			pc, err := lc.ListenPacket(ctx, "udp", ":0")
			if err != nil {
				continue
			}
			out = pc.(*net.UDPConn)
			outs[rt.class] = out
			go func() {
				b := make([]byte, 65535)
				for {
					n, src, err := out.ReadFromUDPAddrPort(b)
					if err != nil {
						return
					}
					in.WriteToUDPAddrPort(append(appendAddr([]byte{0, 0, 0}, src), b[:n]...), client)
				}
			}()
		}
		out.WriteToUDPAddrPort(buf[n-r.Len():n], rt.addr)
	}
}
