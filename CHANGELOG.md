# Changelog

Versions follow [Semantic Versioning](https://semver.org).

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
