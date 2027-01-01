// e2e checks an installed openinit on a real Windows machine against the
// server that test/windows/server.sh runs. It changes the network settings of
// the machine it runs on; use it on a throw-away machine only.
//
//	e2e.exe CLIENT.ovpn PROBE.exe
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/net/websocket"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	page    = "203.0.113.80:80"   // exists only behind the VPN
	echo    = "203.0.113.80:9999" // the same, UDP
	real    = "1.0.0.1:443"       // refused by the VPN server, so reachable only directly
	ntp     = "216.239.35.0:123"  // the same, UDP
	iranian = "217.218.127.127"
	foreign = "8.8.8.8"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")

	dir    = filepath.Join(os.Getenv("ProgramFiles"), "openinit")
	failed []string
	probes = map[string]string{}
)

func expect(what string, ok bool, detail ...any) {
	if ok {
		fmt.Println("  ok   ", what)
		return
	}
	line := what + "  " + fmt.Sprint(detail...)
	fmt.Println("  FAIL ", line)
	failed = append(failed, line)
}

func run(name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.WaitDelay = time.Second // background children may keep the pipe open
	out, err := c.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil && s == "" {
		s = err.Error()
	}
	return s
}

func cli(args ...string) string { return run(filepath.Join(dir, "openinit.exe"), args...) }

func must(args ...string) string {
	before := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, filepath.Join(dir, "openinit.exe"), args...)
	c.WaitDelay = time.Second
	out, err := c.CombinedOutput()
	ok := err == nil || errors.Is(err, exec.ErrWaitDelay)
	expect("openinit "+strings.Join(args, " "), ok, string(out), " ", err, " after ", time.Since(before).Round(time.Second))
	if !ok && args[0] == "connect" {
		finish() // nothing else can work
	}
	return string(out)
}

func status() (s struct {
	Status, Server, Error, Last_problem string
	Rx                                  uint64
}) {
	json.Unmarshal([]byte(cli("status", "--json")), &s)
	return
}

func ps(script string) string {
	return run("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
}

// probe runs a copy of the probe; "yes" means the connection worked.
func probe(which, kind, target string, rest ...string) string {
	return run(probes[which], append([]string{kind, target}, rest...)...)
}

func yes(s string) bool { return strings.HasPrefix(s, "yes") }

func checkYes(what, got string) { expect(what, yes(got), got) }
func checkNo(what, got string)  { expect(what, !yes(got), got) }

func wait(f func() bool, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		if f() {
			return true
		}
	}
	return f()
}

func routeVia(ip string) string {
	return ps("(Find-NetRoute -RemoteIPAddress " + ip + " | Select-Object -Last 1).InterfaceAlias")
}

func ourRoutes() string {
	return ps("@(Get-NetRoute -ErrorAction SilentlyContinue | Where-Object { $_.RouteMetric -in 4917,4918 }).Count")
}

