package hotspot

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// Windows has no plain API for this: Mobile Hotspot is a WinRT class and
// Internet Connection Sharing a COM object. PowerShell can use both.

//go:embed tethering.ps1
var tetheringScript string

//go:embed sharing.ps1
var sharingScript string

const icsAddress = "192.168.137.1" // fixed by Windows

type access struct {
	dev func() string // tunnel adapter in use
	vpn bool
}

// Start turns on Windows' Mobile Hotspot. dev is the tunnel adapter.
func Start(dev func() string, o Options) (Hotspot, error) {
	if err := Validate(o); err != nil {
		return nil, err
	}
	in := map[string]string{"action": "start", "ssid": o.SSID, "password": o.Password, "band": o.Band}
	if err := tethering(in); err != nil {
		return nil, err
	}
	h := &access{dev: dev}
	for range 50 {
		if h.Alive() {
			return h, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	h.Stop()
	return nil, errors.New("Mobile Hotspot did not start in time")
}

func iface() *net.Interface {
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if strings.HasPrefix(a.String(), icsAddress+"/") {
				return &i
			}
		}
	}
	return nil
}

func (h *access) Alive() bool         { return iface() != nil }
func (h *access) Address() netip.Addr { return netip.MustParseAddr(icsAddress) }

func (h *access) Interface() string {
	if i := iface(); i != nil {
		return i.Name
	}
	return ""
}

func (h *access) Stop() {
	if h.vpn {
		h.Share(false)
	}
	tethering(map[string]string{"action": "stop"})
}

// Share points Internet Connection Sharing at the tunnel. Switching back is
// done by restarting the hotspot, which selects the normal network itself.
func (h *access) Share(vpn bool) error {
	if vpn == h.vpn {
		return nil
	}
	in := map[string]string{"private": h.Interface(), "public": h.dev(), "enable": "yes"}
	if !vpn {
		in["enable"] = "no"
	}
	if err := powershell(0, sharingScript, in); err != nil {
		return err
	}
	h.vpn = vpn
	if !vpn {
		return tethering(map[string]string{"action": "restart"})
	}
	return nil
}

// Clients reads the neighbour table; names are not available.
func (h *access) Clients() []Client {
	c := exec.Command("arp", "-a", "-N", icsAddress)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	out, _ := c.Output()
	return parseARP(string(out))
}

func parseARP(out string) []Client {
	list := []Client{}
	for l := range strings.Lines(out) {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		ip, err := netip.ParseAddr(f[0])
		mac, err2 := net.ParseMAC(f[1])
		if err != nil || err2 != nil || mac[0]&1 != 0 || !strings.HasPrefix(f[0], "192.168.137.") || ip.As4()[3] == 255 {
			continue
		}
		list = append(list, Client{MAC: mac.String(), IP: ip.String()})
	}
	return list
}

// tethering runs in the session of the user at the screen, because Mobile
// Hotspot belongs to a user and not to a service.
func tethering(in map[string]string) error {
	token, err := userToken()
	if err != nil {
		return err
	}
	defer token.Close()
	return powershell(syscall.Token(token), tetheringScript, in)
}

func userToken() (windows.Token, error) {
	session := windows.WTSGetActiveConsoleSessionId()
	var t windows.Token
	if err := windows.WTSQueryUserToken(session, &t); err != nil {
		return 0, errors.New("the hotspot needs a signed-in user")
	}
	return t, nil
}

// powershell runs a script that reads its input as JSON. Nothing secret
// appears on the command line.
func powershell(token syscall.Token, script string, in map[string]string) error {
	u := utf16.Encode([]rune(script))
	raw := make([]byte, 0, len(u)*2)
	for _, c := range u {
		raw = append(raw, byte(c), byte(c>>8))
	}
	// Plain ASCII, so that no code page can damage a Persian network name.
	input, _ := json.Marshal(in)
	c := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", base64.StdEncoding.EncodeToString(raw))
	c.Stdin = strings.NewReader(base64.StdEncoding.EncodeToString(input) + "\n")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW, Token: token}
	var out bytes.Buffer
	c.Stdout = &out
	if err := c.Start(); err != nil {
		return err
	}
	timer := time.AfterFunc(45*time.Second, func() { c.Process.Kill() })
	defer timer.Stop()
	err := c.Wait()
	msg := strings.TrimSpace(out.String())
	if err != nil || msg != "ok" {
		if msg == "" {
			msg = fmt.Sprint(err)
		}
		return errors.New(msg)
	}
	return nil
}
