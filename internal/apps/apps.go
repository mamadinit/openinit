// Package apps applies rules to selected programs.
//
// On Linux it gives the firewall a set of cgroups that contain exactly the
// processes of these programs. Windows cannot route by program, so there it
// takes their connections over and dials out on the right interface.
package apps

import (
	"net/netip"
	"path/filepath"
	"strings"
)

type Options struct {
	Root     string // Linux: cgroup2 mount point
	Base     string // Linux: our own cgroup, relative to Root
	OnChange func(scopes []string)
	// Direct reports whether an address is exempt from the VPN. Windows only.
	Direct func(netip.Addr) bool
}

// ParseList reads many apps from a text, one per line: matchers, paths or plain
// process names. Process names may also be separated by commas. Lines that start
// with # are comments. What cannot be an app is returned in bad.
func ParseList(text string) (out, bad []string) {
	out = []string{}
	for l := range strings.Lines(strings.TrimPrefix(text, "\ufeff")) {
		if l = strings.TrimSpace(l); l == "" || l[0] == '#' {
			continue
		}
		words := []string{l}
		if !strings.ContainsAny(l, `\/`) { // paths may contain commas
			words = strings.FieldsFunc(l, func(r rune) bool { return strings.ContainsRune(",;،", r) })
		}
		for _, w := range words {
			w = strings.TrimSpace(strings.Trim(strings.TrimSpace(w), `"'`))
			if w == "" {
				continue
			}
			m := w
			if filepath.IsAbs(m) {
				m = filepath.Clean(m)
			} else if !strings.Contains(m, ":") {
				m = "name:" + processName(m)
			}
			if ValidMatcher(m) != nil {
				bad = append(bad, w)
				continue
			}
			out = append(out, m)
		}
	}
	return out, bad
}

func New(o Options) *Tracker { return &Tracker{Options: o} }
