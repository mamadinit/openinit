package client

import (
	"errors"
	"fmt"
	"strings"

	"github.com/godbus/dbus/v5"

	"openinit/internal/bus"
)

const notRunning = "the openinit service is not running; try: sudo systemctl start openinitd"

type dbusConn struct {
	conn *dbus.Conn
	obj  dbus.BusObject
}

func Dial() (Client, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return Client{}, fmt.Errorf("cannot reach the system bus: %w", err)
	}
	return Client{&dbusConn{conn, conn.Object(bus.Name, bus.Path)}}, nil
}

func (c *dbusConn) Call(method string, out any, args ...any) error {
	call := c.obj.Call(bus.Iface+"."+method, 0, args...)
	if call.Err != nil {
		var de dbus.Error
		if errors.As(call.Err, &de) {
			if de.Name == "org.freedesktop.DBus.Error.ServiceUnknown" || strings.HasPrefix(de.Name, "org.freedesktop.systemd1.") {
				return NotRunning
			}
			if len(de.Body) > 0 {
				return &Error{strings.TrimPrefix(de.Name, bus.ErrorPre), fmt.Sprint(de.Body[0])}
			}
		}
		return call.Err
	}
	if out == nil {
		return nil
	}
	return call.Store(out)
}

func (c *dbusConn) Changes() (<-chan struct{}, error) {
	in := make(chan *dbus.Signal, 64)
	c.conn.Signal(in)
	if err := c.conn.AddMatchSignal(dbus.WithMatchInterface(bus.Iface), dbus.WithMatchMember("Changed")); err != nil {
		return nil, err
	}
	out := make(chan struct{}, 1)
	go func() {
		for range in {
			select {
			case out <- struct{}{}:
			default:
			}
		}
	}()
	return out, nil
}
