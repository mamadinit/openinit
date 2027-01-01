package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"openinit/internal/core"
	"openinit/internal/v2ray"
)

func added(p core.Profile) {
	if p.Kind == core.KindSubscription {
		fmt.Printf("added %q (%d servers)\n", p.Name, len(p.Servers))
		return
	}
	fmt.Printf("added %q (%s)\n", p.Name, p.Server)
}

// parseName takes --name from anywhere in args and returns the rest.
func parseName(args []string) (rest []string, name string, err error) {
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	n := fs.String("name", "", "")
	for len(args) > 0 {
		if args[0] == "-" { // standard input; the flag package stops there
			rest, args = append(rest, "-"), args[1:]
			continue
		}
		if fs.Parse(args) != nil {
			return nil, "", usageError{}
		}
		if args = fs.Args(); len(args) > 0 && args[0] != "-" {
			rest, args = append(rest, args[0]), args[1:]
		}
	}
	return rest, *n, nil
}

func (c cli) v2ray(cmd string, args []string) error {
	args, name, err := parseName(args)
	if err != nil {
		return err
	}
	switch cmd {
	case "add":
		if len(args) == 0 {
			return usageError{}
		}
		text := strings.Join(args, "\n")
		if text == "-" {
			b, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
			if err != nil {
				return err
			}
			text = string(b)
		}
		if v2ray.IsSubscription(text) {
			return fmt.Errorf("this is the address of a subscription; add it with: openinit sub add URL")
		}
		l, err := c.AddServers(text, name)
		if err != nil {
			return err
		}
		for _, p := range l {
			added(p)
		}
		return nil
	case "sub":
		switch {
		case len(args) == 2 && args[0] == "add":
			p, err := c.AddSubscription(args[1], name)
			if err != nil {
				return err
			}
			added(p)
			return nil
		case len(args) >= 1 && args[0] == "update":
			return c.updateSubscriptions(strings.Join(args[1:], " "))
		}
		return usageError{}
	case "servers":
		p, err := c.withServers(strings.Join(args, " "))
		if err != nil {
			return err
		}
		return c.printServers(p, p.Servers)
	case "test":
		p, err := c.withServers(strings.Join(args, " "))
		if err != nil {
			return err
		}
		var l []v2ray.Server
		if err := c.JSON("TestServers", &l, p.ID); err != nil {
			return err
		}
		return c.printServers(p, l)
	case "use":
		profile := ""
		if len(args) == 2 {
			profile, args = args[0], args[1:]
		}
		if len(args) != 1 {
			return usageError{}
		}
		p, err := c.withServers(profile)
		if err != nil {
			return err
		}
		if p.Kind != core.KindSubscription {
			return fmt.Errorf("%q is a single server", p.Name)
		}
		if args[0] == "auto" {
			return c.Call("SelectServer", nil, p.ID, "")
		}
		s, err := findServer(p, args[0])
		if err != nil {
			return err
		}
		return c.Call("SelectServer", nil, p.ID, s)
	}
	return usageError{}
}

// addProxy adds an HTTP or SOCKS5 server.
func (c cli) addProxy(args []string) error {
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	name, user, pass := fs.String("name", "", ""), fs.String("user", "", ""), fs.String("password", "", "")
	insecure := fs.Bool("insecure", false, "")
	var rest []string
	for len(args) > 0 {
		if fs.Parse(args) != nil {
			return usageError{}
		}
		if args = fs.Args(); len(args) > 0 {
			rest, args = append(rest, args[0]), args[1:]
		}
	}
	if len(rest) != 2 {
		return usageError{}
	}
	host, port, err := net.SplitHostPort(rest[1])
	if err != nil {
		return fmt.Errorf("write the server as HOST:PORT")
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		return fmt.Errorf("%q is not a port", port)
	}
	s := v2ray.ProxyServer{Type: rest[0], Server: host, Port: n, Username: *user, Password: *pass, Insecure: *insecure}
	if s.Type == "https" {
		s.Type, s.TLS = "http", true
	}
	p, err := c.SaveProxyServer("", *name, s)
	if err != nil {
		return err
	}
	added(p)
	return nil
}

