// Package v2ray runs the mihomo core, which speaks VLESS, VMess, Trojan,
// Shadowsocks, Hysteria2, TUIC and their relatives. openinit keeps routing,
// DNS and all rules to itself; the core only carries what enters the tunnel.
package v2ray

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Schemes lists the share links that can be imported.
var Schemes = []string{"vless", "vmess", "trojan", "ss", "ssr", "hysteria", "hysteria2", "hy2", "tuic", "anytls"}

// Source is what a profile hands to the core: share links or a list of
// proxies, already cleaned up.
type Source struct {
	Links    []string `json:"links,omitempty"`
	Insecure []string `json:"insecure,omitempty"` // links that ask not to check certificates
	Proxies  []any    `json:"proxies,omitempty"`  // from a Clash file
}

func (s Source) Len() int { return len(s.Links) + len(s.Insecure) + len(s.Proxies) }

// Equal compares what is stored, because numbers change their type on the way
// to the disk and back.
func (s *Source) Equal(o *Source) bool {
	if s == nil || o == nil {
		return s == o
	}
	a, err1 := json.Marshal(s)
	b, err2 := json.Marshal(o)
	return err1 == nil && err2 == nil && bytes.Equal(a, b)
}

// IsLink reports whether s starts like a share link.
func IsLink(s string) bool {
	scheme, _, ok := strings.Cut(strings.TrimSpace(s), "://")
	return ok && slices.Contains(Schemes, strings.ToLower(scheme))
}

// IsSubscription reports whether s is a web address rather than a server.
func IsSubscription(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// SplitLinks returns the share links in a text, e.g. from the clipboard.
func SplitLinks(text string) []string {
	var out []string
	if d, ok := decode(text); ok {
		text = d
	}
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); IsLink(line) && !slices.Contains(out, line) {
			out = append(out, line)
		}
	}
	return out
}

// Parse reads the body of a subscription or a file: share links, plain or in
// base64, or the proxies of a Clash config.
func Parse(text string) (Source, error) {
	text = strings.TrimPrefix(text, "\ufeff")
	if links := SplitLinks(text); len(links) > 0 {
		var s Source
		for _, l := range links {
			if c, insecure := clean(l); insecure {
				s.Insecure = append(s.Insecure, c)
			} else {
				s.Links = append(s.Links, c)
			}
		}
		return s, nil
	}
	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if yaml.Unmarshal([]byte(text), &doc) == nil && len(doc.Proxies) > 0 {
		var s Source
		for _, p := range doc.Proxies {
			if cleanProxy(p) {
				s.Proxies = append(s.Proxies, p)
			}
		}
		if s.Len() > 0 {
			if _, err := json.Marshal(s); err != nil {
				return Source{}, errors.New("the file has values that are not supported")
			}
			return s, nil
		}
	}
	return Source{}, errors.New("no supported server was found in it")
}

// decode undoes base64, in any of its dialects.
func decode(s string) (string, bool) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', ' ', '\t', '=':
			return -1
		case '-':
			return '+'
		case '_':
			return '/'
		}
		return r
	}, s)
	b, err := base64.RawStdEncoding.DecodeString(s)
	if err != nil || len(b) == 0 || !utf8.Valid(b) {
		return "", false
	}
	return string(b), true
}

func truthy(s string) bool { b, _ := strconv.ParseBool(s); return b }

