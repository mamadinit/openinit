package apps

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"openinit/internal/winproc"
)

// A matcher is one of:
//
//	C:\Dir\app.exe    this executable
//	dir:C:\Dir\App    any executable below the directory
//	name:app.exe      any executable with this name
func ValidMatcher(m string) error {
	if !strings.ContainsAny(m, "\n\"\x00/*?") {
		switch {
		case strings.HasPrefix(m, "dir:"):
			if v := m[4:]; filepath.IsAbs(v) && filepath.Clean(v) == v && len(v) > 3 {
				return nil
			}
		case strings.HasPrefix(m, "name:"):
			if v := m[5:]; v != "" && !strings.ContainsAny(v, `\:`) {
				return nil
			}
		case filepath.IsAbs(m) && filepath.Clean(m) == m && strings.EqualFold(filepath.Ext(m), ".exe"):
			return nil
		}
	}
	return fmt.Errorf("%q is not a valid app", m)
}

func processName(s string) string {
	if !strings.EqualFold(filepath.Ext(s), ".exe") {
		s += ".exe"
	}
	return s
}

// Resolve turns a command name or path into a matcher.
func Resolve(command string) (string, error) {
	if ValidMatcher(command) == nil && !filepath.IsAbs(command) {
		return command, nil
	}
	path := command
	if !filepath.IsAbs(path) {
		name := path
		if !strings.EqualFold(filepath.Ext(name), ".exe") {
			name += ".exe"
		}
		found, err := exec.LookPath(name)
		if err != nil || !filepath.IsAbs(found) {
			// Most programs are not on PATH. A running one can be found by name.
			for _, p := range winproc.List() {
				if strings.EqualFold(filepath.Base(p), name) {
					found, err = p, nil
				}
			}
		}
		if err != nil || !filepath.IsAbs(found) {
			return "", fmt.Errorf("program %q was not found; start it first or use its full path", command)
		}
		path = found
	}
	path = filepath.Clean(path)
	if err := ValidMatcher(path); err != nil {
		return "", errors.New("choose an .exe file")
	}
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("program %q was not found", command)
	}
	// Store apps move to a new directory with every update.
	if strings.Contains(strings.ToLower(path), `\windowsapps\`) {
		return "name:" + filepath.Base(path), nil
	}
	return path, nil
}

func matches(m, exe string) bool {
	exe = strings.ToLower(exe)
	m = strings.ToLower(m)
	if v, ok := strings.CutPrefix(m, "dir:"); ok {
		return strings.HasPrefix(exe, v+`\`)
	}
	if v, ok := strings.CutPrefix(m, "name:"); ok {
		return filepath.Base(exe) == v
	}
	return exe == m
}

// Tracker takes over the connections of the listed programs.
type Tracker struct {
	Options

	mu         sync.Mutex
	matchers   []string
	onlyListed bool
	scopes     []string
	divert     *divert
	stop       chan struct{}
}

func (t *Tracker) Start() error {
	t.stop = make(chan struct{})
	go func(stop chan struct{}) {
		tick := time.NewTicker(3 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				t.scan(false)
			}
		}
	}(t.stop)
	return nil
}

func (t *Tracker) Stop() {
	if t.stop == nil {
		return
	}
	close(t.stop)
	t.stop = nil
	t.mu.Lock()
	d := t.divert
	t.divert, t.matchers, t.scopes = nil, nil, nil
	t.mu.Unlock()
	if d != nil {
		d.close()
	}
}

// Set replaces the app list. With onlyListed the programs use the VPN and the
// rest does not, otherwise it is the other way round.
func (t *Tracker) Set(matchers []string, onlyListed bool) error {
	t.mu.Lock()
	t.matchers = slices.Clone(matchers)
	old := t.divert
	if old != nil && t.onlyListed == onlyListed && old.current() {
		old = nil // the running one already does the job
	} else {
		t.divert = nil
	}
	t.onlyListed = onlyListed
	restart := t.divert == nil
	t.mu.Unlock()
	if old != nil {
		old.close()
	}
	if restart {
		d, err := newDivert(onlyListed, t.selected, t.Direct)
		if err != nil {
			return err
		}
		t.mu.Lock()
		t.divert = d
		t.mu.Unlock()
	}
	t.scan(true)
	return nil
}

func (t *Tracker) selected(exe string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.ContainsFunc(t.matchers, func(m string) bool { return matches(m, exe) })
}

// scan tells the firewall which executables the rules mean.
func (t *Tracker) scan(force bool) {
	t.mu.Lock()
	matchers := slices.Clone(t.matchers)
	t.mu.Unlock()
	var scopes []string
	for _, m := range matchers {
		if filepath.IsAbs(m) {
			scopes = append(scopes, m)
		}
	}
	if slices.ContainsFunc(matchers, func(m string) bool { return !filepath.IsAbs(m) }) {
		for _, p := range winproc.List() {
			if t.selected(p) && !slices.ContainsFunc(scopes, func(s string) bool { return strings.EqualFold(s, p) }) {
				scopes = append(scopes, p)
			}
		}
	}
	slices.Sort(scopes)
	t.mu.Lock()
	changed := force || !slices.Equal(scopes, t.scopes)
	t.scopes = scopes
	t.mu.Unlock()
	if changed {
		t.OnChange(scopes)
	}
}
