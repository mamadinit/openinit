package ovpn

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestDangerousOptionsAreDropped(t *testing.T) {
	c, err := ParseConfig(`client
remote vpn.example.com 1194 udp
script-security 2
up "/bin/sh -c id"
setenv opt down /bin/evil
setenv LD_PRELOAD /tmp/x.so
plugin /tmp/x.so
tls-verify /tmp/x
<connection>
remote 1.2.3.4 443 tcp
route-up /tmp/x
</connection>
<ca>
abc
</ca>
log /etc/passwd
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"evil", "/bin/sh", "/tmp/x", "/etc/passwd", "script-security", "LD_PRELOAD"} {
		if strings.Contains(c.Text, bad) {
			t.Errorf("%q survived:\n%s", bad, c.Text)
		}
	}
	if !slices.Equal(c.Remotes, []string{"vpn.example.com"}) {
		t.Errorf("remotes = %v", c.Remotes)
	}
	if !strings.Contains(c.Text, "<ca>\nabc\n</ca>") {
		t.Errorf("ca lost:\n%s", c.Text)
	}
}

func TestInlineBlockCannotSmuggleDirectives(t *testing.T) {
	// The closing tag at a 255-byte chunk boundary would end the block early in openvpn.
	pad := strings.Repeat("A", 255)
	_, err := ParseConfig("client\nremote a.b\n<ca>\n"+pad+"</ca>up /bin/evil\n</ca>\n", nil)
	if err == nil {
		t.Fatal("accepted a block that hides a closing tag")
	}
}

func TestFilesAreInlinedOnlyWithLoader(t *testing.T) {
	src := "client\nremote a.b\nca /etc/shadow\n"
	if _, err := ParseConfig(src, nil); err == nil {
		t.Fatal("daemon-side parse accepted an external file")
	}
	files := map[string]string{"ta.key": "KEY\n", "pass.txt": "ali\nsecret\n"}
	load := func(p string) ([]byte, error) {
		if s, ok := files[p]; ok {
			return []byte(s), nil
		}
		return nil, errors.New("missing")
	}
	c, err := ParseConfig("client\nremote a.b\ntls-auth ta.key 1\nauth-user-pass pass.txt\n", load)
	if err != nil {
		t.Fatal(err)
	}
	if c.Username != "ali" || c.Password != "secret" || strings.Contains(c.Text, "secret") {
		t.Errorf("credentials handled wrongly: %+v", c)
	}
	if !strings.Contains(c.Text, `key-direction "1"`) || !strings.Contains(c.Text, "<tls-auth>\nKEY\n</tls-auth>") {
		t.Errorf("tls-auth lost:\n%s", c.Text)
	}
	// What the client produced must pass the daemon's stricter parse unchanged.
	again, err := ParseConfig(c.Text, nil)
	if err != nil || again.Text != c.Text {
		t.Errorf("not idempotent: %v\n%s\nvs\n%s", err, c.Text, again.Text)
	}
}

func TestLegacyCipher(t *testing.T) {
	c, _ := ParseConfig("client\nremote a.b\ncipher AES-256-CBC\n", nil)
	if !strings.Contains(c.Text, `data-ciphers "AES-256-GCM:AES-128-GCM:CHACHA20-POLY1305:AES-256-CBC"`) {
		t.Error(c.Text)
	}
}

func TestQuoting(t *testing.T) {
	a, err := splitLine(`verify-x509-name "C=IR, CN=a \"b\"" 'x y' z\ w # comment`)
	want := []string{"verify-x509-name", `C=IR, CN=a "b"`, "x y", "z w"}
	if err != nil || !slices.Equal(a, want) {
		t.Errorf("%q %v", a, err)
	}
}
