"""Behind the test server: a web page, a UDP echo and a name server for *.test."""
import http.server
import socket
import ssl
import sys
import threading


class Page(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"via vpn\n")

    def log_message(self, *_):
        pass


if len(sys.argv) > 1:
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(sys.argv[1])
    context.set_alpn_protocols(["h2", "http/1.1"])
    site = http.server.ThreadingHTTPServer(("127.0.0.1", 8443), Page)
    site.socket = context.wrap_socket(site.socket, server_side=True, do_handshake_on_connect=False)
    site.handle_error = lambda *_: None
    site.serve_forever()


def udp(addr, answer):
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.bind(addr)
    while True:
        data, peer = s.recvfrom(4096)
        if out := answer(data):
            s.sendto(out, peer)


def dns(q):
    """Answers A questions for *.test with the web page; everything else does not exist."""
    i, name = 12, []
    while q[i]:
        name.append(q[i + 1:i + 1 + q[i]].decode())
        i += q[i] + 1
    question, qtype = q[12:i + 5], int.from_bytes(q[i + 1:i + 3], "big")
    known = name[-1:] == ["test"]
    hit = known and qtype == 1
    head = q[:2] + (b"\x81\x80" if known else b"\x81\x83") + b"\0\x01" + (b"\0\x01" if hit else b"\0\0") + b"\0\0\0\0"
    return head + question + (b"\xc0\x0c\0\x01\0\x01\0\0\0\x3c\0\x04" + socket.inet_aton("203.0.113.80") if hit else b"")


threading.Thread(target=udp, args=(("203.0.113.80", 9999), lambda d: b"vpn:" + d), daemon=True).start()
threading.Thread(target=udp, args=(("203.0.113.53", 53), dns), daemon=True).start()
http.server.ThreadingHTTPServer(("203.0.113.80", 80), Page).serve_forever()