// clean prepares a share link for the core and reports whether it asks not to
// check the server's certificate, which the core overlooks in some links.
func clean(link string) (string, bool) {
	scheme, rest, _ := strings.Cut(link, "://")
	scheme = strings.ToLower(scheme)
	link = scheme + "://" + rest
	if scheme == "vmess" {
		if d, ok := decode(rest); ok {
			var m map[string]any
			dec := json.NewDecoder(strings.NewReader(d))
			dec.UseNumber()
			if dec.Decode(&m) != nil {
				return link, false
			}
			if n, _ := m["ps"].(string); strings.TrimSpace(n) == "" {
				m["ps"] = fmt.Sprint(m["add"])
			}
			insecure := false
			for _, k := range []string{"allowInsecure", "insecure", "skip-cert-verify"} {
				insecure = insecure || truthy(fmt.Sprint(m[k]))
			}
			var b bytes.Buffer
			e := json.NewEncoder(&b)
			e.SetEscapeHTML(false)
			e.Encode(m)
			return "vmess://" + base64.StdEncoding.EncodeToString(bytes.TrimSpace(b.Bytes())), insecure
		}
	}
	if scheme == "ssr" {
		return link, false
	}
	body, name, _ := strings.Cut(link, "#")
	if strings.TrimSpace(name) == "" {
		name = url.PathEscape(Host(link))
	}
	body, query, hasQuery := strings.Cut(body, "?")
	insecure := false
	if hasQuery {
		// Edited as text: a parsed and rebuilt query would change links that
		// are not encoded quite right.
		reality, pq := false, false
		for kv := range strings.SplitSeq(query, "&") {
			k, v, _ := strings.Cut(kv, "=")
			switch strings.ToLower(k) {
			case "allowinsecure", "insecure", "allow_insecure":
				insecure = insecure || truthy(v)
			case "security":
				reality = strings.EqualFold(v, "reality")
			case "support-x25519mlkem768":
				pq = true
			}
		}
		// Newer Xray servers accept nobody without this key exchange.
		if reality && !pq {
			query += "&support-x25519mlkem768=true"
		}
		body += "?" + query
	}
	return body + "#" + name, insecure
}

// cleanProxy prepares one proxy of a Clash config. It refuses entries that do
// not lead to a server: a list from the internet must not be able to send
// traffic around the VPN.
func cleanProxy(p map[string]any) bool {
	t, _ := p["type"].(string)
	name := strings.TrimSpace(fmt.Sprint(p["name"]))
	switch strings.ToLower(t) {
	case "ss", "ssr", "vmess", "vless", "trojan", "hysteria", "hysteria2", "tuic", "anytls", "snell", "socks5", "http", "wireguard", "mieru":
	default:
		return false
	}
	if p["name"] == nil || name == "" {
		return false
	}
	p["name"] = name
	for _, k := range []string{"interface-name", "routing-mark", "dialer-proxy"} {
		delete(p, k)
	}
	if _, set := p["udp"]; !set {
		p["udp"] = true
	}
	if r, ok := p["reality-opts"].(map[string]any); ok {
		if _, set := r["support-x25519mlkem768"]; !set {
			r["support-x25519mlkem768"] = true
		}
	}
	return true
}

// Host returns the server address in a share link, for display.
func Host(link string) string {
	scheme, rest, _ := strings.Cut(link, "://")
	switch strings.ToLower(scheme) {
	case "vmess":
		if d, ok := decode(rest); ok {
			var m struct{ Add string }
			json.Unmarshal([]byte(d), &m)
			return m.Add
		}
	case "ssr":
		if d, ok := decode(rest); ok {
			h, _, _ := strings.Cut(d, ":")
			return h
		}
	}
	rest, _, _ = strings.Cut(rest, "#")
	rest, _, _ = strings.Cut(rest, "?")
	if i := strings.LastIndex(rest, "@"); i >= 0 {
		rest = rest[i+1:]
	} else if d, ok := decode(rest); ok && strings.EqualFold(scheme, "ss") { // everything encoded
		rest = d[strings.LastIndex(d, "@")+1:]
	}
	rest, _, _ = strings.Cut(rest, "/")
	if h, _, err := net.SplitHostPort(rest); err == nil {
		return h
	}
	return rest
}

// Decode undoes base64 and returns s itself if it is not base64.
func Decode(s string) string {
	if d, ok := decode(s); ok {
		return d
	}
	return s
}

// Addrs returns the servers that are given as an address instead of a name.
func (s Source) Addrs() []netip.Addr {
	var out []netip.Addr
	add := func(host string) {
		if a, err := netip.ParseAddr(host); err == nil {
			out = append(out, a)
		}
	}
	for _, l := range slices.Concat(s.Links, s.Insecure) {
		add(Host(l))
	}
	for _, p := range s.Proxies {
		if m, ok := p.(map[string]any); ok {
			add(fmt.Sprint(m["server"]))
		}
	}
	return out
}
