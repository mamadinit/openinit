package v2ray

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

const reality = "vless://u@h.example:443?type=tcp&security=reality&pbk=K&sid=1#My%20server"

func TestParseLinks(t *testing.T) {
	body := "# comment\n" + reality + "\n\nhttps://example.com\nvless://u@[2001:db8::1]:443?security=tls&allowInsecure=1\n" + reality + "\n"
	for name, text := range map[string]string{"plain": body, "base64": base64.StdEncoding.EncodeToString([]byte(body)),
		"url base64": strings.TrimRight(base64.URLEncoding.EncodeToString([]byte(body)), "="), "BOM": "\ufeff" + body} {
		s, err := Parse(text)
		if err != nil || len(s.Links) != 1 || len(s.Insecure) != 1 {
			t.Fatalf("%s: %+v %v", name, s, err)
		}
		if want := "vless://u@h.example:443?type=tcp&security=reality&pbk=K&sid=1&support-x25519mlkem768=true#My%20server"; s.Links[0] != want {
			t.Errorf("%s: got %s", name, s.Links[0])
		}
		if !strings.HasSuffix(s.Insecure[0], "#2001:db8::1") {
			t.Errorf("%s: a link without a name got none: %s", name, s.Insecure[0])
		}
	}
	for _, bad := range []string{"", "hello", "<html>https://x</html>", "client\nremote a 1194\n", "proxies: []"} {
		if s, err := Parse(bad); err == nil {
			t.Errorf("%q was accepted: %+v", bad, s)
		}
	}
}

func TestVMess(t *testing.T) {
	enc := func(s string) string { return "vmess://" + base64.StdEncoding.EncodeToString([]byte(s)) }
	l, insecure := clean(enc(`{"add":"h.example","port":443,"id":"x","ps":"","allowInsecure":1}`))
	d, _ := decode(strings.TrimPrefix(l, "vmess://"))
	var m map[string]any
	if json.Unmarshal([]byte(d), &m) != nil || m["ps"] != "h.example" || !insecure {
		t.Errorf("got %s insecure=%v", d, insecure)
	}
	if Host(l) != "h.example" {
		t.Errorf("host %q", Host(l))
	}
}

func TestHost(t *testing.T) {
	for link, want := range map[string]string{
		reality: "h.example", "trojan://p%40ss@1.2.3.4:443?x=1": "1.2.3.4", "vless://u@[2001:db8::1]:443": "2001:db8::1",
		"ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:pw")) + "@ss.example:8388#n": "ss.example",
		"ss://" + base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:p@w@ss.example:8388")):          "ss.example",
		"hy2://pw@hy.example:443/?sni=a#b": "hy.example",
	} {
		if got := Host(link); got != want {
			t.Errorf("%s: got %q, want %q", link, got, want)
		}
	}
}

func TestClash(t *testing.T) {
	s, err := Parse(`
mixed-port: 7890
proxies:
  - {name: A, type: vless, server: a, port: 443, routing-mark: 1, interface-name: eth0, dialer-proxy: B, reality-opts: {public-key: K}}
  - {name: B, type: direct}
  - {type: ss, server: b, port: 1}
  - {name: 7, type: ss, server: b, port: 1, udp: false}
rules: ["MATCH,DIRECT"]
`)
	if err != nil || len(s.Proxies) != 2 {
		t.Fatalf("%+v %v", s, err)
	}
	p := s.Proxies[0].(map[string]any)
	if p["routing-mark"] != nil || p["interface-name"] != nil || p["dialer-proxy"] != nil || p["udp"] != true {
		t.Errorf("not cleaned: %v", p)
	}
	if q := s.Proxies[1].(map[string]any); q["name"] != "7" || q["udp"] != false {
		t.Errorf("changed too much: %v", q)
	}
	// What is stored and read again has to give the same lists.
	b, _ := json.Marshal(s)
	var back Source
	json.Unmarshal(b, &back)
	l := back.lists()
	if len(l) != 2 || !l[1].old || !strings.Contains(l[1].content, `"support-x25519mlkem768":false`) || !strings.Contains(l[0].content, `"support-x25519mlkem768":true`) {
		t.Errorf("lists %+v", l)
	}
}

func TestRealityVariants(t *testing.T) {
	s, _ := Parse(reality + "\ntrojan://p@h:1#t\n")
	l := s.lists()
	if len(l) != 2 || l[0].old || !l[1].old || strings.Count(l[1].content, "\n") != 1 || !strings.Contains(l[1].content, "mlkem768=false") {
		t.Errorf("got %+v", l)
	}
}

func TestSubscription(t *testing.T) {
	for s, want := range map[string]bool{"https://a.example/sub/x": true, " http://1.2.3.4:2096/s": true, reality: false, "ftp://x": false, "https://": false, "x": false} {
		if IsSubscription(s) != want {
			t.Errorf("%s: want %v", s, want)
		}
	}
}
