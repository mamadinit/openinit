#!/bin/bash
# Builds dist/openinit_VERSION_ARCH.deb. Needs Go and dpkg-deb, not root.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${VERSION:-1.4.0}
arch=$(dpkg --print-architecture)
[ "$arch" = amd64 ] || { echo "only amd64 is supported for now: packaging/fetch.sh has no V2Ray core for $arch" >&2; exit 1; }
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
chmod 755 "$root"
umask 022

export CGO_ENABLED=0
go build -trimpath -ldflags "-s -w -X openinit/internal/version.String=$version" -o "$root/usr/bin/openinit" ./cmd/openinit
go build -trimpath -ldflags "-s -w -X openinit/internal/version.String=$version" -o "$root/usr/libexec/openinit/openinitd" ./cmd/openinitd

put() { install -D -m "$1" "$2" "$root/$3"; }
put 755 data/openinit-gui usr/bin/openinit-gui
for f in gui/openinit_gui/*.py gui/openinit_gui/fa.json; do put 644 "$f" "usr/share/openinit/openinit_gui/$(basename "$f")"; done
put 644 data/openinitd.service usr/lib/systemd/system/openinitd.service
put 644 data/org.openinit.Daemon.service usr/share/dbus-1/system-services/org.openinit.Daemon.service
put 644 data/org.openinit.Daemon.conf usr/share/dbus-1/system.d/org.openinit.Daemon.conf
put 644 data/org.openinit.policy usr/share/polkit-1/actions/org.openinit.policy
put 644 data/org.openinit.App.desktop usr/share/applications/org.openinit.App.desktop
put 644 data/org.openinit.App.svg usr/share/icons/hicolor/scalable/apps/org.openinit.App.svg
put 644 data/openinit-mime.xml usr/share/mime/packages/openinit.xml
put 644 README.md usr/share/doc/openinit/README.md
core=$(packaging/fetch.sh mihomo) # runs V2Ray servers
put 755 "$core" usr/libexec/openinit/mihomo
put 644 LICENSE usr/share/doc/openinit/copyright
put 644 THIRD_PARTY_NOTICES.md usr/share/doc/openinit/THIRD_PARTY_NOTICES.md
put 644 packaging/licenses/GPL-3.0.txt usr/share/doc/openinit/mihomo-GPL-3.0.txt

mkdir -p "$root/DEBIAN"
cat >"$root/DEBIAN/control" <<X
Package: openinit
Version: $version
Architecture: $arch
Maintainer: mamadinit <72173085+mamadinit@users.noreply.github.com>
Homepage: https://github.com/mamadinit/openinit
Section: net
Priority: optional
Installed-Size: $(du -sk "$root/usr" | cut -f1)
Depends: openvpn (>= 2.5), nftables, iproute2, dbus, polkitd | policykit-1, python3 (>= 3.10), python3-gi, python3-gi-cairo, gir1.2-gtk-4.0 (>= 4.12), gir1.2-adw-1 (>= 1.7)
Recommends: network-manager, iw, iptables, dnsmasq-base, qrencode, fonts-noto-core
Description: OpenVPN and V2Ray client with split tunneling, proxy mode and hotspot
 Connects with .ovpn files, V2Ray links and subscriptions. Traffic can be split by app, domain and country,
 so that Iranian sites bypass the VPN. Includes a local SOCKS5/HTTP proxy mode,
 a kill switch, hotspot sharing, a command line tool and a graphical
 interface in English and Persian.
X
cat >"$root/DEBIAN/postinst" <<'X'
#!/bin/sh
set -e
if [ "$1" = configure ] && [ -d /run/systemd/system ]; then
	systemctl daemon-reload
	systemctl reload dbus.service 2>/dev/null || true
	systemctl enable openinitd.service >/dev/null 2>&1 || true
	systemctl restart openinitd.service || true
fi
X
cat >"$root/DEBIAN/prerm" <<'X'
#!/bin/sh
set -e
if [ "$1" = remove ] && [ -d /run/systemd/system ]; then
	systemctl disable --now openinitd.service >/dev/null 2>&1 || true
fi
X
cat >"$root/DEBIAN/postrm" <<'X'
#!/bin/sh
set -e
[ -d /run/systemd/system ] && systemctl daemon-reload || true
if [ "$1" = purge ]; then
	rm -rf /var/lib/openinit
fi
X
chmod 755 "$root"/DEBIAN/{postinst,prerm,postrm}
mkdir -p dist
dpkg-deb --root-owner-group --build "$root" "dist/openinit_${version}_${arch}.deb"
