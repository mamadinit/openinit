#!/bin/bash
# One scenario, already inside its namespaces. See run.sh.
#
#   main ns (this machine) -- 192.168.50.0/24 -- "inet" ns (router, sites, DNS, VPN server)
name=$1 work=$2 here=$(cd "$(dirname "$0")" && pwd)
dir=$work/$name
fails=0
export PATH=$work/bin:$PATH:/usr/sbin

ok() { echo "  ok    $1"; }
bad() { echo "  FAIL  $1"; fails=$((fails + 1)); }
# is DESCRIPTION WANT GOT
is() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1: want '$2', got '$3'"; fi; }
connect() { # gives up early, so that a broken build fails fast
	timeout 12 openinit connect "$@" || { echo "  FAIL  could not connect"; openinit logs | tail -n 25; tail -n 5 $dir/daemon.log $dir/server.log; exit 1; } >&2
}
get() { curl -4 -s -m 5 "$@" 2>/dev/null || echo "error"; }
until_() { for _ in $(seq 50); do "$@" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
status() { openinit status --json | python3 -c 'import json,sys;print(json.load(sys.stdin)["'"$1"'"])'; }
last() { [ "$(tail -1 $dir/ex)" = $1 ]; } # what the looping app saw
is_status() { [ "$(status status)" = "$1" ]; }

VPN=10.8.0.2 DIRECT=192.168.50.2
IN="ip netns exec inet"

mount -t tmpfs tmpfs /run
mkdir -p /run/netns /run/systemd/resolve
echo "nameserver 192.168.50.1" | tee /run/systemd/resolve/{resolv,stub-resolv}.conf >/dev/null
# Usually a link to the above. Some machines have a file of their own there.
[ -L /etc/resolv.conf ] || mount --bind /run/systemd/resolve/resolv.conf /etc/resolv.conf
ip link set lo up
ip netns add inet
ip link add eth0 type veth peer name eth0 netns inet
ip addr add 192.168.50.2/24 dev eth0
ip -6 addr add 2001:db8:50::2/64 dev eth0 nodad
ip link set eth0 up
$IN ip link set lo up
$IN ip addr add 192.168.50.1/24 dev eth0
$IN ip -6 addr add 2001:db8:50::1/64 dev eth0 nodad
$IN ip link set eth0 up
ip route add default via 192.168.50.1
ip -6 route add default via 2001:db8:50::1
for a in 217.218.1.1 217.218.1.2 93.184.216.34 93.184.216.35 93.184.216.36 93.184.216.37 198.51.100.1 8.8.8.8 1.1.1.1; do
	$IN ip addr add $a/32 dev lo
done
$IN ip -6 addr add 2606:4700::1/128 dev lo nodad
$IN ip tuntap add dev tun0 mode tun
$IN ip addr add 10.8.0.1/24 dev tun0
$IN ip link set tun0 up

cat >$dir/server.conf <<X
dev tun0
dev-type tun
port 1194
proto udp
local 198.51.100.1
server 10.8.0.0 255.255.255.0
topology subnet
ca $work/pki/ca.crt
cert $work/pki/server.crt
key $work/pki/server.key
dh none
tls-crypt $work/pki/ta.key
keepalive 1 4
push "redirect-gateway def1"
push "dhcp-option DNS 10.8.0.1"
push "route 10.99.0.0 255.255.0.0"
script-security 2
verb 3
X
# Options that older versions do not know.
for o in disable-dco "dns-updown disable"; do
	openvpn --help | grep -q -- "--${o% *}" && echo "$o" >>$dir/server.conf
done
cat >$dir/client.ovpn <<X
client
dev tun
proto udp
remote vpn.server.com 1194
nobind
remote-cert-tls server
ca ../pki/ca.crt
cert ../pki/client.crt
key ../pki/client.key
tls-crypt ../pki/ta.key
up /bin/false
X
[ $name = ipv6 ] && cat >>$dir/server.conf <<X
server-ipv6 fd00:8::/64
push "route-ipv6 ::/0"
X
if [ $name = auth ]; then
	cat >$dir/verify <<'X'
#!/bin/sh
[ "$(sed -n 1p "$1")" = ali ] && [ "$(sed -n 2p "$1")" = 'pa"ss\word' ]
X
	chmod +x $dir/verify
	echo "auth-user-pass-verify $dir/verify via-file" >>$dir/server.conf
	echo "auth-user-pass" >>$dir/client.ovpn
fi
case $name in v2ray*)
	VPN=10.8.0.1
	python3 "$here/v2ray.py" "$XRAY" $dir 198.51.100.1 $VPN || exit 1
	start_server() { $IN "$XRAY" run -c $dir/xray.json >>$dir/server.log 2>&1 & server=$!; }
	# Some of the servers, two that never answer, and a line that is not a server.
	{ sed -n '1p;4p;9p;12p' $dir/links.txt; echo "vless://b831381d-6324-4d53-ad4f-8cda48b30811@198.51.100.1:9?type=tcp#Dead"
		echo "trojan://x@198.51.100.77:443#Gone"; echo "REMARKS=hello"; } >$dir/sub.txt
	extra=$dir ;;
