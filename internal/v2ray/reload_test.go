package v2ray

import (
	"context"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"openinit/internal/ovpn"
)

// A new list must not disturb a server that stays on it, and must replace one
// that moved under the same name. Needs the real core in OPENINIT_CORE.
func TestReload(t *testing.T) {
	core := os.Getenv("OPENINIT_CORE")
	if core == "" {
		t.Skip("OPENINIT_CORE is not set")
	}
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer page.Close()
	defer func(l []string) { TestURLs = l }(TestURLs)
	TestURLs = []string{page.URL}
	server := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := net.Dial("tcp", r.Host)
			if err != nil {
				w.WriteHeader(502)
				return
			}
			defer c.Close()
			h, _, _ := w.(http.Hijacker).Hijack()
			defer h.Close()
			io.WriteString(h, "HTTP/1.1 200 OK\r\n\r\n")
			go io.Copy(c, h)
			io.Copy(h, c)
		}))
	}
	list := func(l map[string]*httptest.Server) Source {
		var s Source
		for _, name := range slices.Sorted(maps.Keys(l)) {
			a := l[name].Listener.Addr().(*net.TCPAddr)
			s.Proxies = append(s.Proxies, map[string]any{"name": name, "type": "http", "server": a.IP.String(), "port": a.Port})
		}
		return s
	}
	a, moved := server(), server()
	defer moved.Close()
	p, err := Start(Options{Binary: core, Dir: t.TempDir(), DNS: "127.0.0.1:9", Source: list(map[string]*httptest.Server{"a": a})})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	if name, ok := p.pick(); name != "a" || !ok {
		t.Fatal(name, ok)
	}
	settled := func() {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); p.chosen(context.Background(), mainGroup) != autoGroup; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the core does not choose")
			}
		}
	}
	settled()
	p.up = true
	searches := func() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.again }
	reload := func(s Source, again bool) {
		t.Helper()
		if err := p.Reload(s); err != nil {
			t.Fatal(err)
		}
		if searches() != again {
			t.Errorf("searches again: %v", !again)
		}
		if again {
			if _, ok := p.pick(); !ok {
				t.Error("found nothing")
			}
		}
		if !p.works() {
			t.Error("does not work at first")
		}
		settled()
		if !p.works() {
			t.Error("does not work with the automatic choice")
		}
	}
	dead := server()
	dead.Close()
	// The dead one is first, which is where the core looks without measurements.
	reload(list(map[string]*httptest.Server{"a": a, "0 dead": dead}), false)
	a.Close()
	reload(list(map[string]*httptest.Server{"a": moved, "0 dead": dead}), false)
	reload(list(map[string]*httptest.Server{"c": moved, "0 dead": dead}), true)
	if n := p.now(); n != "c" {
		t.Errorf("uses %q", n)
	}

	// The same with the loop that reports to the engine, as far as it goes
	// without a network device.
	p.opts.Dev = "none"
	go p.watch()
	states := func(d time.Duration) (l []string) {
		for end := time.After(d); ; {
			select {
			case ev := <-p.events:
				if ev.Kind == ovpn.EvState {
					l = append(l, ev.State+" "+ev.Remote)
				}
			case <-end:
				return
			}
		}
	}
	if l := states(2 * time.Second); !slices.Equal(l, []string{"WAIT ", "CONNECTED c"}) {
		t.Errorf("at first: %q", l)
	}
	for _, c := range []struct {
		list map[string]*httptest.Server
		want []string
	}{
		{map[string]*httptest.Server{"c": moved, "0 dead": dead, "d": dead}, nil},
		{map[string]*httptest.Server{"e": moved}, []string{"WAIT ", "CONNECTED e"}},
	} {
		if err := p.Reload(list(c.list)); err != nil {
			t.Fatal(err)
		}
		if l := states(1500 * time.Millisecond); !slices.Equal(l, c.want) {
			t.Errorf("got %q, want %q", l, c.want)
		}
	}
}
