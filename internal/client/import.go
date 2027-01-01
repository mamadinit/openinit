package client

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"openinit/internal/core"
	"openinit/internal/ovpn"
	"openinit/internal/v2ray"
)

type Imported struct {
	Profile  core.Profile `json:"profile"`
	Warnings []string     `json:"warnings"`
	Added    int          `json:"added"`
}

// ImportFile adds a config file. Keys next to it are read here, with the
// user's own permissions, and sent inline.
func (c Client) ImportFile(file, name string) (Imported, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return Imported{}, err
	}
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	}
	return c.importText(name, string(data), func(p string) ([]byte, error) {
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(file), p)
		}
		return os.ReadFile(p)
	})
}

// ImportText adds a config whose keys are all inline.
func (c Client) ImportText(name, text string) (Imported, error) {
	return c.importText(name, text, func(p string) ([]byte, error) {
		return nil, errors.New("this config needs the file " + filepath.Base(p) + "; add it with the “+” button so that the file can be read too")
	})
}

// AddServers adds every V2Ray share link in text as a profile of its own.
func (c Client) AddServers(text, name string) ([]core.Profile, error) {
	var l []core.Profile
	return l, c.JSON("AddServers", &l, text, name)
}

// SaveProxyServer adds an HTTP or SOCKS5 server, or changes the one with this id.
func (c Client) SaveProxyServer(id, name string, s v2ray.ProxyServer) (core.Profile, error) {
	var p core.Profile
	b, err := json.Marshal(s)
	if err != nil {
		return p, err
	}
	return p, c.JSON("SaveProxyServer", &p, id, name, string(b))
}

// AddSubscription adds a list of servers by its address.
func (c Client) AddSubscription(address, name string) (core.Profile, error) {
	var p core.Profile
	return p, c.JSON("AddSubscription", &p, address, name)
}

func (c Client) importText(name, text string, read func(string) ([]byte, error)) (Imported, error) {
	if _, err := v2ray.Parse(text); err == nil { // share links or a Clash file
		l, err := c.AddServers(text, name)
		if err != nil {
			return Imported{}, err
		}
		return Imported{Profile: l[0], Warnings: []string{}, Added: len(l)}, nil
	}
	cfg, err := ovpn.ParseConfig(text, read)
	if err != nil {
		return Imported{}, err
	}
	var res Imported
	if err := c.JSON("ImportProfile", &res, name, cfg.Text, cfg.Username, cfg.Password); err != nil {
		return Imported{}, err
	}
	res.Added = 1
	res.Warnings = append(append([]string{}, cfg.Warnings...), res.Warnings...)
	return res, nil
}
