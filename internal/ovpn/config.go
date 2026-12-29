// Package ovpn reads OpenVPN client configs and supervises the openvpn process.
package ovpn

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
)

// Config is a client config that is safe to hand to a root openvpn process:
// only allow-listed directives survive and every key or certificate is inline.
type Config struct {
	Text     string
	Remotes  []string // host names only, not IP addresses
	NeedAuth bool
	Username string // from an auth-user-pass file, if there was one
	Password string
	Warnings []string
}

// Loader reads a file the config refers to. A nil Loader refuses every file,
// which is what the root daemon uses.
type Loader func(path string) ([]byte, error)

const maxConfigSize = 1 << 20

// Directives that take a file name and may be given inline instead.
var fileDirectives = set("ca", "cert", "key", "tls-auth", "tls-crypt", "tls-crypt-v2",
	"pkcs12", "extra-certs", "secret", "dh", "crl-verify")

var inlineOnly = set("peer-fingerprint")

// Everything not listed is dropped. In particular nothing here can run a
// program, load a plugin or write a file.
var allowed = set("client", "tls-client", "pull", "proto", "proto-force", "port", "rport", "lport",
	"nobind", "resolv-retry", "persist-key", "remote-random", "remote-random-hostname",
	"remote-cert-tls", "remote-cert-ku", "remote-cert-eku", "ns-cert-type", "verify-x509-name",
	"verify-hash", "peer-fingerprint", "tls-version-min", "tls-version-max", "tls-cipher",
	"tls-ciphersuites", "tls-groups", "tls-cert-profile", "cipher", "ncp-ciphers", "data-ciphers",
	"data-ciphers-fallback", "auth", "keysize", "key-direction", "comp-lzo", "comp-noadapt",
	"compress", "allow-compression", "tun-mtu", "tun-mtu-extra", "tun-mtu-max", "link-mtu", "fragment",
	"mssfix", "mtu-disc", "sndbuf", "rcvbuf", "fast-io", "float", "keepalive", "ping",
	"ping-restart", "ping-exit", "ping-timer-rem", "reneg-sec", "reneg-bytes", "reneg-pkts",
	"hand-window", "tran-window", "tls-timeout", "connect-retry", "connect-retry-max",
	"connect-timeout", "server-poll-timeout", "explicit-exit-notify", "auth-nocache",
	"static-challenge", "push-peer-info", "pull-filter", "redirect-gateway", "redirect-private",
	"route", "route-ipv6", "route-metric", "route-delay", "route-gateway", "dhcp-option", "dns",
	"block-ipv6", "ifconfig", "ifconfig-ipv6", "ifconfig-nowarn", "topology", "http-proxy-option",
	"tcp-nodelay", "socket-flags", "replay-window", "mute-replay-warnings", "disable-dco",
	"tls-exit", "compat-mode", "persist-remote-ip", "inactive", "session-timeout", "txqueuelen",
	"allow-deprecated-insecure-static-crypto")

// Directives openinit replaces or that mean nothing here; dropped silently.
var ignored = set("dev", "dev-type", "dev-node", "persist-tun", "verb", "mute", "user", "group",
	"daemon", "log", "log-append", "status", "status-version", "script-security", "auth-retry",
	"route-nopull", "route-noexec", "route-method", "block-outside-dns", "register-dns", "ip-win32",
	"win-sys", "tap-sleep", "windows-driver", "ignore-unknown-option", "management",
	"management-query-passwords", "management-hold", "mark", "nice", "mlock", "syslog", "suppress-timestamps",
	"writepid", "setenv-safe", "service", "show-net-up", "dns-updown")

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// ParseConfig validates and rewrites a client config.
func ParseConfig(text string, load Loader) (*Config, error) {
	if len(text) > maxConfigSize {
		return nil, errors.New("config is larger than 1 MiB")
	}
	if strings.ContainsRune(text, 0) {
		return nil, errors.New("config is not a text file")
	}
	text = strings.TrimPrefix(text, "\ufeff")
	p := &parser{load: load, cfg: &Config{}, seen: map[string]bool{}}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if err := p.parse(lines, false); err != nil {
		return nil, err
	}
	if !p.seen["remote"] {
		return nil, errors.New("not an OpenVPN client config: it has no \"remote\" server")
	}
	if p.tap {
		return nil, errors.New("this config uses a TAP device; only TUN configs are supported")
	}
	// OpenVPN 2.6+ ignores a lone "cipher", which breaks configs for old servers.
	if p.cipher != "" && !p.seen["data-ciphers"] && !p.seen["ncp-ciphers"] {
		list := []string{"AES-256-GCM", "AES-128-GCM", "CHACHA20-POLY1305"}
		if !slices.Contains(list, strings.ToUpper(p.cipher)) {
			list = append(list, p.cipher)
		}
		p.emit("data-ciphers", strings.Join(list, ":"))
		if !p.seen["data-ciphers-fallback"] {
			p.emit("data-ciphers-fallback", p.cipher)
		}
	}
	p.cfg.Text = p.out.String()
	return p.cfg, nil
}

