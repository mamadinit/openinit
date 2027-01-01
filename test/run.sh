#!/bin/bash
# End-to-end tests. Each scenario gets its own user, network, mount and PID
# namespace, so nothing touches the real network and no root is needed.
# usage: test/run.sh [scenario...]
set -u
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/openinit-test.XXXXXX")
trap 'rm -rf "$work"' EXIT
(cd "$here/.." && go build -o "$work/bin/" ./cmd/...) || exit 1

pki() {
	cd "$work" && mkdir -p pki && cd pki || exit 1
	openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout ca.key -out ca.crt -subj /CN=ca -days 9
	for n in server client; do
		openssl req -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout $n.key -out $n.csr -subj /CN=$n
		openssl x509 -req -in $n.csr -CA ca.crt -CAkey ca.key -CAcreateserial -out $n.crt -days 9 \
			-extfile <(printf "keyUsage=digitalSignature\nextendedKeyUsage=${n}Auth\n")
	done
	openvpn --genkey tls-crypt ta.key
}
(pki) >"$work/pki.log" 2>&1 || { cat "$work/pki.log"; exit 1; }

[ $# -gt 0 ] || set -- tunnel failover resolved ipv6 apps proxy both auth hotspot v2ray v2ray-manual v2ray-links v2ray-hotspot v2ray-long
case "$*" in *v2ray*)
	# The V2Ray core and a real Xray server to test it against.
	export OPENINIT_CORE=${OPENINIT_CORE:-$("$here/../packaging/fetch.sh" mihomo)} XRAY=${XRAY:-$("$here/../packaging/fetch.sh" xray)}
	[ -x "$OPENINIT_CORE" ] && [ -x "$XRAY" ] || exit 1 ;;
esac
pids=()
for s in "$@"; do
	mkdir -p "$work/$s"
	# resolved drops to its own user, so that one needs a full range of ids
	auto=; [ "$s" = resolved ] && auto=--map-auto
	# the window is drawn without a graphics card, which some machines do slowly
	limit=55; case $s in *gui) limit=180 ;; esac
	systemd-run --user --scope -q -p Delegate=yes \
		unshare -Urnm --pid --fork --kill-child --mount-proc --map-root-user $auto \
		timeout $limit bash "$here/scenarios.sh" "$s" "$work" >"$work/$s/out" 2>&1 &
	pids+=($!)
done
rc=0 i=0
for s in "$@"; do
	wait "${pids[$i]}"; e=$?
	case $e in 0) r=PASS ;; 124) r="FAIL (took too long)" rc=1 ;; *) r=FAIL rc=1 ;; esac
	echo "== $s: $r"
	cat "$work/$s/out"
	i=$((i + 1))
done
exit $rc
