// Package bus publishes the engine on the system D-Bus.
package bus

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"

	"openinit/internal/apps"
	"openinit/internal/core"
)

const (
	Name     = "org.openinit.Daemon"
	Path     = dbus.ObjectPath("/org/openinit/Daemon")
	Iface    = "org.openinit.Daemon1"
	ErrorPre = "org.openinit.Error."
	action   = "org.openinit.control"
)

// Service holds the exported methods. Structures travel as JSON strings.
// Every call is authorised, including reads, since settings contain the
// hotspot password and logs contain server addresses.
type Service struct {
	E    *core.Engine
	Conn *dbus.Conn
}

func (s *Service) allow(sender dbus.Sender) *dbus.Error {
	var uid uint32
	if err := s.Conn.BusObject().Call("org.freedesktop.DBus.GetConnectionUnixUser", 0, string(sender)).Store(&uid); err == nil && uid == 0 {
		return nil
	}
	subject := struct {
		Kind    string
		Details map[string]dbus.Variant
	}{"system-bus-name", map[string]dbus.Variant{"name": dbus.MakeVariant(string(sender))}}
	var res struct {
		OK, Challenge bool
		Details       map[string]string
	}
	err := s.Conn.Object("org.freedesktop.PolicyKit1", "/org/freedesktop/PolicyKit1/Authority").
		Call("org.freedesktop.PolicyKit1.Authority.CheckAuthorization", 0, subject, action, map[string]string{}, uint32(1), "").Store(&res)
	if err != nil {
		return dbus.NewError(ErrorPre+"denied", []any{"could not check permissions: " + err.Error()})
	}
	if !res.OK {
		return dbus.NewError(ErrorPre+"denied", []any{"you are not allowed to control the VPN"})
	}
	return nil
}

func wrap(err error) *dbus.Error {
	if err == nil {
		return nil
	}
	code := "internal"
	var ce *core.Error
	if errors.As(err, &ce) {
		code = ce.Code
	}
	return dbus.NewError(ErrorPre+code, []any{err.Error()})
}

func (s *Service) do(sender dbus.Sender, f func() error) *dbus.Error {
	if e := s.allow(sender); e != nil {
		return e
	}
	return wrap(f())
}

func (s *Service) json(sender dbus.Sender, f func() (any, error)) (string, *dbus.Error) {
	var out []byte
	err := s.do(sender, func() error {
		v, err := f()
		if err != nil {
			return err
		}
		out, err = json.Marshal(v)
		return err
	})
	return string(out), err
}

func (s *Service) GetState(p dbus.Sender) (string, *dbus.Error) {
	return s.json(p, func() (any, error) { return s.E.State(), nil })
}

func (s *Service) GetSettings(p dbus.Sender) (string, *dbus.Error) {
	return s.json(p, func() (any, error) { return s.E.Settings(), nil })
}

func (s *Service) GetLogs(p dbus.Sender) ([]string, *dbus.Error) {
	var l []string
	err := s.do(p, func() error { l = s.E.Logs(); return nil })
	return l, err
}

func (s *Service) ListProfiles(p dbus.Sender) (string, *dbus.Error) {
	return s.json(p, func() (any, error) { return s.E.Profiles(), nil })
}

func (s *Service) ImportProfile(p dbus.Sender, name, config, user, pass string) (string, *dbus.Error) {
	return s.json(p, func() (any, error) {
		pr, warnings, err := s.E.Import(name, config, user, pass)
		return map[string]any{"profile": pr, "warnings": append([]string{}, warnings...)}, err
	})
}

func (s *Service) AddServers(p dbus.Sender, text, name string) (string, *dbus.Error) {
	return s.json(p, func() (any, error) { return s.E.AddServers(text, name) })
}

func (s *Service) SaveProxyServer(p dbus.Sender, id, name, details string) (string, *dbus.Error) {
	return s.json(p, func() (any, error) { return s.E.SaveProxyServer(id, name, details) })
}

func (s *Service) AddSubscription(p dbus.Sender, address, name string) (string, *dbus.Error) {
	return s.json(p, func() (any, error) { return s.E.AddSubscription(address, name) })
}

func (s *Service) UpdateSubscription(p dbus.Sender, id string) (string, *dbus.Error) {
	return s.json(p, func() (any, error) { return s.E.UpdateSubscription(id) })
}

func (s *Service) SelectServer(p dbus.Sender, id, name string) *dbus.Error {
	return s.do(p, func() error { return s.E.SelectServer(id, name) })
}

func (s *Service) TestServers(p dbus.Sender, id string) (string, *dbus.Error) {
	return s.json(p, func() (any, error) { return s.E.TestServers(id) })
}

