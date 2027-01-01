package v2ray

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestProxyServer(t *testing.T) {
	p := ProxyServer{Type: " SOCKS ", Server: "[2001:DB8::1]", Port: 1080, Insecure: true}
	if err := p.Validate(); err != nil || p.Type != "socks5" || p.Server != "2001:db8::1" || p.Insecure {
		t.Errorf("%+v %v", p, err)
	}
	m := p.Source("x").Proxies[0].(map[string]any)
	if want := map[string]any{"name": "x", "type": "socks5", "server": "2001:db8::1", "port": 1080, "udp": true}; !reflect.DeepEqual(m, want) {
		t.Errorf("got %v", m)
	}
	h := ProxyServer{Type: "http", Server: "Proxy.Example", Port: 443, Username: "u", Password: "p:w", TLS: true, Insecure: true}
	if err := h.Validate(); err != nil {
		t.Fatal(err)
	}
	m = h.Source("y").Proxies[0].(map[string]any)
	if want := map[string]any{"name": "y", "type": "http", "server": "proxy.example", "port": 443, "username": "u", "password": "p:w",
		"tls": true, "skip-cert-verify": true}; !reflect.DeepEqual(m, want) {
		t.Errorf("got %v", m)
	}
	// It is stored as JSON and has to survive that.
	b, _ := json.Marshal(h.Source("y"))
	var back Source
	if json.Unmarshal(b, &back) != nil || len(back.lists()) != 1 {
		t.Errorf("read back: %+v", back)
	}
	for _, bad := range []ProxyServer{{Type: "direct", Server: "a.example", Port: 1}, {Type: "http", Port: 1}, {Type: "http", Server: "a b", Port: 1},
		{Type: "http", Server: "http://a", Port: 1}, {Type: "http", Server: "a.example"}, {Type: "http", Server: "a.example", Port: 65536},
		{Type: "http", Server: "a.example", Port: 1, Username: "a:b"}, {Type: "socks5", Server: "a.example", Port: 1, Password: "a\nb"}} {
		if bad.Validate() == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}