*)	start_server() { $IN openvpn --config $dir/server.conf >>$dir/server.log 2>&1 & server=$!; }
	extra= ;;
esac
start_server
$IN python3 "$here/internet.py" $dir/dns.log $extra >$dir/internet.log 2>&1 &
until_ grep -q ready $dir/internet.log || cat $dir/internet.log

cat >$dir/bus.conf <<X
<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig><type>system</type><listen>unix:path=/run/bus</listen>
<policy context="default"><allow user="*"/><allow own="*"/><allow send_type="*"/><allow receive_type="*"/><allow send_destination="*"/></policy></busconfig>
X
export DBUS_SYSTEM_BUS_ADDRESS=unix:path=/run/bus
dbus-daemon --config-file=$dir/bus.conf --nofork --nopidfile --nosyslog 2>$dir/bus.log &
until_ test -S /run/bus
if [ $name = hotspot ] || [ $name = gui ] || [ $name = v2ray-hotspot ]; then
	ip netns add phone
	ip link add wlan0 type veth peer name wlan0 netns phone
	ip link set wlan0 up
	python3 "$here/fake_nm.py" wlan0 >$dir/nm.log 2>&1 &
	until_ busctl --address=$DBUS_SYSTEM_BUS_ADDRESS status org.freedesktop.NetworkManager
fi

if [ $name = resolved ]; then
	# The usual Ubuntu setup: a stub resolver that binds its queries to a link.
	rm -rf /run/systemd/resolve
	/usr/lib/systemd/systemd-resolved >$dir/resolved.log 2>&1 &
	until_ resolvectl status || cat $dir/resolved.log
	resolvectl dns eth0 192.168.50.1
fi

