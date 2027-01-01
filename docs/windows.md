# openinit on Windows

The Windows version is a **beta**. Every change is tested on Windows Server 2025 against real OpenVPN and Xray servers: tunnel, rules, proxy, kill switch, crash recovery, the window, install and uninstall. Not covered by that test: the hotspot, which needs Wi-Fi hardware, VPN servers with IPv6, and desktop editions of Windows 10 and 11. [Reports](https://github.com/mamadinit/openinit/issues) about those are especially welcome.

![The Windows app: home, routing and settings](images/windows.png)

## What the installer puts on your computer

| | |
|---|---|
| `C:\Program Files\openinit` | the programs, added to `PATH` |
| Service **openinit** (`openinitd`) | runs `openvpn` or `mihomo` and sets up the network |
| [OpenVPN](https://openvpn.net/community/) 2.7 | the official package, only if it or its TAP driver is missing |
| Network adapter **openinit** | a TAP adapter of its own |
| [mihomo](https://github.com/MetaCubeX/mihomo) 1.19.36 | connects to V2Ray servers. Its adapter **openinit-v2ray** exists only while connected |
| [WinDivert](https://reqrypt.org/windivert.html) 2.2.2 | loaded only while a rule for an app is active |
| Firewall rule **openinit proxy** | only while the proxy is open to other devices; allows private addresses |
| `C:\ProgramData\openinit` | your configs and settings, readable by administrators only |

The window needs the Microsoft Edge WebView2 Runtime. Windows 11 has it and so do most Windows 10 machines; if not, [get it from Microsoft](https://aka.ms/webview2).

## Warnings you may see

**SmartScreen: unknown publisher.** The installer has no code-signing certificate. Compare its hash with `SHA256SUMS` from the release:

```powershell
Get-FileHash .\openinit-*-setup.exe
```

**Antivirus and mihomo.** Some scanners distrust every proxy program. The file is the unmodified one from the mihomo project; `packaging/windows/build.ps1` has its address and hash.

**Antivirus and WinDivert.** Windows cannot route single programs by itself, so openinit uses WinDivert to redirect their packets. The driver is open source and signed, but malware has used it too, so some scanners report it as a "hacktool", and some games' anti-cheat systems refuse to run next to it. Without app rules it is never loaded.

## The icon next to the clock

The window's close button hides it there; the VPN and the window keep running. Click the icon to open the window again, or right-click it for *Connect*, *Disconnect* and *Exit*. Windows may keep new icons behind the **^** arrow; drag it out to always see it.

## Differences from Linux

- The hotspot is experimental, and Iranian sites use the VPN while it shares the VPN.
- App rules see TCP and UDP. Ping and other protocols follow the general rule.
- With an app rule, the app sees its TCP connection open before the target has answered. If the target refuses, the connection is reset right after.
- App rules look at the program that opens the connection. Traffic that Windows services make on behalf of an app counts as theirs.

## Uninstall

Use *Settings → Apps*. The service, adapter routes, firewall rules and DNS rule are removed. Kept are OpenVPN, because other programs may use it, and your configs in `C:\ProgramData\openinit`; delete that folder to remove them.
