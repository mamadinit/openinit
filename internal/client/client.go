// Package client talks to the openinit service. The transport is D-Bus on Linux
// and a named pipe on Windows.
package client

import (
	"encoding/json"
	"errors"

	"openinit/internal/core"
)

// Conn is a connection to the service.
type Conn interface {
	Call(method string, out any, args ...any) error
	// Changes delivers a value after something changed; several changes may
	// arrive as one.
	Changes() (<-chan struct{}, error)
}

// Error is a failure the service reported.
type Error struct{ Code, Msg string }

func (e *Error) Error() string { return e.Msg }

// NotRunning reports that nothing answers.
var NotRunning = errors.New(notRunning)

type Client struct{ Conn }

// JSON calls a method whose result is a JSON document.
func (c Client) JSON(method string, out any, args ...any) error {
	var s string
	if err := c.Call(method, &s, args...); err != nil {
		return err
	}
	return json.Unmarshal([]byte(s), out)
}

func (c Client) State() (core.State, error) {
	var s core.State
	return s, c.JSON("GetState", &s)
}

func (c Client) Settings() (core.Settings, error) {
	var s core.Settings
	return s, c.JSON("GetSettings", &s)
}

// Patch changes the given settings.
func (c Client) Patch(v map[string]any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.Call("UpdateSettings", nil, string(b))
}
