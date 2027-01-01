package v2ray

import (
	"errors"
	"net/netip"
	"strings"

	"golang.org/x/net/idna"
)

// ProxyServer is an HTTP or SOCKS5 proxy whose details were typed in. There is
// no share link for these that other programs agree on.
type ProxyServer struct {
	Type     string `json:"type"` // "socks5" or "http"
	Server   string `json:"server"`
	Port     int    `json:"port"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	TLS      bool   `json:"tls,omitempty"`      // the connection to the proxy is encrypted
	Insecure bool   `json:"insecure,omitempty"` // do not check its certificate
}

// Validate checks the details and brings them into a canonical form.
func (p *ProxyServer) Validate() error {
	p.Type = strings.ToLower(strings.TrimSpace(p.Type))
	if p.Type == "socks" {
		p.Type = "socks5"
	}
	if p.Type != "socks5" && p.Type != "http" {
		return errors.New("the kind of proxy must be socks5 or http")
	}
	p.Server = strings.Trim(strings.TrimSpace(p.Server), "[]")
	if a, err := netip.ParseAddr(p.Server); err == nil {
		p.Server = a.String()
	} else if h, err := idna.Lookup.ToASCII(p.Server); err == nil && h != "" && !strings.ContainsAny(h, " /\\:@?#\"'") {
		p.Server = h
	} else {
		return errors.New("the address of the server is not valid")
	}
	if p.Port < 1 || p.Port > 65535 {
		return errors.New("the port must be between 1 and 65535")
	}
	if len(p.Username) > 255 || len(p.Password) > 255 || strings.ContainsAny(p.Username+p.Password, "\r\n\x00") {
		return errors.New("the username or password is not valid")
	}
	if p.Type == "http" && strings.Contains(p.Username, ":") {
		return errors.New("the username of an HTTP proxy cannot contain a colon")
	}
	p.Insecure = p.Insecure && p.TLS
	return nil
}

// Source returns what the core needs to use the server.
func (p ProxyServer) Source(name string) Source {
	m := map[string]any{"name": name, "type": p.Type, "server": p.Server, "port": p.Port}
	if p.Type == "socks5" {
		m["udp"] = true
	}
	if p.Username != "" || p.Password != "" {
		m["username"], m["password"] = p.Username, p.Password
	}
	if p.TLS {
		m["tls"], m["skip-cert-verify"] = true, p.Insecure
	}
	return Source{Proxies: []any{m}}
}
