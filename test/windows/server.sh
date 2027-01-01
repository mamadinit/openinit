#!/bin/bash
# The far side of the Windows test, run as root inside WSL: an OpenVPN and an Xray server
# with a small private "internet" behind it. Everything else is refused, so a
# connection to a real address works only if it does not use the VPN.
# usage: server.sh DIR    (writes DIR/client.ovpn, then stays in the foreground)
set -eu
dir=$1
work=$(mktemp -d); cd "$work"
ip=$(ip -4 -o addr show eth0 | awk '{print $4}' | cut -d/ -f1)

openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout ca.key -out ca.crt -subj /CN=ca -days 9 2>/dev/null
for n in server client; do
	openssl req -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout $n.key -out $n.csr -subj /CN=$n 2>/dev/null
	openssl x509 -req -in $n.csr -CA ca.crt -CAkey ca.key -CAcreateserial -out $n.crt -days 9 \
		-extfile <(printf 'keyUsage=digitalSignature\nextendedKeyUsage=%sAuth\n' $n) 2>/dev/null
done

ip link add net0 type dummy; ip addr add 203.0.113.80/32 dev net0; ip addr add 203.0.113.53/32 dev net0; ip link set net0 up
sysctl -qw net.ipv4.ip_forward=1
iptables -I FORWARD -i tun+ -p tcp -j REJECT --reject-with tcp-reset
iptables -I FORWARD -i tun+ ! -p tcp -j DROP
# The pages that openinit tests servers with. The real ones would be reached
# through Windows, and there through the VPN that is being tested.
echo "203.0.113.80 www.gstatic.com cp.cloudflare.com" >>/etc/hosts
python3 "$dir/internet.py" &

{
	printf 'client\ndev tun\nproto udp\nremote %s 1194\nnobind\nremote-cert-tls server\nverb 3\n' "$ip"
	for f in ca:ca.crt cert:client.crt key:client.key; do echo "<${f%%:*}>"; cat "${f#*:}"; echo "</${f%%:*}>"; done
} >client.ovpn

# V2Ray servers with the same limits, and a subscription that lists some of them.
xray=$(bash "$dir/packaging/fetch.sh" xray)
python3 "$dir/v2ray.py" "$xray" "$work" "$ip" only:203.0.113.0/24
python3 "$dir/internet.py" site.pem & # what Reality hides behind
"$xray" run -c xray.json &
mkdir web; sed -n '1p;4p;12p' links.txt >web/list
python3 -m http.server 8088 --bind "$ip" --directory web &
cp links.txt "$dir/links.txt"; echo "http://$ip:8088/list" >"$dir/sub.url"

# Last, because the test waits for this file.
cp client.ovpn "$dir/client.ovpn.tmp"; mv "$dir/client.ovpn.tmp" "$dir/client.ovpn"

exec openvpn --dev tun --topology subnet --server 10.8.0.0 255.255.255.0 --proto udp --port 1194 --ca ca.crt --cert server.crt --key server.key \
	--dh none --keepalive 2 8 --push "redirect-gateway def1" --push "dhcp-option DNS 203.0.113.53" --explicit-exit-notify 0
