#!/bin/bash
# The far side of the Windows test, run as root inside WSL: an OpenVPN server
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
python3 "$dir/internet.py" &

{
	printf 'client\ndev tun\nproto udp\nremote %s 1194\nnobind\nremote-cert-tls server\nverb 3\n' "$ip"
	for f in ca:ca.crt cert:client.crt key:client.key; do echo "<${f%%:*}>"; cat "${f#*:}"; echo "</${f%%:*}>"; done
} >client.ovpn
cp client.ovpn "$dir/client.ovpn.tmp"; mv "$dir/client.ovpn.tmp" "$dir/client.ovpn"

exec openvpn --dev tun --topology subnet --server 10.8.0.0 255.255.255.0 --proto udp --port 1194 --ca ca.crt --cert server.crt --key server.key \
	--dh none --keepalive 2 8 --push "redirect-gateway def1" --push "dhcp-option DNS 203.0.113.53" --explicit-exit-notify 0