export OPENINIT_STATE_DIR=$dir/state
cg=$(cut -d: -f3 /proc/self/cgroup)
start_daemon() {
	OPENINIT_CGROUP=${cg#/}/openinit openinitd >>$dir/daemon.log 2>&1 & daemon=$!
	until_ openinit status
}
start_daemon
clean() { # nothing of ours may stay behind
	is "$1: no firewall table left" "" "$(nft list tables | grep openinit)"
	is "$1: no routing rules left" 3 "$(ip -4 rule | wc -l)"
	is "$1: no IPv6 rules left" 2 "$(ip -6 rule | wc -l)"
}

if [ $name = gui ] || [ $name = v2ray-gui ]; then
	what=$dir/client.ovpn
	[ $name = gui ] || what=$dir/links.txt
	# Private display, session bus and home: the real desktop is not involved.
	mkdir -p $dir/home $dir/shots
	mount -t tmpfs tmpfs /tmp/.X11-unix
	HOME=$dir/home XDG_CONFIG_HOME=$dir/home/.config XDG_RUNTIME_DIR=$dir/home GSETTINGS_BACKEND=memory \
		GDK_BACKEND=x11 GSK_RENDERER=cairo WAYLAND_DISPLAY= DBUS_SESSION_BUS_ADDRESS= LANG=C.UTF-8 NO_AT_BRIDGE=1 GTK_A11Y=none \
		xvfb-run -a -s "-screen 0 1000x1000x24" dbus-run-session -- \
		python3 "$here/gui_check.py" $dir/shots $what 2>&1 || fails=1
	[ -n "${SHOTS:-}" ] && cp $dir/shots/*.png "$SHOTS"
	exit $fails
fi

is "before: direct" $DIRECT "$(get http://foreign.com)"
[ $fails = 0 ] || { # the test bed itself is broken
	cat $dir/internet.log
	ls -l /etc/resolv.conf; cat /etc/resolv.conf; ip -br addr; ip route
	curl -4 -sv -m 5 http://foreign.com 2>&1 | head -5
	curl -4 -sv -m 5 http://93.184.216.34 2>&1 | head -5
	exit 1
}
case $name in v2ray*) ;; *) openinit import $dir/client.ovpn --name "test profile" 2>&1 | sed 's/^/  | /' ;; esac

case $name in
tunnel)
	openinit set auto_connect false
	is "connect" "connected to test profile, address $VPN" "$(connect)"; is_status connected || exit 1
	: >$dir/dns.log
	is "foreign site uses the VPN" $VPN "$(get http://foreign.com)"
	is "Iranian address is direct" $DIRECT "$(get http://217.218.1.1)"
	is ".ir name on a foreign address is direct" $DIRECT "$(get http://cdn.ir)"
	is "foreign names are only asked through the VPN" "" "$(grep foreign.com $dir/dns.log | grep -v "^$VPN")"
	is ".ir names are asked directly" "$DIRECT" "$(grep cdn.ir $dir/dns.log | cut -d' ' -f1 | sort -u)"
	is "local names are asked directly" "$DIRECT" "$(get http://printer.lan >/dev/null; grep printer.lan $dir/dns.log | cut -d' ' -f1 | sort -u)"
	is "hard-coded DNS is caught" "93.184.216.34" "$(dig +short +time=2 +tries=1 @8.8.8.8 foreign.com)"
	is "LAN stays reachable" $DIRECT "$(get http://192.168.50.1)"
	is "IPv6 cannot leak" error "$(get -6 'http://[2606:4700::1]')"
	python3 -m http.server 8000 --directory /run/netns >/dev/null 2>&1 &
	sleep 0.5
	$IN ip addr add 203.0.113.9/32 dev lo
	is "incoming connections from outside still work" 200 \
		"$($IN curl -s -m 4 --interface 203.0.113.9 -o /dev/null -w '%{http_code}' http://192.168.50.2:8000/)"
	is "announced private network uses the VPN" "10.99.0.1 dev openinit0" "$(ip route get 10.99.0.1 | grep -o '10.99.0.1 dev openinit0')"

	openinit domain vpn add https://forced.com/page >/dev/null
	is "forced domain on an Iranian address uses the VPN" $VPN "$(get http://forced.com)"
	openinit domain direct add listed.com >/dev/null
	is "direct domain covers subdomains" $DIRECT "$(get http://sub.listed.com)"
	openinit iran vpn
	is "iran vpn: address" $VPN "$(get http://217.218.1.1)"
	is "iran vpn: domain" $VPN "$(get http://cdn.ir)"
	openinit iran direct
	is "iran direct again" $DIRECT "$(get http://cdn.ir)"
	openinit mode proxy >/dev/null
	is "switch to proxy while connected" "$DIRECT $VPN" "$(get http://foreign.com) $(get -x socks5h://127.0.0.1:1080 http://foreign.com)"
	openinit mode tunnel
	is "and back" $VPN "$(get http://foreign.com)"

	openinit disconnect
	clean "disconnect"
	is "after disconnect" $DIRECT "$(get http://foreign.com)"
	;;
failover)
	openinit domain vpn add forced.com >/dev/null
	connect >/dev/null || exit 1
	kill $server; wait $server 2>/dev/null
	until_ is_status reconnecting
	is "server lost" reconnecting "$(status status)"
	is "no leak while reconnecting" error "$(get http://foreign.com)"
	is "Iranian sites work while reconnecting" $DIRECT "$(get http://site.ir)"
	start_server
	for _ in $(seq 150); do is_status connected && break; sleep 0.1; done
	is "reconnected by itself" $VPN "$(get http://foreign.com)"

	pkill -9 -f "openvpn --config /run/openinit"
	until_ is_status blocked
	is "openvpn died: kill switch" blocked "$(status status)"
	is "kill switch refuses at once" error "$(get -m 2 http://93.184.216.34)"
	is "Iranian sites work while blocked" $DIRECT "$(get http://site.ir)"
	is "connect again from blocked" "connected to test profile, address $VPN" "$(connect)"
	is "works again" $VPN "$(get http://foreign.com)"
	openinit disconnect
	clean "disconnect"
	is "after disconnect" $DIRECT "$(get http://foreign.com)"

	openinit set kill_switch false
	connect >/dev/null || exit 1
	pkill -9 -f "openvpn --config /run/openinit"
	until_ is_status disconnected
	is "kill switch off: back to direct" $DIRECT "$(get http://foreign.com)"
	clean "kill switch off"

	connect >/dev/null || exit 1
	kill -9 $daemon; sleep 0.5
	is "openvpn quits when the daemon crashes" "" "$(pgrep -f 'openvpn --config /run/openinit')"
	start_daemon
	clean "restart after a crash"
	is "settings survive a restart" "vpn     forced.com" "$(openinit domain list | grep forced)"
	connect >/dev/null || exit 1
	kill $daemon; wait $daemon
	clean "daemon stopped"
	;;
resolved)
	connect >/dev/null || exit 1
	: >$dir/dns.log
	resolvectl status openinit0 | sed 's/^/  | /'
	is "foreign site uses the VPN" $VPN "$(get http://foreign.com)"
	is "foreign names only go through the VPN" "$VPN" "$(grep foreign.com $dir/dns.log | cut -d' ' -f1 | sort -u)"
	is ".ir name on a foreign address is direct" $DIRECT "$(get http://cdn.ir)"
	is ".ir names are asked directly" "$DIRECT" "$(grep cdn.ir $dir/dns.log | cut -d' ' -f1 | sort -u)"
	resolvectl revert openinit0; resolvectl flush-caches; : >$dir/dns.log
	is "redirect alone also works: foreign" $VPN "$(get http://listed.com)"
	is "redirect alone also works: .ir" $DIRECT "$(get http://cdn.ir)"
	is "redirect alone: no leak" "$VPN" "$(grep listed.com $dir/dns.log | cut -d' ' -f1 | sort -u)"
	pkill -9 -f "openvpn --config /run/openinit"; until_ is_status blocked
	is "blocked: .ir still resolves" $DIRECT "$(get http://site.ir)"
	is "blocked: foreign fails" error "$(get http://foreign.com)"
	openinit disconnect
	clean "disconnect"
	is "after disconnect" $DIRECT "$(get http://foreign.com)"
	;;
ipv6)
	connect >/dev/null || exit 1
	is "IPv6 uses the VPN" fd00:8::1000 "$(get -6 'http://[2606:4700::1]')"
	is "IPv4 uses the VPN" $VPN "$(get -4 http://foreign.com)"
	openinit split listed
	is "listed only: IPv6 is direct" 2001:db8:50::2 "$(get -6 'http://[2606:4700::1]')"
	openinit disconnect
	clean "disconnect"
	;;
apps)
	mkdir -p /run/app && cp $(readlink -f $(command -v curl)) /run/app/myapp
	my() { /run/app/myapp -s -m 5 "$@" 2>/dev/null || echo error; }
	connect >/dev/null || exit 1
	is "app is not special yet" $VPN "$(my http://foreign.com)"
	openinit app direct add /run/app/myapp >/dev/null
	# A long-running app: a new connection every 0.2 s from one process. One that
	# is open while the rules change may hang, so each gets only a second.
	loop() { bash -c 'exec -a x /run/app/myapp -s -m 1 -H "Connection: close" "http://93.184.216.34/[1-90]" -w "\n" --rate 5/s' >$1 & }
	loop $dir/ex; sleep 4
	is "excluded app goes direct" $DIRECT "$(tail -1 $dir/ex)"
	is "excluded from early on" 0 "$(sed 1,12d $dir/ex | grep -c $VPN)"
	is "other programs stay on the VPN" $VPN "$(get http://foreign.com)"
	openinit app direct remove /run/app/myapp >/dev/null
	until_ last $VPN
	is "removing the rule works on a running app" $VPN "$(tail -1 $dir/ex)"

	openinit split listed
	openinit app vpn add /run/app/myapp >/dev/null
	sleep 1.5; until_ last $VPN
	is "listed only: other programs are direct" $DIRECT "$(get http://foreign.com)"
	is "listed only: the app uses the VPN" $VPN "$(tail -1 $dir/ex)"
	openinit domain vpn add listed.com >/dev/null
	is "listed only: listed domain uses the VPN" $VPN "$(get http://listed.com)"
	: >$dir/dns.log; get http://foreign.com >/dev/null
	is "listed only: names still go through the VPN" "$VPN" "$(grep foreign.com $dir/dns.log | cut -d' ' -f1 | sort -u)"
	openinit disconnect
	clean "disconnect"
	is "unknown program is refused" 1 "$(openinit app direct add nosuchprog >/dev/null 2>&1; echo $?)"
	;;
proxy)
	openinit mode proxy >/dev/null
	connect >/dev/null || exit 1
	S="-x socks5h://127.0.0.1:1080" H="-x http://127.0.0.1:1080"
	is "system traffic is untouched" $DIRECT "$(get http://foreign.com)"
	is "SOCKS5 uses the VPN" $VPN "$(get $S http://foreign.com)"
	is "SOCKS5 with an address" $VPN "$(get -x socks5://127.0.0.1:1080 http://93.184.216.34)"
	is "HTTP uses the VPN" $VPN "$(get $H http://foreign.com)"
	is "HTTP CONNECT uses the VPN" $VPN "$(get -p $H http://foreign.com)"
	is "HTTP keep-alive" "$VPN$VPN" "$(get $H http://foreign.com/a http://foreign.com/b)"
	is "Iranian name is direct" $DIRECT "$(get $S http://cdn.ir)"
	is "Iranian address is direct" $DIRECT "$(get $H http://217.218.1.1)"
	is "local services are not exposed" error "$(get $S http://127.0.0.1:1080)"
	is "UDP over SOCKS5 uses the VPN" "$VPN hi" "$(python3 - <<'X'
import socket, struct
t = socket.create_connection(("127.0.0.1", 1080)); t.sendall(b"\5\1\0"); t.recv(2)
t.sendall(b"\5\3\0\1\0\0\0\0\0\0"); r = t.recv(10); port = struct.unpack(">H", r[8:10])[0]
u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); u.settimeout(4)
u.sendto(b"\0\0\0\3\x0bforeign.com" + struct.pack(">H", 7) + b"hi", ("127.0.0.1", port))
print(u.recv(200)[10:].decode())
X
)"
	python3 -m http.server 1099 --bind 127.0.0.1 >/dev/null 2>&1 & sleep 0.6
	is "taken port is reported" 1 "$(openinit set proxy_port 1099 2>/dev/null; echo $?)"
	is "and the old port keeps working" $VPN "$(get $S http://foreign.com)"
	openinit set proxy_port 1081
	is "new port" $VPN "$(get -x socks5h://127.0.0.1:1081 http://foreign.com)"
	openinit disconnect
	clean "disconnect"
	is "proxy is closed" error "$(get -x socks5h://127.0.0.1:1081 http://foreign.com)"
	;;
both)
	openinit mode both >/dev/null
	connect >/dev/null || exit 1
	S="-x socks5h://127.0.0.1:1080" L=http://192.168.50.2:1080
	is "the system uses the VPN" $VPN "$(get http://foreign.com)"
	is "and so does the proxy" "$VPN $VPN" "$(get $S http://foreign.com) $(get -x http://127.0.0.1:1080 http://foreign.com)"
	is "Iranian sites are direct in both" "$DIRECT $DIRECT" "$(get http://cdn.ir) $(get $S http://cdn.ir)"
	other() { $IN curl -s -m 5 -x $L "$@" || echo error; }
	is "other devices cannot use the proxy" error "$(other http://foreign.com)"
	openinit set proxy_host 0.0.0.0
	is "other devices can after changing the host" $VPN "$(other http://foreign.com)"
	is "this computer still can" $VPN "$(get $S http://foreign.com)"
	is "the address for other devices is shown" "['192.168.50.2']" "$(status proxy_lan)"
	python3 -m http.server 8000 --directory /run/netns >/dev/null 2>&1 & sleep 0.6
	is "other devices do not get at local services" "openinit: address not allowed" "$(other http://192.168.50.2:8000/)"
	openinit set proxy_host 192.168.50.2
	is "one address as host" "$VPN error" "$(other http://foreign.com) $(get $S http://foreign.com)"
	is "an address of another computer is refused" 1 "$(openinit set proxy_host 192.168.50.77 2>/dev/null; echo $?)"
	is "a name is refused" 1 "$(openinit set proxy_host example.com 2>/dev/null; echo $?)"
	is "and the old host keeps working" $VPN "$(other http://foreign.com)"
	openinit set proxy_host 127.0.0.1
	openinit split listed
	is "listed only: the proxy still uses the VPN" "$DIRECT $VPN" "$(get http://foreign.com) $(get $S http://foreign.com)"
	openinit split all
	printf '# sites\nhttps://listed.com/x, www.other.com\n' | openinit domain direct add-list - >/dev/null
	is "a list of sites" "$DIRECT $DIRECT" "$(get http://listed.com) $(get $S http://listed.com)"
	is "a wrong line is refused" 1 "$(printf 'a.com\n***\n' | openinit domain direct set-list - >/dev/null 2>&1; echo $?)"
	openinit mode tunnel
	is "tunnel only: the proxy is closed" "$VPN error" "$(get http://foreign.com) $(get $S http://foreign.com)"
	openinit mode both >/dev/null
	pkill -9 -f "openvpn --config /run/openinit"; until_ is_status blocked
	is "kill switch holds both back" "error error" "$(get -m 2 http://93.184.216.34) $(curl -sf -m 5 $S http://foreign.com || echo error)"
	openinit disconnect
	clean "disconnect"
	;;
auth)
	call() { busctl --address=$DBUS_SYSTEM_BUS_ADDRESS call org.openinit.Daemon /org/openinit/Daemon org.openinit.Daemon1 "$@"; }
	id=$(openinit list | awk '{print $NF}')
	call Connect s $id
	until_ is_status auth; is "asks for a login" auth "$(status status)"
	call SubmitAuth sssb ali wrong "" false
	until_ sh -c "openinit status --json | grep -q '\"failed\":true'"
	is "says the login was rejected" True "$(openinit status --json | python3 -c 'import json,sys;print(json.load(sys.stdin)["auth"]["failed"])')"
	call SubmitAuth sssb ali 'pa"ss\word' "" true
	until_ is_status connected; is "connects after the right one" connected "$(status status)"
	openinit disconnect
	is "remembers it" "connected to test profile, address $VPN" "$(connect 2>&1)"
	is "list does not reveal it" "" "$(call ListProfiles | grep -oF '\"password\"')"
	is "stored files are private" "600 700" "$(stat -c %a $dir/state/profiles/*.json) $(stat -c %a $dir/state)"
	is "cannot delete while in use" 1 "$(openinit remove "test profile" 2>/dev/null; echo $?)"
	openinit disconnect
	openinit remove test && is "deleted" "" "$(openinit list)"
	;;
v2ray-links)
	openinit add - <$dir/links.txt | sed 's/^/  | /'
	is "every link is a profile of its own" 12 "$(openinit list | wc -l)"
	openinit add "$(head -1 $dir/links.txt)" >/dev/null
	is "the same link is not added twice" 12 "$(openinit list | wc -l)"
	openinit list | sed 's/^..//; s/  .*//' >$dir/names
	while read -r p; do
		(connect "$p") >/dev/null || { bad "$p"; continue; }
		is "$p" "$VPN $DIRECT" "$(get http://foreign.com) $(get http://site.ir)"
	done <$dir/names
	openinit disconnect
	clean "disconnect"
	openinit import $dir/clash.yaml --name clash | sed 's/^/  | /'
	is "Clash file: entries that go around the VPN are dropped" "Clash SS Clash VMess " "$(openinit servers clash | grep Clash | sed 's/^..//; s/  .*//' | sort | tr '\n' ' ')"
	connect clash >/dev/null
	is "Clash file works" $VPN "$(get http://foreign.com)"
	for l in "vless://nonsense" "vmess://!!" "http://panel.com/sub/secret" "hello"; do
		is "refused: $l" 1 "$(openinit add "$l" >/dev/null 2>&1; echo $?)"
	done
	;;
v2ray-manual)
	openinit add-proxy socks5 198.51.100.1:2031 --user ali --password p:w --name socks
	openinit add-proxy http 198.51.100.1:2032 --user ali --password p:w --name http
	openinit add-proxy http 198.51.100.1:2032 --user ali --password wrong --name wrong
	is "three servers" 3 "$(openinit list | wc -l)"
	is "the password is not revealed" "" "$(busctl --address=$DBUS_SYSTEM_BUS_ADDRESS call org.openinit.Daemon /org/openinit/Daemon org.openinit.Daemon1 ListProfiles | grep -o 'p:w')"
	is "test" "1 1" "$(openinit test socks | grep -c ' ms$') $(openinit test wrong | grep -c 'no answer')"
	for p in socks http; do
		connect $p >/dev/null
		is "$p" "$VPN $DIRECT" "$(get http://foreign.com) $(get http://site.ir)"
	done
	is "cannot be changed while in use" busy "$(busctl --address=$DBUS_SYSTEM_BUS_ADDRESS call org.openinit.Daemon /org/openinit/Daemon org.openinit.Daemon1 SaveProxyServer sss "$(openinit list | awk '$1 == "*" {print $NF}')" http '{"type":"http","server":"a","port":1}' 2>&1 | grep -q 'disconnect before' && echo busy)"
	for a in "ftp 1.2.3.4:1" "http 1.2.3.4" "http 1.2.3.4:99999"; do
		is "refused: $a" 1 "$(openinit add-proxy $a >/dev/null 2>&1; echo $?)"
	done
	openinit disconnect
	clean "disconnect"
	;;
