"""Writes an Xray server config with the usual kinds of inbounds, and share links for them.

usage: v2ray.py XRAY DIR SERVER_IP [EXIT_IP|only:NETWORK]    (DIR gets xray.json, links.txt, clash.yaml, site.pem)
"""
import base64, json, os, re, subprocess, sys
from urllib.parse import quote, urlencode

xray, out, ip = sys.argv[1:4]
exit_ip = sys.argv[4] if len(sys.argv) > 4 else ""
uid = "b831381d-6324-4d53-ad4f-8cda48b30811"
sni = "www.example.com"


def run(*a):
    return subprocess.run(a, check=True, capture_output=True, text=True).stdout


pair = [line.split(":", 1)[1].strip() for line in run(xray, "x25519").splitlines() if ":" in line]
private, public = pair[0], pair[1]
pem = os.path.join(out, "site.pem")
subprocess.run(["openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes", "-days", "9",
                "-keyout", pem + ".key", "-out", pem + ".crt", "-subj", "/CN=" + sni, "-addext", "subjectAltName=DNS:" + sni],
               check=True, capture_output=True)
with open(pem, "w") as f:
    f.write(open(pem + ".key").read() + open(pem + ".crt").read())

tls = {"security": "tls", "tlsSettings": {"certificates": [{"certificateFile": pem + ".crt", "keyFile": pem + ".key"}]}}
reality = {"security": "reality", "realitySettings": {"dest": "127.0.0.1:8443", "serverNames": [sni], "privateKey": private, "shortIds": ["0123abcd"]}}
rq = {"security": "reality", "pbk": public, "sid": "0123abcd", "sni": sni, "fp": "chrome"}
tq = {"security": "tls", "sni": sni, "allowInsecure": "1", "insecure": "1", "fp": "chrome"}
inbounds, links = [], []


def add(port, proto, settings, stream, link):
    inbounds.append({"listen": ip, "port": port, "protocol": proto, "settings": settings, "streamSettings": stream})
    links.append(link)


def vless(port, name, stream, query, flow=""):
    client = {"id": uid, "email": name}
    if flow:
        client["flow"], query = flow, {**query, "flow": flow}
    add(port, "vless", {"clients": [client], "decryption": "none"}, stream,
        f"vless://{uid}@{ip}:{port}?{urlencode({'encryption': 'none', **query})}#{quote(name)}")


def vmess(port, name, stream, **q):
    d = {"v": "2", "ps": name, "add": ip, "port": str(port), "id": uid, "aid": "0", "scy": "auto", "net": "tcp", "type": "none", "host": "", "path": "", "tls": "", **q}
    add(port, "vmess", {"clients": [{"id": uid}]}, stream, "vmess://" + base64.b64encode(json.dumps(d).encode()).decode())


ws = {"network": "ws", "wsSettings": {"path": "/ws"}}
xhttp = {"network": "xhttp", "xhttpSettings": {"path": "/x", "mode": "auto"}}
grpc = {"network": "grpc", "grpcSettings": {"serviceName": "g"}}
vless(2001, "Reality Vision", {"network": "raw", **reality}, {"type": "tcp", **rq}, "xtls-rprx-vision")
vless(2002, "Reality XHTTP", {**xhttp, **reality}, {"type": "xhttp", "path": "/x", "mode": "auto", **rq})
vless(2003, "Reality gRPC", {**grpc, **reality}, {"type": "grpc", "serviceName": "g", **rq})
vless(2004, "TLS WebSocket", {**ws, **tls}, {"type": "ws", "path": "/ws", "host": sni, **tq})
vless(2005, "TLS XHTTP", {**xhttp, **tls}, {"type": "xhttp", "path": "/x", "host": sni, "mode": "packet-up", "alpn": "h2", **tq})
vless(2006, "TLS HTTPUpgrade", {"network": "httpupgrade", "httpupgradeSettings": {"path": "/u"}, **tls}, {"type": "httpupgrade", "path": "/u", "host": sni, **tq})
vless(2007, "Plain WebSocket", ws, {"type": "ws", "path": "/ws", "security": "none"})
vless(2008, "Plain TCP سرور ایران", {"network": "raw"}, {"type": "tcp", "security": "none"})
vmess(2011, "VMess WebSocket TLS", {**ws, **tls}, net="ws", path="/ws", host=sni, tls="tls", sni=sni, allowInsecure="1", insecure="1")
vmess(2012, "VMess TCP", {"network": "raw"})
add(2021, "trojan", {"clients": [{"password": "pass word"}]}, {"network": "raw", **tls}, f"trojan://{quote('pass word')}@{ip}:2021?{urlencode({'type': 'tcp', **tq})}#Trojan")
add(2022, "shadowsocks", {"method": "aes-256-gcm", "password": "secret", "network": "tcp,udp"}, {},
    "ss://" + base64.urlsafe_b64encode(b"aes-256-gcm:secret").decode().rstrip("=") + f"@{ip}:2022#Shadowsocks")

# Plain proxies, which have no share link.
inbounds.append({"listen": ip, "port": 2031, "protocol": "socks", "settings": {"auth": "password", "accounts": [{"user": "ali", "pass": "p:w"}], "udp": True, "ip": ip}})
inbounds.append({"listen": ip, "port": 2032, "protocol": "http", "settings": {"accounts": [{"user": "ali", "pass": "p:w"}]}})

config = {"log": {"loglevel": "warning"}, "inbounds": inbounds,
          # Web sites see this address, which tells the test which way was taken.
          "outbounds": [{"protocol": "freedom", "sendThrough": exit_ip} if exit_ip else {"protocol": "freedom"}]}
if exit_ip.startswith("only:"):
    # Nothing but one network and the pages that openinit tests servers with.
    config["outbounds"] = [{"protocol": "blackhole"}, {"protocol": "freedom", "tag": "out", "settings": {"finalRules": [{"action": "allow"}]}}]
    config["routing"] = {"rules": [{"ip": [exit_ip[5:]], "outboundTag": "out"},
                                   {"domain": ["full:www.gstatic.com", "full:cp.cloudflare.com"], "outboundTag": "out"}]}
with open(os.path.join(out, "xray.json"), "w") as f:
    json.dump(config, f, indent=1)
with open(os.path.join(out, "links.txt"), "w") as f:
    f.write("\n".join(links) + "\n")
with open(os.path.join(out, "clash.yaml"), "w") as f:
    f.write(f"""port: 7890
mode: rule
proxies:
  - {{name: "Clash VMess", type: vmess, server: {ip}, port: 2012, uuid: {uid}, alterId: 0, cipher: auto, udp: true}}
  - {{name: "Clash SS", type: ss, server: {ip}, port: 2022, cipher: aes-256-gcm, password: secret}}
  - {{name: "Sneaky direct", type: direct}}
rules:
  - MATCH,DIRECT
""")
