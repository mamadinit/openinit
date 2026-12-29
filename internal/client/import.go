package client

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"openinit/internal/core"
	"openinit/internal/ovpn"
)

type Imported struct {
	Profile  core.Profile `json:"profile"`
	Warnings []string     `json:"warnings"`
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

func (c Client) importText(name, text string, read func(string) ([]byte, error)) (Imported, error) {
	cfg, err := ovpn.ParseConfig(text, read)
	if err != nil {
		return Imported{}, err
	}
	var res Imported
	if err := c.JSON("ImportProfile", &res, name, cfg.Text, cfg.Username, cfg.Password); err != nil {
		return Imported{}, err
	}
	res.Warnings = append(append([]string{}, cfg.Warnings...), res.Warnings...)
	return res, nil
}
