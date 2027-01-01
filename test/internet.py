"""A tiny fake internet: web servers that report who called, and a DNS server that logs queries."""
import base64, http.server, os, socket, socketserver, ssl, struct, sys, threading

LOG = open(sys.argv[1], "a", buffering=1)
ZONE = {
    "site.ir": "217.218.1.1", "foreign.com": "93.184.216.34", "cdn.ir": "93.184.216.35",
    "forced.com": "217.218.1.2", "vpn.server.com": "198.51.100.1", "listed.com": "93.184.216.36",
    "sub.listed.com": "93.184.216.37", "printer.lan": "192.168.50.1",
    "www.gstatic.com": "93.184.216.34", "panel.com": "93.184.216.34",
}


class Web(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_GET(self):
        body = self.client_address[0].replace("::ffff:", "").encode()
        self.send_response(200)
        if self.path == "/sub/secret":  # a subscription; sys.argv[2] is its directory
            LOG.write("sub " + body.decode() + "\n")
            with open(os.path.join(sys.argv[2], "sub.txt"), "rb") as f:
                body = base64.b64encode(f.read())
            self.send_header("Subscription-Userinfo", "upload=1073741824; download=1073741824; total=10737418240; expire=1900000000")
            self.send_header("Profile-Title", "base64:" + base64.b64encode("سرورهای من".encode()).decode())
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    do_HEAD = do_GET

    def log_message(self, *a):
        pass


class V6(http.server.ThreadingHTTPServer):
    address_family = socket.AF_INET6


def answer(q, src):
    i, labels = 12, []
    while q[i]:
        labels.append(q[i + 1:i + 1 + q[i]].decode())
        i += q[i] + 1
    name, qtype = ".".join(labels).lower(), struct.unpack(">H", q[i + 1:i + 3])[0]
    LOG.write(f"{src} {name} {qtype}\n")
    question = q[12:i + 5]
    ip = ZONE.get(name)
    rcode = 0 if ip else 3
    rr = b""
    if ip and qtype == 1:
        rr = b"\xc0\x0c" + struct.pack(">HHIH", 1, 1, 60, 4) + socket.inet_aton(ip)
    elif ip and qtype == 28 and name not in ("vpn.server.com", "printer.lan"):
        rr = b"\xc0\x0c" + struct.pack(">HHIH", 28, 1, 60, 16) + socket.inet_pton(socket.AF_INET6, "2606:4700::2" if name.endswith(".ir") else "2606:4700::1")
    return q[:2] + struct.pack(">HHHHH", 0x8180 | rcode, 1, 1 if rr else 0, 0, 0) + question + rr


class DNS(socketserver.BaseRequestHandler):
    def handle(self):
        data, s = self.request
        s.sendto(answer(data, self.client_address[0]), self.client_address)


class Echo(socketserver.BaseRequestHandler):
    def handle(self):
        data, s = self.request
        s.sendto(self.client_address[0].encode() + b" " + data, self.client_address)


socketserver.ThreadingUDPServer.allow_reuse_address = True
servers = [http.server.ThreadingHTTPServer(("0.0.0.0", 80), Web), V6(("2606:4700::1", 80), Web)]
# One socket per address, so that answers come from the address that was asked.
for ip in ("192.168.50.1", "10.8.0.1", "8.8.8.8", "1.1.1.1"):
    servers.append(socketserver.ThreadingUDPServer((ip, 53), DNS))
servers.append(socketserver.ThreadingUDPServer(("93.184.216.34", 7), Echo))
if len(sys.argv) > 2:  # the web site that Reality servers hide behind
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(os.path.join(sys.argv[2], "site.pem"))
    context.set_alpn_protocols(["h2", "http/1.1"])
    site = http.server.ThreadingHTTPServer(("127.0.0.1", 8443), Web)
    site.socket = context.wrap_socket(site.socket, server_side=True, do_handshake_on_connect=False)
    site.handle_error = lambda *_: None
    servers.append(site)
for s in servers:
    threading.Thread(target=s.serve_forever, daemon=True).start()
print("ready", flush=True)
threading.Event().wait()
