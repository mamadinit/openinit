# User guide

The window and the `openinit` command control the same service, so you can mix them freely.

- [Connecting](#connecting)
- [V2Ray servers and subscriptions](#v2ray-servers-and-subscriptions)
- [Choosing what uses the VPN](#choosing-what-uses-the-vpn)
- [Proxy mode](#proxy-mode)
- [Hotspot](#hotspot)
- [Settings](#settings)
- [Troubleshooting](#troubleshooting)

## Connecting

```text
openinit import FILE [--name NAME]    add an .ovpn file, a Clash file or a file with links
openinit list                         show all configs
openinit rename CONFIG NAME
openinit remove CONFIG
openinit connect [CONFIG]             without a name: the last one
openinit disconnect
openinit status [--json]
openinit logs [-f]
```

A config can be named by any unambiguous part of its name. Keys and certificates in separate files are read at import and stored with the config, so you can delete the originals. If the server asks for a login, the window shows a dialog and the command line asks in the terminal.

Options that could run programs or change files are dropped at import, with a note.

## V2Ray servers and subscriptions

Single servers and subscriptions are separate things, in the window and here.

```text
openinit add LINK... [--name NAME]    add single servers; "-" reads the links from standard input
openinit add-proxy socks5|http|https HOST:PORT [--user USER] [--password PASS] [--name NAME]
openinit sub add URL [--name NAME]    add a subscription
openinit sub update [NAME]            download its servers again; without a name: all subscriptions
openinit servers [NAME]               list the servers of a subscription
openinit test [NAME]                  measure how fast each server answers
openinit use [NAME] SERVER|auto       choose a server, or always the fastest
```

**Links** start with `vless://`, `vmess://`, `trojan://`, `ss://`, `ssr://`, `hysteria2://`, `tuic://` or `anytls://`. Put them in quotes, because they contain characters that the shell reads. Each link becomes a config of its own.

**HTTP and SOCKS5 servers** have no link, so you enter their details: in the window with *+ → HTTP or SOCKS server*, or with `add-proxy`. `https` means an HTTP proxy that is reached through TLS. They can be edited later, while they are not in use. Plain HTTP and SOCKS5 do not encrypt anything themselves, so whoever sits between you and the server sees what an ordinary connection would show.

**Subscriptions** can be a list of links, plain or in base64, or a Clash file. openinit keeps all of them up to date by itself, connected or not: it looks for changes every hour, every 20 minutes for the one you are connected to, and every 5 minutes while none of its servers answers. It asks through the VPN if it is up, and directly otherwise. Connections that are open stay open as long as their server is still on the list. If the new list has other kinds of servers than before, for example the first Reality server, a running connection keeps the old list until you connect again. If you chose a server that disappears from the list, the fastest one takes over. With *the fastest*, openinit keeps comparing the servers and moves to a clearly better one.

The **traffic you have used** is shown with each subscription, together with what is left and when it ends, if the provider reports it. It is read again whenever openinit looks for changes.

Only the servers of a Clash file are used. Its rules are ignored, because openinit's own rules decide what uses the VPN.

*Connected* means that a test page was really reached through the server, not only that the server answered. If it stops answering, traffic that should use the VPN waits until it is back or another server was found.

Switching the server while connected closes running connections, which programs open again by themselves. `servers` and `test` work while you are connected, too; tests go around the VPN and show the speed of your line to each server.

## Choosing what uses the VPN

First pick the general direction:

```text
openinit split all       everything uses the VPN, with exceptions (default)
openinit split listed    nothing uses the VPN, except what you list
```

Then add rules:

```text
openinit iran direct|vpn
openinit app direct|vpn add|remove APP
openinit app list
openinit domain direct|vpn add|remove DOMAIN
openinit domain list
openinit app|domain direct|vpn add-list FILE     add many at once; "-" reads from standard input
openinit app|domain direct|vpn set-list FILE     the same, but replace the list
openinit update-lists                 download fresh Iranian address ranges
```

`app direct` counts while `split` is `all`, `app vpn` while it is `listed`.

An **app** is written as:

| | |
|---|---|
| `firefox` | a command, or on Windows the name of an installed or running program |
| `/opt/app/bin/app`, `C:\App\app.exe` | one program file |
| `snap:NAME`, `flatpak:ID` | Linux packages |
| `dir:C:\Games\Thing`, `name:app.exe` | Windows: every program in a folder, or with that name |

A **domain** includes its subdomains.

A **list** has one entry per line; lines that start with `#` are ignored. Domains may also be separated by commas or spaces. In an app list, a plain name such as `chrome.exe` or `firefox` matches every program with that file name, whether it is installed yet or not. In the window, the list button next to each heading opens the same as text. If an entry is not valid, it is named and nothing is changed.

### Which rule wins

1. An app on the *direct* list always goes directly.
2. Your domain rules. If two match, the more specific one wins.
3. Iranian sites: `.ir`, some well-known domains, and all address ranges registered in Iran.
4. Everything else follows `split`.

Your local network (router, printer) is always direct. New rules apply to new connections; reload pages that were already open.

## Proxy mode

```bash
openinit mode proxy     # only the proxy
openinit mode both      # the tunnel for the whole system, and the proxy next to it
openinit mode tunnel    # only the tunnel
```

The system's routing stays as it is. Programs use the VPN if you point them at `127.0.0.1:1080`, which speaks SOCKS5 (with UDP) and HTTP. The country and domain rules still apply inside the proxy. App rules do not.

With `both`, the whole system uses the tunnel with all its rules, and the proxy port is open as well. That is useful for other devices, or with `split listed`: only what you list and what uses the proxy goes through the VPN.

### Other devices

The proxy listens on `127.0.0.1`, which only this computer can reach. Another host opens it to others:

```bash
openinit set proxy_host 0.0.0.0         # every network this computer is in
openinit set proxy_host 192.168.1.5     # only the one with this address of the computer
```

The address to enter on the other device is shown on the home page and in `openinit status`. **The proxy has no password**, so everyone in that network can use your VPN. Do not do this in a public network. Other devices cannot reach programs on this computer through it. On Windows, openinit allows it in the Windows firewall for private addresses only; on Linux, open the port yourself if you use a firewall.

### System proxy

In proxy mode the window can also set the system proxy for you: GNOME's on Linux, the Windows one on Windows. It is restored when the VPN stops. On Windows the command is `openinit system-proxy on|off`.

## Hotspot

```text
openinit hotspot on [--ssid NAME] [--password PASS] [--band 2.4|5]
openinit hotspot off
openinit hotspot status
```

Without options the saved name and password are used. *Connected devices use the VPN* can be turned off to share the normal connection.

- **Linux** needs NetworkManager and a Wi-Fi card with access point support. If the same card is also your internet connection, the hotspot has to use its channel; some cards refuse that on 5 GHz.
- **Windows** uses its built-in Mobile Hotspot. This is experimental: it has not been tested on many machines. While it shares the VPN, Iranian sites use the VPN too, and tunnel mode with `split all` is required.

## Settings

`openinit settings` prints everything as JSON and `openinit set KEY VALUE` changes one value.

| Key | Default | Meaning |
|---|---|---|
| `kill_switch` | `true` | if the VPN ends unexpectedly, keep traffic that should use it blocked |
| `auto_connect` | `false` | use the last config when the computer starts |
| `mode` | `tunnel` | `tunnel`, `proxy` or `both` |
| `proxy_host` | `127.0.0.1` | the address of this computer where the proxy listens; `0.0.0.0` for all |
| `proxy_port` | `1080` | port of the proxy |
| `vpn_dns` | `[]` | name servers for VPN traffic; empty means those of the VPN, or 1.1.1.1 and 8.8.8.8 for V2Ray servers |
| `direct_dns` | `[]` | name servers for direct traffic; empty means those of your network |

Lists are JSON: `openinit set vpn_dns '["9.9.9.9"]'`.

### Closing the window

The close button does not end openinit. On Windows the window moves to an icon next to the clock, which also has *Connect*, *Disconnect* and *Exit* in its menu. On Linux it is minimized. *Settings → Exit openinit* closes it completely and asks whether the VPN should stay on.

## Troubleshooting

**It does not connect.** `openinit logs` usually names the reason. *TLS key negotiation failed* means that the server did not answer: wrong address, server down, or blocked.

**A V2Ray server does not connect.** `openinit test` shows whether the server answers at all. If other apps reach it and openinit does not, check the clock of this computer: some kinds of servers refuse a wrong time. Servers with XHTTP need Xray 25 or newer.

**"The VPN stopped", and nothing loads.** That is the kill switch. Press the button, or run `openinit disconnect`, to go back to the normal internet.

**An Iranian site still sees a foreign address.** Run `openinit update-lists`, add the site with `openinit domain direct add`, and turn off "Secure DNS" in the browser.

**An app rule does nothing.** Restart the app: running connections are not moved. Some apps do their work in a second program; use `dir:` on Windows, or add that program too.

**The service is not running.** Linux: `sudo systemctl status openinitd`. Windows: start *openinit* in *Services*; its log is `C:\ProgramData\openinit\service.log`.

When you report a bug, include `openinit version` and the log, and remove your server's address from it.
