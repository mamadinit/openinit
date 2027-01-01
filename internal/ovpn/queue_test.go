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

// openvpn forgets what it has not sent yet when it reads a command, so nothing
// may be sent before its first ">HOLD" has arrived.
func TestNothingIsSentBeforeTheHold(t *testing.T) {
	ours, theirs := net.Pipe()
	defer ours.Close()
	p := &Process{conn: ours, events: make(chan Event, 9)}
	go p.readLoop(ours)
	theirs.Write([]byte(">INFO:OpenVPN Management Interface Version 5\r\n"))
	theirs.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if n, err := theirs.Read(make([]byte, 99)); err == nil {
		t.Fatalf("%d bytes came before the hold", n)
	}
	theirs.SetReadDeadline(time.Now().Add(5 * time.Second))
	theirs.Write([]byte(">HOLD:Waiting for hold release:0\r\n"))
	sc := bufio.NewScanner(theirs)
	for _, c := range []struct{ want, answer string }{
		{"log on all", "SUCCESS: real-time log notification set to ON\r\n1,I,old line\r\nEND\r\n"},
		{"state on", "SUCCESS: real-time state notification set to ON\r\n"},
		{"hold release", "SUCCESS: hold release succeeded\r\n"},
	} {
		if !sc.Scan() || sc.Text() != c.want {
			t.Fatalf("got %q, want %q", sc.Text(), c.want)
		}
		theirs.Write([]byte(c.answer))
	}
}
