// openinit is the command-line client.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"openinit/internal/client"
	"openinit/internal/core"
	"openinit/internal/hotspot"
	"openinit/internal/version"
)

const usage = `openinit - OpenVPN and V2Ray client

Profiles
  openinit import FILE [--name NAME] [--json]   add an .ovpn, Clash or link file
  openinit add LINK... [--name NAME]            add single V2Ray servers (vless, vmess, trojan, ss,
                                                hysteria2, tuic, ...); "-" reads the links from input
  openinit add-proxy socks5|http|https HOST:PORT [--user USER] [--password PASS] [--name NAME]
                                                add an HTTP or SOCKS5 server by its details
  openinit sub add URL [--name NAME]            add a subscription
  openinit sub update [PROFILE]                 download its servers again (default: all)
  openinit list                                 list profiles
  openinit rename PROFILE NAME
  openinit remove PROFILE

Servers of a subscription
  openinit servers [PROFILE]                    list them
  openinit test [PROFILE]                       measure how fast they answer
  openinit use [PROFILE] SERVER|auto            choose one, or always the fastest

Connection
  openinit connect [PROFILE]                    connect (default: last profile)
  openinit disconnect
  openinit status [--json]
  openinit logs [-f]
  openinit mode tunnel|proxy|both               whole system, a SOCKS5/HTTP port, or both at once

Routing
  openinit iran direct|vpn                      Iranian sites: bypass the VPN or not
  openinit split all|listed                     everything uses the VPN, or only listed apps and domains
  openinit app list
  openinit app direct|vpn add|remove APP        APP is ` + appHelp + `
  openinit domain list
  openinit domain direct|vpn add|remove DOMAIN
  openinit app|domain direct|vpn add-list FILE  add many, one per line; "-" reads from input
  openinit app|domain direct|vpn set-list FILE  the same, but replace the list
  openinit update-lists                         download fresh Iran address ranges

Hotspot
  openinit hotspot on [--ssid NAME] [--password PASS] [--band 2.4|5]
  openinit hotspot off|status

Settings
  openinit settings                             show all settings as JSON
  openinit set KEY VALUE                        e.g. kill_switch false, proxy_port 1081, proxy_host 0.0.0.0
` + platformHelp + `
  openinit version
`

type cli struct{ client.Client }

// find accepts an id, a name or an unambiguous part of a name.
func (c cli) find(q string) (core.Profile, error) {
	var l, part []core.Profile
	if err := c.JSON("ListProfiles", &l); err != nil {
		return core.Profile{}, err
	}
	for _, p := range l {
		if p.ID == q || p.Name == q {
			return p, nil
		}
		if strings.Contains(strings.ToLower(p.Name), strings.ToLower(q)) {
			part = append(part, p)
		}
	}
	if len(part) == 1 {
		return part[0], nil
	}
	if len(part) > 1 {
		return core.Profile{}, fmt.Errorf("%q matches several profiles", q)
	}
	return core.Profile{}, fmt.Errorf("no profile named %q", q)
}

type usageError struct{}

func (usageError) Error() string { return "usage" }

