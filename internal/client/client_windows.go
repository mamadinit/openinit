package client

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"openinit/internal/pipe"
)

const notRunning = "the openinit service is not running; start \"openinit\" in Services, or run: sc start openinitd"

type pipeConn struct{}

func Dial() (Client, error) { return Client{pipeConn{}}, nil }

// Call uses a connection of its own, so calls can overlap.
func (pipeConn) Call(method string, out any, args ...any) error {
	timeout := 5 * time.Second
	c, err := winio.DialPipe(pipe.Name, &timeout)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return &Error{"denied", "you are not allowed to control the VPN"}
		}
		return NotRunning
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Minute))
	req := pipe.Request{Method: method}
	for _, a := range args {
		b, err := json.Marshal(a)
		if err != nil {
			return err
		}
		req.Args = append(req.Args, b)
	}
	if err := json.NewEncoder(c).Encode(req); err != nil {
		return NotRunning
	}
	var res pipe.Response
	if err := json.NewDecoder(c).Decode(&res); err != nil {
		return NotRunning
	}
	if res.Error != "" {
		return &Error{res.Code, res.Error}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(res.Result, out)
}

func (c pipeConn) Changes() (<-chan struct{}, error) {
	out := make(chan struct{}, 1)
	go func() {
		var seq uint64
		for {
			if err := c.Call("Wait", &seq, seq); err != nil {
				time.Sleep(time.Second)
			}
			select {
			case out <- struct{}{}:
			default:
			}
		}
	}()
	return out, nil
}