func (s *Service) DeleteProfile(p dbus.Sender, id string) *dbus.Error {
	return s.do(p, func() error { return s.E.DeleteProfile(id) })
}

func (s *Service) RenameProfile(p dbus.Sender, id, name string) *dbus.Error {
	return s.do(p, func() error { return s.E.RenameProfile(id, name) })
}

func (s *Service) SetCredentials(p dbus.Sender, id, user, pass string) *dbus.Error {
	return s.do(p, func() error { return s.E.SetCredentials(id, user, pass) })
}

func (s *Service) Connect(p dbus.Sender, id string) *dbus.Error {
	return s.do(p, func() error { return s.E.Connect(id) })
}

func (s *Service) Disconnect(p dbus.Sender) *dbus.Error {
	return s.do(p, s.E.Disconnect)
}

func (s *Service) SubmitAuth(p dbus.Sender, user, pass, otp string, remember bool) *dbus.Error {
	return s.do(p, func() error { return s.E.SubmitAuth(user, pass, otp, remember) })
}

func (s *Service) UpdateSettings(p dbus.Sender, patch string) *dbus.Error {
	return s.do(p, func() error { return s.E.UpdateSettings(patch) })
}

func (s *Service) EditList(p dbus.Sender, list, op, value string) *dbus.Error {
	return s.do(p, func() error { return s.E.EditList(list, op, value) })
}

func (s *Service) ResolveApp(p dbus.Sender, command string) (string, *dbus.Error) {
	var m string
	err := s.do(p, func() (err error) {
		if m, err = apps.Resolve(command); err != nil {
			err = &core.Error{Code: "invalid", Msg: err.Error()}
		}
		return
	})
	return m, err
}

func (s *Service) StartHotspot(p dbus.Sender) *dbus.Error { return s.do(p, s.E.StartHotspot) }
func (s *Service) StopHotspot(p dbus.Sender) *dbus.Error  { return s.do(p, s.E.StopHotspot) }

func (s *Service) HotspotClients(p dbus.Sender) (string, *dbus.Error) {
	return s.json(p, func() (any, error) { return s.E.HotspotClients(), nil })
}

func (s *Service) UpdateLists(p dbus.Sender) (uint32, *dbus.Error) {
	var n int
	err := s.do(p, func() (err error) { n, err = s.E.UpdateLists(); return })
	return uint32(n), err
}

// Changed tells clients to read state, settings or profiles again. It carries
// no data because every user on the machine can receive it.
func (s *Service) Changed(kind string) { s.Conn.Emit(Path, Iface+".Changed", kind) }

func (s *Service) Export() error {
	table := map[string]any{"GetState": s.GetState, "GetSettings": s.GetSettings, "GetLogs": s.GetLogs,
		"ListProfiles": s.ListProfiles, "ImportProfile": s.ImportProfile, "DeleteProfile": s.DeleteProfile,
		"AddServers": s.AddServers, "SaveProxyServer": s.SaveProxyServer, "AddSubscription": s.AddSubscription, "UpdateSubscription": s.UpdateSubscription,
		"SelectServer": s.SelectServer, "TestServers": s.TestServers,
		"RenameProfile": s.RenameProfile, "SetCredentials": s.SetCredentials, "Connect": s.Connect,
		"Disconnect": s.Disconnect, "SubmitAuth": s.SubmitAuth, "UpdateSettings": s.UpdateSettings,
		"EditList": s.EditList, "ResolveApp": s.ResolveApp, "StartHotspot": s.StartHotspot,
		"StopHotspot": s.StopHotspot, "HotspotClients": s.HotspotClients, "UpdateLists": s.UpdateLists}
	if err := s.Conn.ExportMethodTable(table, Path, Iface); err != nil {
		return err
	}
	node := &introspect.Node{Name: string(Path), Interfaces: []introspect.Interface{introspect.IntrospectData,
		{Name: Iface, Methods: methods(s, table), Signals: []introspect.Signal{{Name: "Changed", Args: []introspect.Arg{{Name: "kind", Type: "s"}}}}}}}
	if err := s.Conn.Export(introspect.NewIntrospectable(node), Path, "org.freedesktop.DBus.Introspectable"); err != nil {
		return err
	}
	r, err := s.Conn.RequestName(Name, dbus.NameFlagDoNotQueue)
	if err != nil {
		return err
	}
	if r != dbus.RequestNameReplyPrimaryOwner {
		return fmt.Errorf("%s is already running", Name)
	}
	return nil
}

func methods(s *Service, table map[string]any) []introspect.Method {
	var out []introspect.Method
	for _, m := range introspect.Methods(s) {
		if _, ok := table[m.Name]; ok {
			out = append(out, m)
		}
	}
	return out
}