func main() {
	err := run(os.Args[1:])
	if errors.As(err, &usageError{}) {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "openinit:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return usageError{}
	}
	cmd, args := args[0], args[1:]
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	if cmd == "version" || cmd == "--version" {
		fmt.Println("openinit", version.String)
		return nil
	}
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		fmt.Print(usage)
		return nil
	}
	if handled, err := platformCommand(cmd, args); handled {
		return err
	}
	conn, err := client.Dial()
	if err != nil {
		return err
	}
	c := cli{conn}
	switch cmd {
	case "import":
		return c.importFile(args)
	case "add", "sub", "servers", "test", "use":
		return c.v2ray(cmd, args)
	case "add-proxy":
		return c.addProxy(args)
	case "list":
		return c.list()
	case "rename", "remove":
		if arg(0) == "" || (cmd == "rename" && arg(1) == "") {
			return usageError{}
		}
		p, err := c.find(arg(0))
		if err != nil {
			return err
		}
		if cmd == "rename" {
			return c.Call("RenameProfile", nil, p.ID, arg(1))
		}
		return c.Call("DeleteProfile", nil, p.ID)
	case "connect":
		return c.connect(strings.Join(args, " "))
	case "disconnect":
		return c.Call("Disconnect", nil)
	case "status":
		return c.status(arg(0) == "--json")
	case "logs":
		return c.logs(arg(0) == "-f")
	case "mode":
		if arg(0) != core.ModeTunnel && arg(0) != core.ModeProxy && arg(0) != core.ModeBoth {
			return usageError{}
		}
		if err := c.Patch(map[string]any{"mode": arg(0)}); err != nil {
			return err
		}
		if arg(0) != core.ModeTunnel {
			s, _ := c.Settings()
			fmt.Printf("SOCKS5 and HTTP proxy: %s (while connected)\n", proxyAddress(s.ProxyHost, s.ProxyPort))
		}
		return nil
	case "iran":
		if arg(0) != "direct" && arg(0) != "vpn" {
			return usageError{}
		}
		return c.Patch(map[string]any{"iran_direct": arg(0) == "direct"})
	case "split":
		if arg(0) != core.SplitAll && arg(0) != core.SplitListed {
			return usageError{}
		}
		return c.Patch(map[string]any{"split": arg(0)})
	case "app", "domain":
		return c.lists(cmd, arg(0), arg(1), arg(2))
	case "update-lists":
		var n uint32
		if err := c.Call("UpdateLists", &n); err != nil {
			return err
		}
		fmt.Printf("%d Iranian address ranges\n", n)
		return nil
	case "hotspot":
		return c.hotspot(args)
	case "settings":
		s, err := c.Settings()
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(s, "", "  ")
		fmt.Println(string(b))
		return nil
	case "set":
		if len(args) != 2 {
			return usageError{}
		}
		var v any
		if args[0] == "proxy_host" || json.Unmarshal([]byte(args[1]), &v) != nil {
			v = args[1]
		}
		return c.Patch(map[string]any{args[0]: v})
	}
	return usageError{}
}

func (c cli) importFile(args []string) error {
	// Accept flags on either side of the file name.
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	name := fs.String("name", "", "")
	asJSON := fs.Bool("json", false, "")
	var file string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return usageError{}
		}
		if args = fs.Args(); len(args) > 0 {
			file, args = args[0], args[1:]
		}
	}
	if file == "" {
		return usageError{}
	}
	res, err := c.ImportFile(file, *name)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(res)
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(os.Stderr, "note:", w)
	}
	added(res.Profile)
	if res.Added > 1 {
		fmt.Printf("and %d more\n", res.Added-1)
	}
	return nil
}

func (c cli) list() error {
	var l []core.Profile
	if err := c.JSON("ListProfiles", &l); err != nil {
		return err
	}
	st, err := c.State()
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, p := range l {
		mark := " "
		if p.ID == st.ProfileID && st.Status == core.Connected {
			mark = "*"
		}
		kind := "openvpn"
		switch p.Kind {
		case core.KindServer:
			kind = strings.ToLower(p.Servers[0].Type)
		case core.KindSubscription:
			kind = fmt.Sprintf("subscription, %d servers", len(p.Servers))
		}
		fmt.Fprintf(w, "%s %s\t%s\t%s\t%s\n", mark, p.Name, kind, p.Server, p.ID)
	}
	return w.Flush()
}

func (c cli) lists(kind, way, op, value string) error {
	if way == "" || way == "list" {
		s, err := c.Settings()
		if err != nil {
			return err
		}
		direct, vpn := s.DirectDomains, s.VPNDomains
		if kind == "app" {
			direct, vpn = s.ExcludeApps, s.IncludeApps
		}
		for _, x := range direct {
			fmt.Println("direct ", x)
		}
		for _, x := range vpn {
			fmt.Println("vpn    ", x)
		}
		return nil
	}
	list := map[string]string{"app direct": "exclude_apps", "app vpn": "include_apps",
		"domain direct": "direct_domains", "domain vpn": "vpn_domains"}[kind+" "+way]
	if list == "" || value == "" {
		return usageError{}
	}
	if op == "add-list" || op == "set-list" {
		return c.manyAtOnce(list, map[string]string{"add-list": "add-list", "set-list": "set"}[op], value)
	}
	if op != "add" && op != "remove" {
		return usageError{}
	}
	if kind == "app" {
		var m string
		if err := c.Call("ResolveApp", &m, value); err == nil {
			value = m
		} else if op == "add" {
			return err
		}
	}
	if err := c.Call("EditList", nil, list, op, value); err != nil {
		return err
	}
	fmt.Println(op, value)
	if s, err := c.Settings(); err == nil && kind == "app" && op == "add" && (s.Split == core.SplitListed) != (way == "vpn") {
		fmt.Fprintf(os.Stderr, "note: this list is not in use while split is %q\n", s.Split)
	}
	return nil
}

