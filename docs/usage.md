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
openinit sub add URL [--name NAME]    add a subscription
openinit sub update [NAME]            download its servers again; without a name: all subscriptions
openinit servers [NAME]               list the servers of a subscription
openinit test [NAME]                  measure how fast each server answers
openinit use [NAME] SERVER|auto       choose a server, or always the fastest
```

**Links** start with `vless://`, `vmess://`, `trojan://`, `ss://`, `ssr://`, `hysteria2://`, `tuic://` or `anytls://`. Put them in quotes, because they contain characters that the shell reads. Each link becomes a config of its own.

**Subscriptions** can be a list of links, plain or in base64, or a Clash file. The one you are connected to is updated in the background, as often as the provider asks for or once a day, through the VPN if possible. If you chose a server that disappears from the list, the fastest one takes over. With *the fastest*, openinit keeps comparing the servers and moves to a clearly better one.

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

### Which rule wins

1. An app on the *direct* list always goes directly.
2. Your domain rules. If two match, the more specific one wins.
3. Iranian sites: `.ir`, some well-known domains, and all address ranges registered in Iran.
4. Everything else follows `split`.

Your local network (router, printer) is always direct. New rules apply to new connections; reload pages that were already open.

## Proxy mode

```bash
openinit mode proxy     # and back: openinit mode tunnel
```

The system's routing stays as it is. Programs use the VPN if you point them at `127.0.0.1:1080`, which speaks SOCKS5 (with UDP) and HTTP. The country and domain rules still apply inside the proxy. App rules do not.

The window can also set the system proxy for you: GNOME's on Linux, the Windows one on Windows. It is restored when the VPN stops. On Windows the command is `openinit system-proxy on|off`.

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
| `proxy_port` | `1080` | port of proxy mode |
| `vpn_dns` | `[]` | name servers for VPN traffic; empty means those of the VPN, or 1.1.1.1 and 8.8.8.8 for V2Ray servers |
| `direct_dns` | `[]` | name servers for direct traffic; empty means those of your network |

Lists are JSON: `openinit set vpn_dns '["9.9.9.9"]'`.

## Troubleshooting

**It does not connect.** `openinit logs` usually names the reason. *TLS key negotiation failed* means that the server did not answer: wrong address, server down, or blocked.

**A V2Ray server does not connect.** `openinit test` shows whether the server answers at all. If other apps reach it and openinit does not, check the clock of this computer: some kinds of servers refuse a wrong time. Servers with XHTTP need Xray 25 or newer.

**"The VPN stopped", and nothing loads.** That is the kill switch. Press the button, or run `openinit disconnect`, to go back to the normal internet.

**An Iranian site still sees a foreign address.** Run `openinit update-lists`, add the site with `openinit domain direct add`, and turn off "Secure DNS" in the browser.

**An app rule does nothing.** Restart the app: running connections are not moved. Some apps do their work in a second program; use `dir:` on Windows, or add that program too.

**The service is not running.** Linux: `sudo systemctl status openinitd`. Windows: start *openinit* in *Services*; its log is `C:\ProgramData\openinit\service.log`.

When you report a bug, include `openinit version` and the log, and remove your server's address from it.
