// Package pipe publishes the engine on a Windows named pipe. A connection
// carries one JSON request and one JSON response per line.
package pipe

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"

	"openinit/internal/apps"
	"openinit/internal/core"
)

// Name lies below a prefix where only administrators may create pipes, so no
// other program can pretend to be the service.
const Name = `\\.\pipe\ProtectedPrefix\Administrators\openinit`

// Whoever sits at the machine may control the VPN, like on Linux. Requests
// from the network are refused.
const access = "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GA;;;BA)(A;;GRGW;;;IU)"

const maxRequest = 4 << 20

type Request struct {
	Method string            `json:"method"`
	Args   []json.RawMessage `json:"args"`
}

type Response struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	Code   string          `json:"code,omitempty"`
}

type Service struct {
	E *core.Engine

	mu   sync.Mutex
	seq  uint64
	wake chan struct{}
}

// Changed wakes everyone who waits for news.
func (s *Service) Changed(string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	if s.wake != nil {
		close(s.wake)
		s.wake = nil
	}
}

func (s *Service) wait(seen uint64) uint64 {
	s.mu.Lock()
	if s.seq != seen {
		defer s.mu.Unlock()
		return s.seq
	}
	if s.wake == nil {
		s.wake = make(chan struct{})
	}
	ch := s.wake
	s.mu.Unlock()
	select {
	case <-ch:
	case <-time.After(30 * time.Second):
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq
}

func Listen() (net.Listener, error) {
	return winio.ListenPipe(Name, &winio.PipeConfig{SecurityDescriptor: access, InputBufferSize: 64 << 10, OutputBufferSize: 64 << 10})
}

func (s *Service) Serve(ln net.Listener) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go s.serve(c)
	}
}

func (s *Service) serve(c net.Conn) {
	defer c.Close()
	r := &limited{c: c}
	dec, enc := json.NewDecoder(r), json.NewEncoder(c)
	for {
		r.left = maxRequest
		c.SetReadDeadline(time.Now().Add(time.Minute))
		var req Request
		if dec.Decode(&req) != nil {
			return
		}
		var res Response
		v, err := s.call(req)
		if err == nil {
			res.Result, err = json.Marshal(v)
		}
		if err != nil {
			res = Response{Error: err.Error(), Code: "internal"}
			var ce *core.Error
			if errors.As(err, &ce) {
				res.Code = ce.Code
			}
		}
		c.SetWriteDeadline(time.Now().Add(time.Minute))
		if enc.Encode(res) != nil {
			return
		}
	}
}

type limited struct {
	c    net.Conn
	left int
}

func (l *limited) Read(p []byte) (int, error) {
	if l.left <= 0 {
		return 0, errors.New("request too large")
	}
	n, err := l.c.Read(p[:min(len(p), l.left)])
	l.left -= n
	return n, err
}

func (s *Service) call(r Request) (any, error) {
	var bad error
	get := func(i int, p any) {
		if i >= len(r.Args) {
			bad = &core.Error{Code: "invalid", Msg: "missing argument"}
		} else if json.Unmarshal(r.Args[i], p) != nil {
			bad = &core.Error{Code: "invalid", Msg: "wrong argument"}
		}
	}
	str := func(i int) (v string) { get(i, &v); return }
	// Structures travel as JSON strings, exactly as on D-Bus.
	doc := func(v any, err error) (any, error) {
		if err != nil {
			return nil, err
		}
		b, err := json.Marshal(v)
		return string(b), err
	}
	do := func(f func() error) (any, error) {
		if bad != nil {
			return nil, bad
		}
		return nil, f()
	}
	switch r.Method {
	case "Wait":
		var seen uint64
		if get(0, &seen); bad != nil {
			return nil, bad
		}
		return s.wait(seen), nil
	case "GetState":
		return doc(s.E.State(), nil)
	case "GetSettings":
		return doc(s.E.Settings(), nil)
	case "GetLogs":
		return append([]string{}, s.E.Logs()...), nil
	case "ListProfiles":
		return doc(s.E.Profiles(), nil)
	case "ImportProfile":
		name, config, user, pass := str(0), str(1), str(2), str(3)
		if bad != nil {
			return nil, bad
		}
		p, warnings, err := s.E.Import(name, config, user, pass)
		return doc(map[string]any{"profile": p, "warnings": append([]string{}, warnings...)}, err)
	case "AddServers", "AddSubscription":
		text, name := str(0), str(1)
		if bad != nil {
			return nil, bad
		}
		if r.Method == "AddServers" {
			return doc(s.E.AddServers(text, name))
		}
		return doc(s.E.AddSubscription(text, name))
	case "SaveProxyServer":
		id, name, details := str(0), str(1), str(2)
		if bad != nil {
			return nil, bad
		}
		return doc(s.E.SaveProxyServer(id, name, details))
	case "UpdateSubscription":
		id := str(0)
		if bad != nil {
			return nil, bad
		}
		return doc(s.E.UpdateSubscription(id))
	case "TestServers":
		id := str(0)
		if bad != nil {
			return nil, bad
		}
		return doc(s.E.TestServers(id))
	case "SelectServer":
		id, name := str(0), str(1)
		return do(func() error { return s.E.SelectServer(id, name) })
	case "DeleteProfile":
		id := str(0)
		return do(func() error { return s.E.DeleteProfile(id) })
	case "RenameProfile":
		id, name := str(0), str(1)
		return do(func() error { return s.E.RenameProfile(id, name) })
	case "SetCredentials":
		id, user, pass := str(0), str(1), str(2)
		return do(func() error { return s.E.SetCredentials(id, user, pass) })
	case "Connect":
		id := str(0)
		return do(func() error { return s.E.Connect(id) })
	case "Disconnect":
		return do(s.E.Disconnect)
	case "SubmitAuth":
		user, pass, otp := str(0), str(1), str(2)
		var remember bool
		get(3, &remember)
		return do(func() error { return s.E.SubmitAuth(user, pass, otp, remember) })
	case "UpdateSettings":
		patch := str(0)
		return do(func() error { return s.E.UpdateSettings(patch) })
	case "EditList":
		list, op, value := str(0), str(1), str(2)
		return do(func() error { return s.E.EditList(list, op, value) })
	case "ResolveApp":
		command := str(0)
		if bad != nil {
			return nil, bad
		}
		m, err := apps.Resolve(command)
		if err != nil {
			return nil, &core.Error{Code: "invalid", Msg: err.Error()}
		}
		return m, nil
	case "StartHotspot":
		return do(s.E.StartHotspot)
	case "StopHotspot":
		return do(s.E.StopHotspot)
	case "HotspotClients":
		return doc(s.E.HotspotClients(), nil)
	case "UpdateLists":
		return s.E.UpdateLists()
	}
	return nil, &core.Error{Code: "invalid", Msg: fmt.Sprintf("unknown method %q", r.Method)}
}