// manyAtOnce changes a list with the lines of a file.
func (c cli) manyAtOnce(list, op, file string) error {
	in := os.Stdin
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		in = f
	}
	text, err := io.ReadAll(io.LimitReader(in, 2<<20))
	if err != nil {
		return err
	}
	if err := c.Call("EditList", nil, list, op, string(text)); err != nil {
		return err
	}
	s, err := c.Settings()
	if err != nil {
		return err
	}
	l := map[string][]string{"exclude_apps": s.ExcludeApps, "include_apps": s.IncludeApps,
		"direct_domains": s.DirectDomains, "vpn_domains": s.VPNDomains}[list]
	fmt.Println(len(l), "entries in the list")
	return nil
}

func proxyAddress(host string, port int) string { return net.JoinHostPort(host, strconv.Itoa(port)) }

// watch calls f now and after every change until f says it is done.
func (c cli) watch(f func(core.State) (bool, error)) error {
	ch, err := c.Changes()
	if err != nil {
		return err
	}
	for {
		s, err := c.State()
		if err != nil {
			return err
		}
		if done, err := f(s); done || err != nil {
			return err
		}
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
		}
	}
}

func (c cli) connect(name string) error {
	id := ""
	if name != "" {
		p, err := c.find(name)
		if err != nil {
			return err
		}
		id = p.ID
	}
	if err := c.Call("Connect", nil, id); err != nil {
		return err
	}
	// Ctrl+C while waiting cancels the attempt.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-stop
		c.Call("Disconnect", nil)
		fmt.Fprintln(os.Stderr, "cancelled")
		os.Exit(130)
	}()
	shown := map[string]bool{}
	return c.watch(func(s core.State) (bool, error) {
		if s.LastProblem != "" && !shown[s.LastProblem] {
			shown[s.LastProblem] = true
			fmt.Fprintln(os.Stderr, "  ", s.LastProblem)
		}
		switch s.Status {
		case core.Connected:
			if s.OtherVPN != "" {
				fmt.Fprintf(os.Stderr, "note: another VPN (%s) is active; \"direct\" traffic will use it\n", s.OtherVPN)
			}
			if s.IP != "" {
				fmt.Printf("connected to %s, address %s\n", s.ProfileName, s.IP)
			} else {
				fmt.Printf("connected to %s, server %s\n", s.ProfileName, s.Server)
			}
			if s.Mode != core.ModeTunnel {
				fmt.Printf("SOCKS5 and HTTP proxy: %s\n", proxyAddress(s.ProxyHost, s.ProxyPort))
			}
			return true, nil
		case core.NeedAuth:
			if s.Auth == nil {
				return false, nil
			}
			if s.Auth.Failed {
				fmt.Fprintln(os.Stderr, "the login was rejected, try again")
			}
			return false, c.login(s.Auth)
		case core.Disconnected, core.Blocked:
			if s.Error != "" {
				return true, errors.New(s.Error)
			}
			return true, errors.New("the connection was cancelled")
		}
		return false, nil
	})
}

func (c cli) login(a *core.AuthRequest) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		c.Call("Disconnect", nil)
		return errors.New("a username and password are needed; run this in a terminal or save them first")
	}
	in := bufio.NewReader(os.Stdin)
	line := func(prompt string) string {
		fmt.Fprint(os.Stderr, prompt)
		s, _ := in.ReadString('\n')
		return strings.TrimRight(s, "\r\n")
	}
	secret := func(prompt string) (string, error) {
		fmt.Fprint(os.Stderr, prompt)
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	user, prompt := "", "Private key password: "
	if a.Type == "Auth" {
		prompt = "Password: "
		label := "Username: "
		if a.Username != "" {
			label = fmt.Sprintf("Username [%s]: ", a.Username)
		}
		if user = line(label); user == "" {
			user = a.Username
		}
	}
	pass, err := secret(prompt)
	if err != nil {
		return err
	}
	otp := ""
	if a.Challenge != "" {
		if a.Echo {
			otp = line(a.Challenge + " ")
		} else if otp, err = secret(a.Challenge + " "); err != nil {
			return err
		}
	}
	remember := a.Challenge == "" && strings.HasPrefix(strings.ToLower(line("Remember? [y/N] ")), "y")
	return c.Call("SubmitAuth", nil, user, pass, otp, remember)
}

