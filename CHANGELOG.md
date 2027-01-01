# Changelog

Versions follow [Semantic Versioning](https://semver.org).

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
