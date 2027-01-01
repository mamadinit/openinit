# Changelog

Versions follow [Semantic Versioning](https://semver.org).

## 1.4.0

### Changed

- **Subscriptions update themselves**, all of them and also while you are not connected. Before, this was only so for the one you were connected to, mostly once a day. The server list shows when openinit last checked.
- An update no longer interrupts running connections, unless their server is gone from the list.

### Fixed

- V2Ray: if an update gave a server a new address but the same name, *the fastest* kept using the old address.

## 1.3.0

### Added

- **Tunnel and proxy at the same time**: the new mode *Both* sends the whole system through the VPN and opens the SOCKS5/HTTP port as well.
- **Proxy host**: the proxy can listen on `0.0.0.0` or any address of the computer, so that other devices can use it. The window shows the address to enter there. The proxy has no password, so only do this in a network you trust.
- **HTTP and SOCKS5 servers** can be entered by hand, with username, password and TLS, and edited later.
- **Used traffic** of subscriptions, with a bar, on the home page, in the settings and in the server list. Also for plans without a limit. It depends on the provider reporting it.
- **Lists for split tunneling**: paste or edit many process names or sites at once.
- **Icon next to the clock** on Windows, with *Connect*, *Disconnect* and *Exit*.
- **Contact the developer**, in the settings.
- New commands: `openinit mode both`, `add-proxy`, and `add-list` and `set-list` for apps and domains.

### Changed

- The window's close button hides the window on Windows and minimizes it on Linux. To close openinit, use *Settings → Exit openinit*.

### Fixed

- OpenVPN: a connection could rarely stay at "Connecting…" until it was cancelled, because openvpn dropped its first message. The fix in 1.2.0 did not cover this.
- Linux: the package now asks for `python3-gi-cairo`. Without it the ring around the button and the traffic graph stayed empty.

### Security

- A device that uses the proxy over the network cannot reach programs that only listen on this computer.

## 1.2.0

V2Ray servers, next to OpenVPN and with all the same options.

### Added

- **Single servers**: paste `vless://`, `vmess://`, `trojan://`, `ss://`, `ssr://`, `hysteria2://`, `tuic://` or `anytls://` links, one or many at once. VLESS works with Reality, Vision, XHTTP, WebSocket, HTTPUpgrade and gRPC.
- **Subscriptions**: kept up to date by themselves, with a server picker, a speed test for all servers, the fastest server chosen automatically, and the remaining traffic and days.
- Clash files can be imported. Only their servers are used.
- Split tunneling by app, domain and country, proxy mode, the kill switch, leak protection and the hotspot work with all of them, on Linux and Windows.
- New commands: `openinit add`, `sub`, `servers`, `test` and `use`.

### Changed

- Settings list subscriptions, single servers and OpenVPN configs separately.
- DNS queries through the VPN fall back to TCP if UDP gets no answer.

### Fixed

- Windows: a connection could stay at "Connecting…" if OpenVPN overlooked a command.
- Windows: servers and subscriptions in a private network behind a second adapter are reached.

### Good to know

- The packages are larger, because they include [mihomo](https://github.com/MetaCubeX/mihomo) 1.19.36, the program that connects to V2Ray servers. It is GPLv3, unmodified, and runs as a separate process.
- Tested against Xray 26.12, 25.3 and 24.12. XHTTP does not work with servers as old as 24.12. Hysteria2, TUIC, AnyTLS and SSR are handled by mihomo and have no test of their own here.
- Full Xray JSON configs are not supported.
- The Windows installer is still not code-signed, so SmartScreen shows a warning.

## 1.1.0

The first public release.

### Added

- **Windows version** (beta): service, command line, window and installer. It has tunnel and proxy mode, rules for apps, domains and Iranian sites, the kill switch and leak protection. The hotspot is experimental on Windows.
- **English interface** next to Persian. The language follows the system and can be changed in Settings.
- `openinit version`.

### Changed

- App rules that cannot be applied now report an error of their own.

### Before you install

- The Windows installer is not code-signed, so SmartScreen shows a warning. Check the file against `SHA256SUMS`.
- The Windows version is tested automatically on Windows Server 2025. The hotspot and VPN servers with IPv6 are not tested on Windows yet.
- The Linux package needs libadwaita 1.7: Debian 13, Ubuntu 25.04 or newer.

## 1.0.0

Internal release for Linux: tunnel and proxy mode, split tunneling by app, domain and country, hotspot, kill switch, GTK window and command line.