v2ray-long)
	# Public lists are long and mostly dead.
	{ for i in $(seq 400); do [ $i = 200 ] && sed -n '1p;4p' $dir/links.txt; echo "vless://b831381d-6324-4d53-ad4f-8cda48b30811@198.51.100.$((i % 250 + 2)):443?type=tcp#Dead$i"; done; } >$dir/sub.txt
	is "a list of 402: added" 'added "سرورهای من" (402 servers)' "$(openinit sub add http://panel.com/sub/secret)"; t=$SECONDS
	connect "سرورهای من" >/dev/null
	is "a list of 402: connects soon" yes "$([ $((SECONDS - t)) -le 8 ] && echo yes)"
	openinit test "سرورهای من" >$dir/test
	is "and all are tested" "2 400" "$(grep -c ' ms$' $dir/test) $(grep -c 'no answer' $dir/test)"
	openinit disconnect
	clean "disconnect"
	;;
v2ray)
	is "subscription: added" 'added "سرورهای من" (6 servers)' "$(openinit sub add http://panel.com/sub/secret)"
	is "a server link is not a subscription" 1 "$(openinit sub add "$(head -1 $dir/links.txt)" >/dev/null 2>&1; echo $?)"
	is "the address is not revealed" "" "$( (openinit list; busctl --address=$DBUS_SYSTEM_BUS_ADDRESS call org.openinit.Daemon /org/openinit/Daemon org.openinit.Daemon1 ListProfiles) | grep -o 'secret\|vless:')"
	is "stored files are private" "600" "$(stat -c %a $dir/state/profiles/*.json)"
	is "the used traffic is shown" "used:   2.0 GiB of 10.0 GiB" "$(openinit servers | grep used)"
	openinit test >$dir/test; sed 's/^/  | /' $dir/test
	is "test: four servers answer" 4 "$(grep -c ' ms$' $dir/test)"
	is "test: two do not" 2 "$(grep -c 'no answer' $dir/test)"
	is "test leaves the system alone" "$DIRECT" "$(get http://foreign.com)"
	openinit add "$(sed -n 8p $dir/links.txt)" --name "تکی" | sed 's/^/  | /'
	is "single servers stay apart" "1 1" "$(openinit list | grep -c subscription) $(openinit list | grep -c "تکی")"

	connect "سرورهای من" | sed 's/^/  | /'; is_status connected || exit 1
	: >$dir/dns.log
	is "foreign site uses the VPN" $VPN "$(get http://foreign.com)"
	is "Iranian address is direct" $DIRECT "$(get http://217.218.1.1)"
	is ".ir name on a foreign address is direct" $DIRECT "$(get http://cdn.ir)"
	is "foreign names are only asked through the VPN" "$VPN" "$(grep foreign.com $dir/dns.log | cut -d' ' -f1 | sort -u)"
	is ".ir names are asked directly" "$DIRECT" "$(grep cdn.ir $dir/dns.log | cut -d' ' -f1 | sort -u)"
	is "IPv6 cannot leak" error "$(get -6 'http://[2606:4700::1]')"
	is "UDP uses the VPN" "$VPN hi" "$(python3 -c 'import socket
