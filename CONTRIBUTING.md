# Contributing

Thank you for helping. For anything larger than a fix, open an issue first so we can agree on the approach.

## Building

You need the Go version named in `go.mod`.

**Linux package** (needs `dpkg-deb`):

```bash
packaging/build-deb.sh          # dist/openinit_VERSION_ARCH.deb
```

`packaging/fetch.sh` downloads the V2Ray core once, checks its hash and keeps it in `dist/cache`.

At run time it needs `openvpn`, `nftables`, `iproute2`, polkit, and for the window Python 3.10+, PyGObject with Cairo, GTK 4.12+ and libadwaita 1.7+. On distributions without `.deb`, the `put` lines of that script show where each file goes.

**Windows installer** (on Windows, needs [Inno Setup 6](https://jrsoftware.org/isinfo.php)):

```powershell
packaging\windows\build.ps1 -Version 0.0.1
```

## Testing

```bash
go test ./...                   # unit tests
GOOS=windows go vet -unsafeptr=false ./...
test/run.sh                     # everything end to end, on Linux
test/run.sh tunnel apps         # selected scenarios
SHOTS=/tmp/shots test/run.sh gui v2ray-gui
```

`test/run.sh` builds a small internet with real OpenVPN and [Xray](https://github.com/XTLS/Xray-core) servers inside network namespaces. It needs no root and does not touch your network. Besides the tools above it uses `openssl`, `curl` and `dnsmasq`. `DEBUG=1` prints the logs.

`test/windows/run.ps1` does the same on Windows, with the server in WSL 2. It installs openinit and changes the network, so run it on a throw-away machine, or let CI do it.

**The Windows window without Windows:** `go run ./test/webui` serves it with a pretend service at <http://127.0.0.1:8099>.

## Code

- Run `gofmt`. Comments say why, not what.
- A change in behaviour comes with a test that fails without it.
- Put system-specific code in `_linux.go` and `_windows.go` files behind a shared interface. `internal/core` should not need to know the system.
- Read [docs/architecture.md](docs/architecture.md) before changing `netcfg`, `apps` or `dnsfwd`. Mistakes there leak traffic.
- New config options go on the allow-list in `internal/ovpn/config.go` only if they cannot run programs, read files or write files.

## Translations

Both windows share `gui/openinit_gui/fa.json`, which maps the English text to Persian. `python3 test/translations.py` finds gaps. For a new language, open an issue; it needs small changes in `i18n.py` and `app.js`.

## Releasing

1. Add a section `## X.Y.Z` to `CHANGELOG.md`.
2. Tag the commit `vX.Y.Z` and push the tag.

CI builds and tests both systems and publishes the release only if everything passes.
