// Package sysproxy points the Windows proxy settings of the current user at
// openinit while proxy mode is connected.
package sysproxy

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"openinit/internal/client"
	"openinit/internal/core"
)

const (
	inetKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	ownKey  = `Software\openinit`
	bypass  = "localhost;127.*;10.*;192.168.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;<local>"
)

// Enabled reports whether the user asked for it.
func Enabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, ownKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("SystemProxy")
	return err == nil && v == 1
}

func setEnabled(on uint32) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, ownKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetDWordValue("SystemProxy", on)
}

// Enable turns the feature on. A small background process keeps the setting in
// step with the connection, so that a stopped VPN never leaves a dead proxy.
func Enable() error {
	if err := setEnabled(1); err != nil {
		return err
	}
	return StartGuard()
}

func Disable() error {
	if err := setEnabled(0); err != nil {
		return err
	}
	return revert()
}

// StartGuard starts the background process; a second one ends at once.
func StartGuard() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	c := exec.Command(filepath.Join(filepath.Dir(self), "openinit.exe"), "system-proxy", "guard")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

// Guard follows the connection until the feature is turned off.
func Guard() error {
	name, _ := windows.UTF16PtrFromString(`Local\openinit-system-proxy`)
	h, err := windows.CreateMutex(nil, false, name)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(h)
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	defer revert()
	c, err := client.Dial()
	if err != nil {
		return err
	}
	changes, err := c.Changes()
	if err != nil {
		return err
	}
	for Enabled() {
		s, err := c.State()
		if err == nil && s.Mode == core.ModeProxy &&
			(s.Status == core.Connected || s.Status == core.Reconnecting || s.Status == core.Blocked) {
			err = apply(net.JoinHostPort(core.LocalProxy(s.ProxyHost), strconv.Itoa(s.ProxyPort)))
		} else {
			err = revert()
		}
		if err != nil {
			return err
		}
		select {
		case <-changes:
		case <-time.After(3 * time.Second):
		}
	}
	return nil
}

func apply(server string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, inetKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if v, _, err := k.GetStringValue("ProxyServer"); err == nil && v == server {
		if on, _, _ := k.GetIntegerValue("ProxyEnable"); on == 1 {
			return nil
		}
	}
	own, _, err := registry.CreateKey(registry.CURRENT_USER, ownKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer own.Close()
	if saved, _, _ := own.GetIntegerValue("ProxySaved"); saved != 1 {
		on, _, _ := k.GetIntegerValue("ProxyEnable")
		srv, _, _ := k.GetStringValue("ProxyServer")
		over, _, _ := k.GetStringValue("ProxyOverride")
		if err := errors.Join(own.SetDWordValue("ProxyEnable", uint32(on)), own.SetStringValue("ProxyServer", srv),
			own.SetStringValue("ProxyOverride", over), own.SetDWordValue("ProxySaved", 1)); err != nil {
			return err
		}
	}
	err = errors.Join(k.SetStringValue("ProxyServer", server), k.SetStringValue("ProxyOverride", bypass), k.SetDWordValue("ProxyEnable", 1))
	announce()
	return err
}

func revert() error {
	own, err := registry.OpenKey(registry.CURRENT_USER, ownKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return nil
	}
	defer own.Close()
	if saved, _, _ := own.GetIntegerValue("ProxySaved"); saved != 1 {
		return nil
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, inetKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	on, _, _ := own.GetIntegerValue("ProxyEnable")
	if err := k.SetDWordValue("ProxyEnable", uint32(on)); err != nil {
		return err
	}
	for _, n := range []string{"ProxyServer", "ProxyOverride"} {
		if v, _, _ := own.GetStringValue(n); v != "" {
			k.SetStringValue(n, v)
		} else {
			k.DeleteValue(n)
		}
	}
	announce()
	return own.DeleteValue("ProxySaved")
}

// announce makes running programs read the settings again.
func announce() {
	p := windows.NewLazySystemDLL("wininet.dll").NewProc("InternetSetOptionW")
	const settingsChanged, refresh = 39, 37
	p.Call(0, settingsChanged, 0, 0)
	p.Call(0, refresh, 0, 0)
}