u=socket.socket(socket.AF_INET,socket.SOCK_DGRAM);u.settimeout(4);u.sendto(b"hi",("93.184.216.34",7));print(u.recv(99).decode())')"
	openinit domain vpn add forced.com >/dev/null; openinit domain direct add listed.com >/dev/null
	is "domain rules" "$VPN $DIRECT" "$(get http://forced.com) $(get http://sub.listed.com)"
	openinit iran vpn; is "iran vpn" $VPN "$(get http://cdn.ir)"; openinit iran direct
	openinit mode proxy >/dev/null
	is "proxy mode" "$DIRECT $VPN" "$(get http://foreign.com) $(get -x socks5h://127.0.0.1:1080 http://foreign.com)"
	openinit mode tunnel
	mkdir -p /run/app && cp $(readlink -f $(command -v curl)) /run/app/myapp
	loop() { bash -c 'exec -a x /run/app/myapp -s -m 1 -H "Connection: close" "http://93.184.216.34/[1-60]" -w "\n" --rate 5/s' >$1 & }
	openinit app direct add /run/app/myapp >/dev/null
	loop $dir/ex; sleep 4
	is "excluded app goes direct, others do not" "$DIRECT $VPN" "$(tail -1 $dir/ex) $(get http://foreign.com)"
	openinit split listed; openinit app vpn add /run/app/myapp >/dev/null; sleep 1.5; until_ last $VPN
	is "listed only: the app uses the VPN, others do not" "$VPN $DIRECT" "$(tail -1 $dir/ex) $(get http://foreign.com)"
	openinit split all

	python3 -c 'import http.client,os,sys,time