// findServer accepts a name or an unambiguous part of one.
func findServer(p core.Profile, q string) (string, error) {
	var part []string
	for _, s := range p.Servers {
		if s.Name == q {
			return q, nil
		}
		if strings.Contains(strings.ToLower(s.Name), strings.ToLower(q)) {
			part = append(part, s.Name)
		}
	}
	switch len(part) {
	case 0:
		return "", fmt.Errorf("no server named %q", q)
	case 1:
		return part[0], nil
	}
	return "", fmt.Errorf("%q matches several servers", q)
}

// withServers finds a V2Ray profile. Without a name that is the connected one,
// the last one used, or the only one.
func (c cli) withServers(q string) (core.Profile, error) {
	if q != "" {
		p, err := c.find(q)
		if err == nil && p.Kind == core.KindOpenVPN {
			err = fmt.Errorf("%q is an OpenVPN profile", p.Name)
		}
		return p, err
	}
	var all, l []core.Profile
	if err := c.JSON("ListProfiles", &all); err != nil {
		return core.Profile{}, err
	}
	set, err := c.Settings()
	if err != nil {
		return core.Profile{}, err
	}
	for _, p := range all {
		if p.Kind != core.KindOpenVPN {
			if p.ID == set.LastProfile {
				return p, nil
			}
			l = append(l, p)
		}
	}
	if len(l) == 1 {
		return l[0], nil
	}
	if len(l) == 0 {
		return core.Profile{}, fmt.Errorf("there are no V2Ray servers; add them with: openinit add LINK, or openinit sub add URL")
	}
	return core.Profile{}, fmt.Errorf("say which profile; openinit list shows them")
}

func (c cli) printServers(p core.Profile, l []v2ray.Server) error {
	st, err := c.State()
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, s := range l {
		mark, delay := " ", ""
		if st.ProfileID == p.ID && st.Status == core.Connected && st.Server == s.Name {
			mark = "*"
		}
		if s.Delay > 0 {
			delay = fmt.Sprintf("%d ms", s.Delay)
		} else if s.Delay < 0 {
			delay = "no answer"
		}
		fmt.Fprintf(w, "%s %s\t%s\t%s\n", mark, s.Name, strings.ToLower(s.Type), delay)
	}
	if err := w.Flush(); err != nil || p.Kind != core.KindSubscription {
		return err
	}
	fmt.Println("chosen:", map[bool]string{true: "the fastest", false: p.Selected}[p.Selected == ""])
	if p.Total > 0 {
		fmt.Printf("used:   %s of %s\n", size(p.Used), size(p.Total))
	} else if p.Usage {
		fmt.Printf("used:   %s\n", size(p.Used))
	}
	if p.Expires > 0 {
		fmt.Println("until: ", time.Unix(p.Expires, 0).Format("2006-01-02"))
	}
	return nil
}

func (c cli) updateSubscriptions(q string) error {
	var l []core.Profile
	if q != "" {
		p, err := c.withServers(q)
		if err != nil {
			return err
		}
		l = []core.Profile{p}
	} else {
		var all []core.Profile
		if err := c.JSON("ListProfiles", &all); err != nil {
			return err
		}
		for _, p := range all {
			if p.Online {
				l = append(l, p)
			}
		}
		if len(l) == 0 {
			return fmt.Errorf("there are no subscriptions")
		}
	}
	var bad error
	for _, p := range l {
		var n core.Profile
		if err := c.JSON("UpdateSubscription", &n, p.ID); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", p.Name, err)
			bad = fmt.Errorf("not everything could be updated")
			continue
		}
		fmt.Printf("%s: %d servers\n", n.Name, len(n.Servers))
	}
	return bad
}
