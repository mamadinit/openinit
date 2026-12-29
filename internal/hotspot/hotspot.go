// Package hotspot shares the connection over Wi-Fi.
package hotspot

import (
	"errors"
	"net/netip"
	"strings"
)

type Options struct{ SSID, Password, Band string } // Band: "2.4" or "5"

type Client struct {
	MAC  string `json:"mac"`
	IP   string `json:"ip"`
	Name string `json:"name"`
}

type Hotspot interface {
	Interface() string
	Address() netip.Addr
	Alive() bool
	Clients() []Client
	Stop()
	// Share picks the network that clients reach: the VPN or the normal one.
	// Linux does this in the firewall and has nothing to do here.
	Share(vpn bool) error
}

func Validate(o Options) error {
	if n := len(o.SSID); n < 1 || n > 32 {
		return errors.New("the network name must be 1 to 32 bytes long")
	}
	if n := len(o.Password); n < 8 || n > 63 {
		return errors.New("the hotspot password must be 8 to 63 characters long")
	}
	for _, c := range o.Password {
		if c < 32 || c > 126 {
			return errors.New("the hotspot password may only contain English letters, digits and symbols")
		}
	}
	return nil
}

// JoinText is what a QR code has to contain so that phones offer to connect.
func JoinText(ssid, password string) string {
	esc := strings.NewReplacer(`\`, `\\`, `;`, `\;`, `,`, `\,`, `"`, `\"`, `:`, `\:`)
	return "WIFI:T:WPA;S:" + esc.Replace(ssid) + ";P:" + esc.Replace(password) + ";;"
}
