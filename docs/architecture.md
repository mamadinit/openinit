# Architecture

```mermaid
flowchart LR
  gtk["gui/<br>GTK window (Linux)"] --> bus
  win["cmd/openinit-gui<br>WebView2 window (Windows)"] --> bus
  cli["cmd/openinit<br>command line"] --> bus
  bus["D-Bus / named pipe"] --> core
  subgraph service["openinitd, the privileged service"]
    core["core<br>state machine, settings"] --> ovpn["ovpn<br>config filter, process"]
    core --> netcfg["netcfg<br>routes, firewall, DNS setup"]
    core --> dns["dnsfwd<br>DNS forwarder"]
    core --> proxy["proxy<br>SOCKS5 and HTTP"]
    core --> apps["apps<br>app rules"]
    core --> hotspot
    policy["policy<br>direct or VPN?"] --- dns
    policy --- proxy
  end
  ovpn --> bin["openvpn"]
  core --> v2ray["v2ray<br>links, subscriptions, process"]
  v2ray --> mihomo["mihomo"]
```

The packages under `internal/` have the same interface on both systems; files ending in `_linux.go` and `_windows.go` hold what differs.

## Principles

- **The VPN program only provides the tunnel.** This is why every feature works with every kind of server. openvpn runs with `--route-noexec` and never changes routes or DNS; the service reads what the server pushed and decides. mihomo runs with one rule, "everything to the chosen server", and without its own routing and DNS handling.
- **Describe, then converge.** `core` computes a complete `netcfg.Plan` and `netcfg` makes the system match it. Every change of a setting takes the same path as connecting.
- **Never edit what belongs to the system.** All state lives in objects of our own, so removing them restores the machine. After a crash the service cleans up when it starts.
- **Fail closed.** Block rules are installed before traffic is redirected and are removed last.
- **Connected means working.** A V2Ray server counts as connected when a test page was reached through it, and is checked again every 25 seconds.
- **Configs are not trusted.** `ovpn.ParseConfig` keeps an allow-list of options, because the service that runs openvpn is privileged. Clients read key files with the user's own rights and send them inline. `v2ray.Parse` takes only servers from a Clash file, and drops options that would lead around the VPN.

## How a rule becomes routing

Address rules go straight into the routing setup. Domain rules need DNS: all lookups go to `dnsfwd`, which asks the VPN's resolver or the local one depending on the domain, and registers each address in the answer with `netcfg` *before* the program receives it.

### Linux

| Task | Mechanism |
|---|---|
| Steering | nftables table `inet openinit` marks packets; `ip rule` sends marked packets to table 51880 |
| Apps | one cgroup v2 per matched process tree, matched in nftables |
| DNS | systemd-resolved is pointed at the forwarder; a redirect in nftables covers everything else |
| Leak guard | a postrouting chain drops VPN traffic that is about to leave through another interface |
| Our own sockets | carry a mark that exempts them, so nothing loops |
| Hotspot | an access point through NetworkManager |
| Access control | polkit action `org.openinit.control`; active local users are allowed |

### Windows

| Task | Mechanism |
|---|---|
| Steering | two /1 routes into the tunnel, more specific ones for exemptions |
| Apps | WinDivert reflects TCP connections of matched programs to a local listener that dials out on the other interface; UDP is relayed the same way |
| DNS | a name resolution policy (NRPT) for all names points at the forwarder on 127.77.0.53 |
| Leak guard | a dynamic Windows Filtering Platform session blocks new connections outside the tunnel, except to exempt addresses. Windows removes it if the service dies |
| Proxy for other devices | the proxy checks that a remote client does not reach for this computer's own addresses; a firewall rule lets in private addresses only |
| Our own sockets | are bound to an interface with `IP_UNICAST_IF` |
| Hotspot | Mobile Hotspot, with Internet Connection Sharing pointed at the tunnel |
| Access control | named pipe below `ProtectedPrefix\Administrators`; users at the machine are allowed, the network is not |

## V2Ray servers

`internal/v2ray` writes a configuration for mihomo, runs it as a child process and controls it through its HTTP interface: a socket in a private directory on Linux, a local port with a random secret on Windows. It reports to `core` with the same events as `ovpn`. mihomo is GPL software, so it stays a separate program and none of its packages are imported.

- mihomo creates the tunnel device: `openinit0` on Linux, `openinit-v2ray` on Windows. Its own connections carry our mark on Linux and are bound to the physical adapter on Windows.
- It resolves server names through a second instance of `dnsfwd` that never uses the VPN.
- Testing servers and checking new links happens in short-lived instances without a tunnel, so it works at any time.
- Every Reality server is loaded twice, with and without the post-quantum key exchange. New Xray versions insist on it, old ones fail with it, and links do not say which one it is. The variant that answers is used.
- DNS queries through the tunnel are repeated over TCP after 0.7 seconds, because many servers do not carry UDP.

## Interface of the service

Methods are the same on D-Bus (`org.openinit.Daemon`) and on the pipe (one JSON object per line). Structures travel as JSON strings. `internal/bus` and `internal/pipe` list all methods. A `Changed` signal, or the `Wait` call on Windows, tells clients to read the state again; it carries no data.

Errors have a stable code such as `auth_failed` or `proxy_port`, which the windows translate.

## Limits of the kill switch

It covers the loss of the VPN. On Linux the rules also survive a crash of the service until systemd restarts it. On Windows they end with the service process, so there is a gap of about two seconds until Windows restarts it, and the service then starts disconnected.