func size(n uint64) string {
	f, u := float64(n), 0
	for f >= 1024 && u < 4 {
		f, u = f/1024, u+1
	}
	return fmt.Sprintf("%.1f %s", f, []string{"B", "KiB", "MiB", "GiB", "TiB"}[u])
}

func (c cli) status(asJSON bool) error {
	s, err := c.State()
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(s)
	}
	set, err := c.Settings()
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	row := func(k string, v any) { fmt.Fprintf(w, "%s\t%v\n", k, v) }
	row("status", s.Status)
	if s.ProfileName != "" {
		row("profile", s.ProfileName)
	}
	if s.Status == core.Connected {
		row("server", s.Server)
		if s.IP != "" {
			row("address", strings.TrimSpace(s.IP+" "+s.IP6))
		}
		row("since", time.Unix(s.Since, 0).Format("2006-01-02 15:04:05"))
		row("traffic", size(s.Rx)+" down, "+size(s.Tx)+" up")
	}
	if s.Error != "" {
		row("error", s.Error)
	}
	row("mode", s.Mode)
	if s.Mode != core.ModeTunnel {
		row("proxy", proxyAddress(s.ProxyHost, s.ProxyPort))
		for _, a := range s.ProxyLAN {
			row("", "other devices: "+proxyAddress(a, s.ProxyPort))
		}
	}
	if s.Mode != core.ModeProxy {
		row("split", set.Split)
	}
	row("iran", map[bool]string{true: "direct", false: "vpn"}[set.IranDirect])
	row("hotspot", map[bool]string{true: "on", false: "off"}[s.Hotspot])
	return w.Flush()
}

func (c cli) logs(follow bool) error {
	var shown []string
	for {
		var l []string
		if err := c.Call("GetLogs", &l); err != nil {
			return err
		}
		start := 0
		if len(shown) > 0 {
			last := shown[len(shown)-1]
			for i := len(l) - 1; i >= 0; i-- {
				if l[i] == last {
					start = i + 1
					break
				}
			}
		}
		for _, x := range l[start:] {
			fmt.Println(x)
		}
		if !follow {
			return nil
		}
		shown = l
		time.Sleep(time.Second)
	}
}

func (c cli) hotspot(args []string) error {
	op := ""
	if len(args) > 0 {
		op, args = args[0], args[1:]
	}
	switch op {
	case "on":
		fs := flag.NewFlagSet("hotspot", flag.ContinueOnError)
		ssid, pass, band := fs.String("ssid", "", ""), fs.String("password", "", ""), fs.String("band", "", "")
		if fs.Parse(args) != nil || fs.NArg() > 0 {
			return usageError{}
		}
		h := map[string]any{}
		for k, v := range map[string]string{"ssid": *ssid, "password": *pass, "band": *band} {
			if v != "" {
				h[k] = v
			}
		}
		if len(h) > 0 {
			if err := c.Patch(map[string]any{"hotspot": h}); err != nil {
				return err
			}
		}
		if err := c.Call("StartHotspot", nil); err != nil {
			return err
		}
		s, err := c.Settings()
		if err != nil {
			return err
		}
		fmt.Printf("network   %s\npassword  %s\n", s.Hotspot.SSID, s.Hotspot.Password)
		return nil
	case "off":
		return c.Call("StopHotspot", nil)
	case "status":
		s, err := c.State()
		if err != nil {
			return err
		}
		if !s.Hotspot {
			fmt.Println("off")
			return nil
		}
		var l []hotspot.Client
		if err := c.JSON("HotspotClients", &l); err != nil {
			return err
		}
		fmt.Printf("on (%s), %d device(s)\n", s.HotspotIf, len(l))
		for _, d := range l {
			fmt.Println(" ", d.MAC, d.IP, d.Name)
		}
		return nil
	}
	return usageError{}
}
