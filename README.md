<div align="center">
  <img src="data/org.openinit.App.svg" width="96" alt="">
  <h1>openinit</h1>
  <p><b>An OpenVPN and V2Ray client for Linux and Windows that lets you decide what uses the VPN.</b></p>
  <p>
    <a href="https://github.com/mamadinit/openinit/actions/workflows/ci.yml"><img src="https://github.com/mamadinit/openinit/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
    <a href="https://github.com/mamadinit/openinit/releases/latest"><img src="https://img.shields.io/github/v/release/mamadinit/openinit" alt="Latest release"></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT license"></a>
  </p>
  <p>English · <a href="README.fa.md">فارسی</a></p>
</div>

Give openinit an `.ovpn` file, a V2Ray link or a subscription, and press one button. Then choose which apps, sites and countries go through the VPN and which do not. It was made with Iran in mind: Iranian sites, many of which refuse foreign visitors, open directly while everything else uses the VPN.

![The Linux app: home, routing, hotspot and settings](docs/images/linux.png)

## Features

- **OpenVPN and V2Ray.** `.ovpn` files, single links (VLESS with Reality, VMess, Trojan, Shadowsocks, Hysteria2, TUIC and more) and subscriptions that update themselves. Everything below works the same for all of them.
- **HTTP and SOCKS5 servers** entered by hand: address, port, username and password.
- **Subscriptions done properly**: pick a server or let openinit use the fastest one, test them all at once, see the traffic you have used and the traffic and days you have left.
- **Split tunneling** by app, by domain and by country. Exempt a few apps, or send only a few through the VPN. Add entries one by one or paste a whole list.
- **Iranian sites, direct or not**, with one switch. Covers `.ir`, well-known domains and every address range registered in Iran.
- **Tunnel mode** for the whole system, or **proxy mode**: a local SOCKS5 and HTTP port that leaves the system's routing alone. Or **both at once**. The proxy can also serve other devices in your network.
- **Hotspot** that shares the VPN over Wi-Fi, with a QR code for phones.
- **Kill switch and leak protection** for IPv4, IPv6 and DNS.
- **A window and a command line** that do the same things. The window speaks English and Persian.

![Adding configs, choosing a server and the list of configs](docs/images/v2ray.png)

|  | Linux | Windows |
|---|---|---|
| Tunnel, proxy, domain and country rules, kill switch | ✅ | ✅ |
| OpenVPN, V2Ray links, subscriptions | ✅ | ✅ |
| Rules for single apps | ✅ | ✅ through the WinDivert driver |
| Hotspot | ✅ | 🧪 experimental |
| Overall | stable | beta |

## Install

Get the latest files from the [releases page](https://github.com/mamadinit/openinit/releases/latest). `SHA256SUMS` lets you check them.

### Linux

For Debian 13, Ubuntu 25.04 and newer (amd64):

```bash
sudo apt install ./openinit_*_amd64.deb
```

Open **openinit** from the app menu. On other distributions, [build from source](CONTRIBUTING.md#building).

### Windows

For Windows 10 (1809) and 11, 64-bit. Run `openinit-*-windows-x64-setup.exe`. It also installs the official OpenVPN package if you do not have it.

The installer is not code-signed, so SmartScreen warns about an unknown publisher; choose **More info → Run anyway**. Some antivirus programs also flag WinDivert, the driver behind app rules. [docs/windows.md](docs/windows.md) explains what is installed and why.

## Use

1. Press **+** and add a subscription, a server link or an `.ovpn` file.
2. Press the power button.
3. Open **Routing** to choose what uses the VPN.

Or from a terminal:

```bash
openinit import my.ovpn
openinit sub add https://example.com/my-subscription
openinit add "vless://..."
openinit connect
openinit iran direct                    # Iranian sites bypass the VPN
openinit app direct add firefox         # so does Firefox
openinit domain vpn add example.com     # this site always uses the VPN
openinit mode proxy                     # only a local SOCKS5/HTTP port; "both" for tunnel and port
openinit status
```

The window's close button only hides it: next to the clock on Windows, minimized on Linux. To close it completely, use **Settings → Exit openinit**.

The [user guide](docs/usage.md) covers every command, how rules are ranked, and what to do when something does not work.

## Good to know

- **Encrypted DNS in the browser** hides site names from openinit. Domain rules then have no effect and only address rules remain. Turn off "Secure DNS" in the browser if you rely on them.
- **Sites behind a shared CDN** share addresses. Exempting one may exempt others on the same address.
- openinit is a client. You need a server, or a provider that gives you `.ovpn` files, links or a subscription. TAP (`dev tap`) configs are not supported.
- **Links and subscription addresses contain your key.** Share them like a password: not at all. openinit does not show them again after you added them.
- V2Ray servers carry TCP and UDP, so `ping` does not work through them, and UDP only works if the server allows it. Full Xray JSON configs are not supported, only links, subscriptions and the servers of Clash files.
- Options that run programs (`up`, `plugin` and so on) are removed from configs on purpose.

## How it works

A small privileged service runs `openvpn`, or [mihomo](https://github.com/MetaCubeX/mihomo) for V2Ray servers, and steers traffic; the window and the command line only talk to it. On Linux it uses packet marks, policy routing and nftables, on Windows routes, the Windows Filtering Platform and name resolution policies. Everything it adds is its own and is removed on disconnect. [docs/architecture.md](docs/architecture.md) has the details.

## Contributing

Bug reports, translations and code are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) shows how to build and test; the full Linux test suite runs without root and without touching your network. Please report security problems [privately](SECURITY.md).

## Contact the developer

Developed by **mamadinit**.

- Telegram: [@mamadinit](https://t.me/mamadinit)
- Project: [github.com/mamadinit/openinit](https://github.com/mamadinit/openinit)

## License

[MIT](LICENSE). Bundled and linked software is listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). Both packages include the unmodified mihomo program, which is GPLv3 and runs as a separate process. openinit is not affiliated with OpenVPN Inc., Project V or MetaCubeX.