func physicalIP() string {
	c, err := net.Dial("udp4", foreign+":53")
	if err != nil {
		return ""
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

func main() {
	time.AfterFunc(13*time.Minute, func() { expect("the test ends in time", false); finish() })
	config, tool := os.Args[1], os.Args[2]
	for _, n := range []string{"plain", "chosen"} {
		data, err := os.ReadFile(tool)
		if err != nil {
			panic(err)
		}
		probes[n], _ = filepath.Abs("probe-" + n + ".exe")
		if err := os.WriteFile(probes[n], data, 0o755); err != nil {
			panic(err)
		}
	}
	ip := physicalIP()
	fmt.Println("physical address", ip)

	fmt.Println("== before")
	checkNo("the page is unreachable without the VPN", probe("plain", "http", page))
	checkYes("the real internet works", probe("plain", "tls", real))
	checkYes("real UDP works", probe("plain", "ntp", ntp))

	must("import", config, "--name", "ci")
	// Keeps this machine's own connection to GitHub alive.
	for _, d := range []string{"github.com", "githubusercontent.com", "githubapp.com", "windows.net", "azure.com"} {
		must("domain", "direct", "add", d)
	}

	fmt.Println("== tunnel mode")
	must("connect", "ci")
	checkYes("the page opens through the VPN", probe("plain", "http", page))
	checkYes("UDP goes through the VPN", probe("plain", "udp", echo))
	checkNo("a foreign address does not bypass the VPN", probe("plain", "tls", real))
	checkNo("binding to the network card does not bypass it", probe("plain", "tls", real, ip))
	checkYes("names of the VPN resolve", probe("plain", "http", "page.test:80"))
	via := routeVia(foreign)
	expect("foreign addresses are routed to the VPN", via == "openinit", via)
	via = routeVia(iranian)
	expect("Iranian addresses are routed directly", via != "openinit" && via != "", via)
	must("iran", "vpn")
	via = routeVia(iranian)
	expect("they use the VPN when asked to", via == "openinit", via)
	must("iran", "direct")
	checkNo("before the domain rule", probe("plain", "tls", "one.one.one.one:443"))
	must("domain", "direct", "add", "one.one.one.one")
	checkYes("a listed domain bypasses the VPN", probe("plain", "tls", "one.one.one.one:443"))
	if len(failed) > 0 {
		fmt.Println("DNS:", ps("Resolve-DnsName one.one.one.one -Type A -Server 127.77.0.53 2>&1 | Out-String; Get-DnsClientServerAddress -AddressFamily IPv4 | Out-String"))
	}
	must("domain", "direct", "remove", "one.one.one.one")
	checkNo("and stops doing so", probe("plain", "tls", "one.one.one.one:443"))
	expect("traffic is counted", status().Rx > 0)

	fmt.Println("== app rules: everything except")
	must("app", "direct", "add", probes["chosen"])
	checkYes("the chosen program bypasses the VPN", probe("chosen", "tls", real))
	checkYes("also with UDP", probe("chosen", "ntp", ntp))
	checkNo("it does not reach the VPN", probe("chosen", "http", page))
	checkNo("others stay in the VPN", probe("plain", "tls", real))
	checkYes("others reach the page", probe("plain", "http", page))
	must("app", "direct", "remove", probes["chosen"])
	checkNo("no exception after removing the rule", probe("chosen", "tls", real))

	fmt.Println("== app rules: only")
	must("app", "vpn", "add", probes["chosen"])
	must("split", "listed")
	checkYes("the chosen program uses the VPN", probe("chosen", "http", page))
	checkYes("also with UDP", probe("chosen", "udp", echo))
	checkNo("it does not leave the VPN", probe("chosen", "tls", real))
	checkYes("others go directly", probe("plain", "tls", real))
	checkNo("others do not reach the VPN", probe("plain", "http", page))
	must("split", "all")

	fmt.Println("== proxy mode")
	must("mode", "proxy")
	checkYes("other programs go directly", probe("plain", "tls", real))
	checkNo("and not through the VPN", probe("plain", "http", page))
	for _, p := range []string{"socks5h", "http"} {
		out := run("curl.exe", "-s", "-m", "10", "-x", p+"://127.0.0.1:1080", "http://page.test/")
		expect(p+" proxy", out == "via vpn", out)
	}
	proxyServer := func() string {
		return ps(`$k = Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings'; "$($k.ProxyEnable) $($k.ProxyServer)"`)
	}
	before := proxyServer()
	must("system-proxy", "on")
	expect("the system proxy is set", wait(func() bool { return proxyServer() == "1 127.0.0.1:1080" }, 15*time.Second), proxyServer())
	must("mode", "tunnel")
	expect("it is put back when the mode changes", wait(func() bool { return strings.HasPrefix(proxyServer(), "0") }, 15*time.Second), proxyServer(), " before: ", before)
	must("system-proxy", "off")

	fmt.Println("== tunnel and proxy at once")
	must("mode", "both")
	checkYes("the page opens through the tunnel", probe("plain", "http", page))
	checkNo("a foreign address does not bypass it", probe("plain", "tls", real))
	viaProxy := func(host string) string {
		return run("curl.exe", "-s", "-m", "10", "-x", "socks5h://"+host+":1080", "http://page.test/")
	}
	out := viaProxy("127.0.0.1")
	expect("the proxy works next to it", out == "via vpn", out)
	out = viaProxy(ip)
	expect("the proxy is not open to the network", out != "via vpn", out)
	rule := func() bool {
		return strings.Contains(run("netsh", "advfirewall", "firewall", "show", "rule", "name=openinit proxy"), "openinit proxy")
	}
	expect("neither is the firewall", !rule())
	must("set", "proxy_host", "0.0.0.0")
	out = viaProxy(ip)
	expect("another host: the proxy answers on the network", out == "via vpn", out)
	out = viaProxy("127.0.0.1")
	expect("and still on this computer", out == "via vpn", out)
	expect("the firewall lets devices in", rule())
	other := func(target string) string { // the server's virtual machine is another device
		return run("wsl", "-d", "Ubuntu-24.04", "-u", "root", "--", "sh", "-c",
			"curl -s -m 10 -x http://$(ip route show default | cut -d' ' -f3):1080 "+target)
	}
	out = other("http://page.test/")
	expect("another device uses the proxy", out == "via vpn", out)
	out = other("http://" + ip + ":445/")
	expect("but cannot reach this computer's services through it", strings.Contains(out, "not allowed"), out)
	must("set", "proxy_host", ip)
	out = viaProxy(ip)
	expect("a single address as host", out == "via vpn", out)
	expect("an address of another computer is refused", strings.Contains(cli("set", "proxy_host", "203.0.113.9"), "openinit:"))
	out = viaProxy(ip)
	expect("and the old one stays", out == "via vpn", out)
	must("set", "proxy_host", "127.0.0.1")
	must("mode", "tunnel")
	out = viaProxy("127.0.0.1")
	expect("the proxy closes with the mode", out != "via vpn", out)
	expect("the firewall is closed again", !rule())

	fmt.Println("== kill switch")
	run("taskkill", "/f", "/im", "openvpn.exe")
	expect("the loss is noticed", wait(func() bool { return status().Status != "connected" }, 10*time.Second), status().Status)
	checkNo("nothing leaks meanwhile", probe("plain", "tls", real))
	checkNo("not even when bound to the network card", probe("plain", "tls", real, ip))

	fmt.Println("== disconnect")
	must("disconnect")
	checkYes("the internet is back", probe("plain", "tls", real))
	checkYes("names resolve again", probe("plain", "tls", "one.one.one.one:443"))
	expect("no routes are left", ourRoutes() == "0", ourRoutes())
	_, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig\{0b9ff1a5-7f0c-4d0e-9d6a-0e11a1700053}`, registry.QUERY_VALUE)
	expect("no DNS rule is left", err != nil)

	fmt.Println("== window")
	window()

	fmt.Println("== crash")
	must("connect", "ci")
	run("taskkill", "/f", "/im", "openinitd.exe")
	time.Sleep(time.Second)
	expect("Windows restarts the service", wait(func() bool { return status().Status == "disconnected" }, 30*time.Second), cli("status"))
	expect("it cleans up what was left", ourRoutes() == "0", ourRoutes())
	checkYes("the internet works", probe("plain", "tls", real))

	v2ray(filepath.Dir(config), ip)
	finish()
}

func running(program string) bool {
	return strings.Contains(run("tasklist", "/fi", "imagename eq "+program), program)
}

// v2ray repeats what matters with V2Ray servers, where another program and
// another network adapter carry the tunnel.
func v2ray(dir, ip string) {
	fmt.Println("== V2Ray")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		expect("read "+name, err == nil, err)
		return strings.TrimSpace(string(b))
	}
	links := strings.Split(read("links.txt"), "\n")
	must("sub", "add", read("sub.url"), "--name", "servers")
	must("add", links[len(links)-2], "--name", "single")
	tested := cli("test", "servers")
	expect("all servers of the subscription answer", strings.Count(tested, " ms") == 3, tested)
	checkYes("testing them changes nothing", probe("plain", "tls", real))
	must("set", "vpn_dns", `["203.0.113.53"]`)
	must("connect", "servers")
	checkYes("the page opens through the VPN", probe("plain", "http", page))
	checkYes("UDP goes through the VPN", probe("plain", "udp", echo))
	checkNo("a foreign address does not bypass the VPN", probe("plain", "tls", real))
	checkNo("binding to the network card does not bypass it", probe("plain", "tls", real, ip))
	checkYes("names resolve through the VPN", probe("plain", "http", "page.test:80"))
	via := routeVia(foreign)
	expect("foreign addresses are routed to the VPN", via == "openinit-v2ray", via)
	via = routeVia(iranian)
	expect("Iranian addresses are routed directly", via != "openinit-v2ray" && via != "", via)
	must("domain", "direct", "add", "one.one.one.one")
	checkYes("a listed domain bypasses the VPN", probe("plain", "tls", "one.one.one.one:443"))
	must("domain", "direct", "remove", "one.one.one.one")

	must("use", "servers", "Shadowsocks")
	expect("another server while connected", wait(func() bool { s := status(); return s.Status == "connected" && s.Server == "Shadowsocks" }, 20*time.Second), status())
	checkYes("it works", probe("plain", "http", page))
	must("sub", "update")
	expect("still connected after an update", wait(func() bool { return status().Status == "connected" }, 20*time.Second), status())

	must("app", "direct", "add", probes["chosen"])
	checkYes("the chosen program bypasses the VPN", probe("chosen", "tls", real))
	checkNo("others stay in the VPN", probe("plain", "tls", real))
	must("split", "listed") // the program is on the other list as well since the test before
	must("app", "vpn", "add", probes["chosen"])
	checkYes("only chosen: it uses the VPN", probe("chosen", "http", page))
	checkYes("only chosen: others go directly", probe("plain", "tls", real))
	must("split", "all")
	must("app", "direct", "remove", probes["chosen"])

	must("mode", "proxy")
	checkYes("proxy mode: other programs go directly", probe("plain", "tls", real))
	out := run("curl.exe", "-s", "-m", "10", "-x", "socks5h://127.0.0.1:1080", "http://page.test/")
	expect("proxy mode: the proxy uses the VPN", out == "via vpn", out)
	must("mode", "tunnel")

	must("add-proxy", "socks5", strings.TrimPrefix(strings.TrimSuffix(read("sub.url"), ":8088/list"), "http://")+":2031", "--user", "ali", "--password", "p:w", "--name", "typed")
	must("connect", "typed")
	checkYes("a SOCKS server entered by hand works", probe("plain", "http", page))
	checkNo("nothing bypasses it", probe("plain", "tls", real))

	must("connect", "single")
	checkYes("a single server works", probe("plain", "http", page))
	run("taskkill", "/f", "/im", "mihomo.exe")
	expect("the loss is noticed", wait(func() bool { return status().Status == "blocked" }, 10*time.Second), status())
	checkNo("nothing leaks meanwhile", probe("plain", "tls", real))
	checkNo("not even when bound to the network card", probe("plain", "tls", real, ip))
	must("connect", "single")
	checkYes("it works again", probe("plain", "http", page))
	run("taskkill", "/f", "/im", "openinitd.exe")
	expect("the core ends with the service", wait(func() bool { return !running("mihomo.exe") }, 10*time.Second))
	expect("Windows restarts the service", wait(func() bool { return status().Status == "disconnected" }, 30*time.Second), cli("status"))
	must("connect", "single")
	must("disconnect")
	checkYes("the internet is back", probe("plain", "tls", "one.one.one.one:443"))
	expect("no routes are left", ourRoutes() == "0", ourRoutes())
	expect("the core is gone", !running("mihomo.exe"))
	// The OpenVPN side has to work after it, too: the adapter changes back.
	must("set", "vpn_dns", "[]")
	must("connect", "ci")
	checkYes("OpenVPN still works", probe("plain", "http", "page.test:80"))
	must("disconnect")
}

// finish reports the result and exits.
func finish() {
	if len(failed) > 0 {
		log := cli("logs")
		service, _ := os.ReadFile(filepath.Join(os.Getenv("ProgramData"), "openinit", "service.log"))
		text := fmt.Sprintf("%d checks failed\n%s\n--- log\n%s\n--- service\n%s", len(failed), strings.Join(failed, "\n"), tail(log, 60), tail(string(service), 15))
		fmt.Println(text)
		r := strings.NewReplacer("%", "%25", "\r", "", "\n", "%0A")
		fmt.Println("::error title=Windows end-to-end::" + r.Replace(text))
		os.Exit(1)
	}
	fmt.Println("all checks passed")
}

func tail(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(l[max(0, len(l)-n):], "\n")
}

// window drives the real window through WebView2's debugging port.
func window() {
	c := exec.Command(filepath.Join(dir, "openinit-gui.exe"))
	// WebView2 ignores its environment variable in elevated programs; the policy works.
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, `SOFTWARE\Policies\Microsoft\Edge\WebView2\AdditionalBrowserArguments`, registry.SET_VALUE)
	if err == nil {
		err = k.SetStringValue("openinit-gui.exe", "--remote-debugging-port=9222 --remote-allow-origins=*")
		defer k.DeleteValue("openinit-gui.exe")
	}
	expect("the debugging port can be set", err == nil, err)
	if err := c.Start(); err != nil {
		expect("the window starts", false, err)
		return
	}
	defer c.Process.Kill()
	gone := make(chan error, 1)
	go func() { gone <- c.Wait() }()
	var ws *websocket.Conn
	ok := wait(func() bool {
		res, err := http.Get("http://127.0.0.1:9222/json")
		if err != nil {
			return false
		}
		defer res.Body.Close()
		var l []struct{ Type, WebSocketDebuggerUrl string }
		body, _ := io.ReadAll(res.Body)
		json.Unmarshal(body, &l)
		i := slices.IndexFunc(l, func(t struct{ Type, WebSocketDebuggerUrl string }) bool { return t.Type == "page" })
		if i < 0 {
			return false
		}
		ws, err = websocket.Dial(l[i].WebSocketDebuggerUrl, "", "http://127.0.0.1")
		return err == nil
	}, 40*time.Second)
	why := ""
	if !ok {
		select {
		case err := <-gone:
			why = fmt.Sprintln("it exited:", err)
		default:
		}
		why += ps(`Get-Process openinit-gui, msedgewebview2 -ErrorAction SilentlyContinue | Format-Table Id, SessionId, ProcessName, MainWindowTitle | Out-String
Get-CimInstance Win32_Process -Filter "Name='msedgewebview2.exe'" | Select-Object -First 1 -ExpandProperty CommandLine
Get-ItemProperty 'HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}' -ErrorAction SilentlyContinue | Select-Object -ExpandProperty pv
Get-NetTCPConnection -LocalPort 9222 -ErrorAction SilentlyContinue | Out-String`)
	}
	expect("the window opens", ok, why)
	if !ok {
		return
	}
	id := 0
	eval := func(js string) string {
		id++
		websocket.JSON.Send(ws, map[string]any{"id": id, "method": "Runtime.evaluate",
			"params": map[string]any{"expression": js, "awaitPromise": true, "returnByValue": true}})
		for {
			var m struct {
				ID     int
				Result struct{ Result struct{ Value any } }
			}
			ws.SetReadDeadline(time.Now().Add(20 * time.Second))
			if err := websocket.JSON.Receive(ws, &m); err != nil {
				return err.Error()
			}
			if m.ID == id {
				return fmt.Sprint(m.Result.Result.Value)
			}
		}
	}
	text := func() string { return eval("document.body.innerText") }
	expect("it shows the config", wait(func() bool { return strings.Contains(text(), "Disconnected") && eval("profiles.length") == "1" }, 20*time.Second), text())
	eval("document.querySelector('.power').click()")
	expect("its button connects", wait(func() bool { return status().Status == "connected" && strings.Contains(text(), "Connected") }, 30*time.Second), text(), "\n", tail(cli("logs"), 12))
	checkYes("the VPN works", probe("plain", "http", page))
	eval("document.querySelectorAll('nav button')[1].click()")
	expect("the routing page opens", strings.Contains(text(), "Iranian sites"), text())
	apps := eval("rpc('runningApps').then(l => l.length)")
	expect("running programs are listed", apps != "0" && len(apps) < 4, apps)
	qr := eval("rpc('qr', 'net', 'password').then(s => s.slice(0, 22))")
	expect("a QR code is drawn", qr == "data:image/png;base64,", qr)
	eval("rpc('Disconnect')")
	expect("and disconnects", wait(func() bool { return status().Status == "disconnected" }, 15*time.Second))
	hidden := func() bool {
		class, _ := windows.UTF16PtrFromString("webview")
		name, _ := windows.UTF16PtrFromString("openinit")
		h, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(name)))
		visible, _, _ := user32.NewProc("IsWindowVisible").Call(h)
		iconic, _, _ := user32.NewProc("IsIconic").Call(h)
		return h != 0 && (visible == 0 || iconic != 0)
	}
	defer func() {
		ps("(Get-Process openinit-gui).CloseMainWindow()")
		expect("the close button hides the window", wait(hidden, 5*time.Second))
		expect("the program keeps running", eval("1 + 1") == "2")
		run(filepath.Join(dir, "openinit-gui.exe"))
		expect("starting it again brings the window back", wait(func() bool { return !hidden() }, 10*time.Second))
		eval("rpc('exit')")
		select {
		case <-gone:
			expect("its own exit button ends it", true)
		case <-time.After(10 * time.Second):
			expect("its own exit button ends it", false)
		}
	}()
	if shot := os.Getenv("SHOT"); shot != "" {
		ps(`Add-Type -AssemblyName System.Windows.Forms, System.Drawing; $b = [Windows.Forms.Screen]::PrimaryScreen.Bounds; $i = New-Object Drawing.Bitmap $b.Width, $b.Height; [Drawing.Graphics]::FromImage($i).CopyFromScreen(0, 0, 0, 0, $i.Size); $i.Save('` + shot + `')`)
	}
}
