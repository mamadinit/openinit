package ovpn

import (
	"bufio"
	"net"
	"testing"
	"time"
)

// On Windows openvpn can overlook a command.
func TestOverlookedCommandIsRepeated(t *testing.T) {
	ours, theirs := net.Pipe()
	defer ours.Close()
	p := &Process{conn: ours, events: make(chan Event, 9)}
	go p.readLoop(ours)
	got := make(chan string, 9)
	go func() {
		for sc := bufio.NewScanner(theirs); sc.Scan(); {
			got <- sc.Text()
		}
	}()
	p.send("hold release")
	p.send("state on")
	for _, want := range []string{"hold release", "hold release", "state on"} {
		select {
		case s := <-got:
			if s != want {
				t.Fatalf("got %q, want %q", s, want)
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("%q did not come", want)
		}
		if want == "hold release" && len(got) == 0 {
			p.mu.Lock()
			second := p.tries == 2
			p.mu.Unlock()
			if second { // heard the second time
				theirs.Write([]byte("SUCCESS: hold release succeeded\n"))
			}
		}
	}
}