type parser struct {
	load   Loader
	cfg    *Config
	out    strings.Builder
	seen   map[string]bool
	cipher string
	tap    bool
}

func (p *parser) emit(args ...string) {
	for i, a := range args {
		if i == 0 {
			p.out.WriteString(a)
			continue
		}
		p.out.WriteString(` "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(a) + `"`)
	}
	p.out.WriteByte('\n')
}

func (p *parser) warn(format string, a ...any) {
	w := fmt.Sprintf(format, a...)
	if !slices.Contains(p.cfg.Warnings, w) {
		p.cfg.Warnings = append(p.cfg.Warnings, w)
	}
}

func (p *parser) emitInline(tag, content string) error {
	// openvpn reads inline blocks in 256-byte chunks and stops at anything that
	// looks like the closing tag, so no line may contain one.
	if strings.Contains(content, "</") {
		return fmt.Errorf("<%s> block is malformed", tag)
	}
	p.out.WriteString("<" + tag + ">\n" + strings.Trim(content, "\n") + "\n</" + tag + ">\n")
	p.seen[tag] = true
	return nil
}

func (p *parser) parse(lines []string, nested bool) error {
	for i := 0; i < len(lines); i++ {
		args, err := splitLine(lines[i])
		if err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
		if len(args) == 0 {
			continue
		}
		name := strings.TrimPrefix(args[0], "--")
		if strings.HasPrefix(name, "<") && strings.HasSuffix(name, ">") {
			tag := name[1 : len(name)-1]
			end := i + 1
			for end < len(lines) && !strings.HasPrefix(strings.TrimLeft(lines[end], " \t\r\v\f"), "</"+tag+">") {
				end++
			}
			if end == len(lines) {
				return fmt.Errorf("line %d: <%s> is never closed", i+1, tag)
			}
			if err := p.block(tag, lines[i+1:end], nested); err != nil {
				return err
			}
			i = end
			continue
		}
		if err := p.directive(name, args[1:]); err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
	}
	return nil
}

func (p *parser) block(tag string, body []string, nested bool) error {
	switch {
	case tag == "connection" && !nested:
		p.out.WriteString("<connection>\n")
		if err := p.parse(body, true); err != nil {
			return fmt.Errorf("in <connection>: %w", err)
		}
		p.out.WriteString("</connection>\n")
	case tag == "auth-user-pass":
		p.credentials(strings.Join(body, "\n"))
	case (fileDirectives[tag] || inlineOnly[tag]) && !nested:
		return p.emitInline(tag, strings.Join(body, "\n"))
	default:
		p.warn("ignored unsupported block <%s>", tag)
	}
	return nil
}

func (p *parser) credentials(content string) {
	p.cfg.NeedAuth = true
	if !p.seen["auth-user-pass"] {
		p.emit("auth-user-pass")
		p.seen["auth-user-pass"] = true
	}
	l := strings.Split(strings.ReplaceAll(content, "\r", ""), "\n")
	if len(l) > 0 && l[0] != "" {
		p.cfg.Username = l[0]
	}
	if len(l) > 1 {
		p.cfg.Password = l[1]
	}
}

func (p *parser) directive(name string, args []string) error {
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch {
	case name == "remote":
		if arg(0) == "" {
			return errors.New("\"remote\" has no address")
		}
		if len(args) > 3 {
			args = args[:3]
		}
		if _, err := netip.ParseAddr(arg(0)); err != nil && !slices.Contains(p.cfg.Remotes, arg(0)) {
			p.cfg.Remotes = append(p.cfg.Remotes, arg(0))
		}
		p.seen[name] = true
		p.emit(append([]string{name}, args...)...)
	case name == "auth-user-pass":
		if arg(0) == "" || arg(0) == "[inline]" {
			p.credentials("")
			return nil
		}
		data, err := p.read(arg(0))
		if err != nil {
			p.warn("could not read the login file %q; you will be asked for a username and password", filepath.Base(arg(0)))
			p.credentials("")
			return nil
		}
		p.credentials(string(data))
	case fileDirectives[name]:
		if arg(0) == "" || (name == "dh" && arg(0) == "none") {
			return nil
		}
		if (name == "tls-auth" || name == "secret") && arg(1) != "" {
			p.emit("key-direction", arg(1))
		}
		if arg(0) == "[inline]" {
			return nil
		}
		data, err := p.read(arg(0))
		if err != nil {
			return fmt.Errorf("cannot read %s file %q: %w", name, arg(0), err)
		}
		content := string(data)
		if name == "pkcs12" {
			content = wrap64(base64.StdEncoding.EncodeToString(data))
		}
		return p.emitInline(name, strings.ReplaceAll(content, "\r\n", "\n"))
	case name == "http-proxy" || name == "socks-proxy":
		// The third argument is a password file or "auto".
		if arg(0) == "" {
			return nil
		}
		if len(args) > 2 {
			p.warn("%s login is not supported and was ignored", name)
			args = args[:2]
		}
		if _, err := netip.ParseAddr(arg(0)); err != nil {
			p.cfg.Remotes = append(p.cfg.Remotes, arg(0))
		}
		p.emit(append([]string{name}, args...)...)
	case name == "setenv":
		if arg(0) == "opt" && len(args) > 1 {
			return p.directive(args[1], args[2:])
		}
		if strings.HasPrefix(arg(0), "UV_") && len(args) == 2 {
			p.emit("setenv", args[0], args[1])
		}
	case name == "dev" || name == "dev-type":
		if strings.HasPrefix(arg(0), "tap") {
			p.tap = true
		}
	case ignored[name]:
	case allowed[name]:
		if name == "cipher" {
			p.cipher = arg(0)
		}
		p.seen[name] = true
		p.emit(append([]string{name}, args...)...)
	default:
		p.warn("ignored unsupported option \"%s\"", name)
	}
	return nil
}

func (p *parser) read(path string) ([]byte, error) {
	if p.load == nil {
		return nil, errors.New("external files are not allowed, keys must be inline")
	}
	return p.load(path)
}

func wrap64(s string) string {
	var b strings.Builder
	for len(s) > 64 {
		b.WriteString(s[:64] + "\n")
		s = s[64:]
	}
	b.WriteString(s)
	return b.String()
}

// splitLine follows openvpn's own quoting rules.
func splitLine(line string) ([]string, error) {
	var args []string
	var cur strings.Builder
	in, quote, esc := false, byte(0), false
	flush := func() {
		if in {
			args = append(args, cur.String())
			cur.Reset()
			in = false
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case esc:
			cur.WriteByte(c)
			esc = false
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case c == '\\':
			esc, in = true, true
		case quote == '"':
			if c == '"' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case c == '"' || c == '\'':
			quote, in = c, true
		case c == ' ' || (c >= '\t' && c <= '\r'):
			flush()
		case (c == '#' || c == ';') && !in:
			return args, nil
		default:
			cur.WriteByte(c)
			in = true
		}
	}
	if quote != 0 || esc {
		return nil, errors.New("unbalanced quotes")
	}
	flush()
	return args, nil
}