c=http.client.HTTPConnection("93.184.216.34",timeout=5);d=sys.argv[1]
def get(): c.request("GET","/",headers={"Host":"x"}); return c.getresponse().read().decode()
get(); s=c.sock; open(d+"/held","w")
while not os.path.exists(d+"/go"): time.sleep(.05)
print(get() if c.sock is s else "closed")' $dir >$dir/kept 2>&1 & kept=$!
	until_ test -e $dir/held; sed -i 's/#Gone/#Went/' $dir/sub.txt
	openinit sub update >/dev/null; sleep 0.5; touch $dir/go; wait $kept
	is "an update does not interrupt connections" "1 $VPN" "$(openinit servers | grep -c Went) $(tail -1 $dir/kept)"

	openinit use "VMess WebSocket"
	until_ sh -c 'openinit status --json | grep -q "\"server\":\"VMess WebSocket TLS\""'
	is "another server while connected" "VMess WebSocket TLS $VPN" "$(status server) $(get http://foreign.com)"
	: >$dir/dns.log
	sed -i '/VMess\|^vmess/d' $dir/sub.txt
	is "update while connected" "سرورهای من: 5 servers" "$(openinit sub update)"
	is "the list came through the VPN" "sub $VPN" "$(grep ^sub $dir/dns.log | head -1)"
	until_ is_status connected; until_ sh -c '! openinit status --json | grep -q "VMess"'
	is "its server is gone: another one took over" "connected $VPN" "$(status status) $(get http://foreign.com)"

	openinit app direct remove /run/app/myapp >/dev/null
	kill $server; wait $server 2>/dev/null
	is "no leak without the server" error "$(get http://foreign.com)"
	is "Iranian sites work meanwhile" $DIRECT "$(get http://site.ir)"
	openinit use auto # looks at once instead of at the next check
	until_ is_status reconnecting; is "server lost" reconnecting "$(status status)"
	start_server
	for _ in $(seq 120); do is_status connected && break; sleep 0.1; done
	is "reconnected by itself" $VPN "$(get http://foreign.com)"
	pkill -9 -f "mihomo.* -d /run/openinit/core"; until_ is_status blocked
	is "core died: kill switch" "blocked error $DIRECT" "$(status status) $(get -m 2 http://93.184.216.34) $(get http://site.ir)"
	is "connect again from blocked" 0 "$(connect >/dev/null; echo $?)"
	is "works again" $VPN "$(get http://foreign.com)"
	kill -9 $daemon; sleep 0.5
	is "the core quits when the daemon crashes" "" "$(pgrep -f 'mihomo.* -d /run/openinit')"
	sed -i 's/#Went/#Back/' $dir/sub.txt; sed -i 's/"updated": [0-9]*/"updated": 1/' $dir/state/profiles/*.json
	start_daemon
	clean "restart after a crash"
	connect "تکی" >/dev/null
	is "single server works" $VPN "$(get http://foreign.com)"
	news() { openinit servers "سرورهای من" | grep -q Back; }
	until_ news || until_ news
	is "a subscription that is not in use updates itself" yes "$(news && echo yes)"
	openinit disconnect
	clean "disconnect"
	is "after disconnect" $DIRECT "$(get http://foreign.com)"
	is "nothing of the core is left" "" "$(pgrep -f 'mihomo.* -d /run/openinit'; ls /run/openinit)"
	;;
hotspot|v2ray-hotspot)
	[ $name = hotspot ] || openinit sub add http://panel.com/sub/secret | sed 's/^/  | /'
	P="ip netns exec phone"
	connect >/dev/null || exit 1
	openinit hotspot on --ssid "خانه" --password "12345678" | sed 's/^/  | /'
	sysctl -qw net.ipv4.ip_forward=1
	nft 'table ip nmshared { chain p { type nat hook postrouting priority srcnat; ip saddr 10.42.0.0/24 ip daddr != 10.42.0.0/24 masquerade; }; }'
	$P ip link set lo up; $P ip addr add 10.42.0.7/24 dev wlan0; $P ip link set wlan0 up; $P ip route add default via 10.42.0.1
	resolve() { $P dig +short +time=3 +tries=1 @$1 $2 A; }
	is "phone: names resolve" 93.184.216.34 "$(resolve 10.42.0.1 foreign.com)"
	is "phone: its own DNS choice is caught" 93.184.216.35 "$(resolve 8.8.8.8 cdn.ir)"
	pget() { $P curl -s -m 5 "$@" || echo error; }
	is "phone: foreign site uses the VPN" $VPN "$(pget http://93.184.216.34)"
	is "phone: Iranian address is direct" $DIRECT "$(pget http://217.218.1.1)"
	is "phone: Iranian name is direct" $DIRECT "$(pget http://93.184.216.35)"
	openinit mode proxy >/dev/null
	is "phone uses the VPN in proxy mode too" $VPN "$(pget http://93.184.216.34)"
	is "phone resolves in proxy mode" 93.184.216.34 "$(resolve 10.42.0.1 foreign.com)"
	openinit mode tunnel
	openinit set hotspot '{"via_vpn": false}'
	is "phone: VPN sharing off" $DIRECT "$(pget http://93.184.216.34)"
	openinit set hotspot '{"via_vpn": true}'
	pkill -9 -f "(openvpn --config|mihomo.* -d) /run/openinit"; until_ is_status blocked
	is "phone: kill switch" error "$(pget http://93.184.216.34)"
	openinit disconnect
	is "status" True "$(status hotspot)"
	is "short password is refused" 1 "$(openinit hotspot on --password 123 2>/dev/null; echo $?)"
	openinit hotspot off
	is "off" False "$(status hotspot)"
	is "no iptables rules left" "" "$(iptables -S 2>/dev/null | grep openinit)"
	clean "off"
	;;
esac

if [ $fails -gt 0 ] && [ -n "${DEBUG:-}" ]; then
	echo "--- daemon log"; tail -n 25 $dir/daemon.log
	echo "--- openvpn log"; openinit logs 2>/dev/null | tail -n 25
	[ -s $dir/nm.log ] && { echo "--- nm"; tail -n 5 $dir/nm.log; }
	echo "--- server log"; tail -n 5 $dir/server.log
fi
exit $((fails > 0))
