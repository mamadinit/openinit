"""Talks to the openinit daemon and holds small helpers shared by the pages."""
import json
import os
import pathlib

from gi.repository import Gio, GLib

from .i18n import _, ltr

BUS, PATH, IFACE = "org.openinit.Daemon", "/org/openinit/Daemon", "org.openinit.Daemon1"

ERRORS = {
    "auth_failed": "The username or password was not accepted.",
    "no_profile": "Choose a config first.",
    "busy": "This config is in use. Disconnect first.",
    "proxy_port": "Another program uses this proxy port. Choose a different one.",
    "dns_port": "Another program uses the internal DNS port.",
    "denied": "You are not allowed to control the VPN.",
    "download": "The list could not be downloaded. Check your connection.",
    "openvpn": "The connection to the server failed.",
    "network": "The network could not be set up.",
    "config": "This config file is not valid.",
    "hotspot": "The hotspot did not start.",
    "apps": "The app rules could not be applied.",
    "v2ray": "The connection to the server failed.",
    "is_subscription": "This is the address of a subscription. Add it as a subscription.",
    "is_server": "This is the link of a single server. Add it as a single server.",
    "bad_link": "This link cannot be used.",
    "bad_subscription": "This address does not lead to a list of servers.",
    "proxy_host": "This computer does not have the address that is set as the proxy host.",
    "bad_proxy": "These server details cannot be used.",
    "bad_list": "Some entries cannot be used.",
}
# These codes cover many causes, so the original message is shown as well.
WITH_DETAIL = {"openvpn", "network", "config", "hotspot", "denied", "apps", "v2ray", "bad_link", "bad_subscription", "download",
               "bad_proxy", "bad_list"}

STEPS = {
    "RESOLVE": "Finding the server", "WAIT": "Waiting for the server", "AUTH": "Signing in", "TCP_CONNECT": "Reaching the server",
    "GET_CONFIG": "Getting settings", "ASSIGN_IP": "Getting an address", "ADD_ROUTES": "Setting up routes",
    "RECONNECTING": "Trying again",
}


def explain(code, detail=""):
    if code not in ERRORS:
        return detail or _("Unknown error")
    text = _(ERRORS[code])
    return f"{text}\n{ltr(detail)}" if detail and code in WITH_DETAIL else text


class Client:
    def __init__(self, on_change, on_presence):
        self.on_change, self.on_presence = on_change, on_presence
        self.bus = Gio.bus_get_sync(Gio.BusType.SYSTEM)
        self.bus.signal_subscribe(BUS, IFACE, "Changed", PATH, None, Gio.DBusSignalFlags.NONE,
                                  lambda *a: on_change(a[5].unpack()[0]))
        # AUTO_START lets systemd bring the service up if it is only installed.
        Gio.bus_watch_name_on_connection(self.bus, BUS, Gio.BusNameWatcherFlags.AUTO_START,
                                         lambda *a: on_presence(True), lambda *a: on_presence(False))

    def call(self, method, signature="", args=(), done=None, error=None):
        def finish(bus, res):
            try:
                out = bus.call_finish(res).unpack()
            except GLib.Error as e:
                if error:
                    name = Gio.DBusError.get_remote_error(e) or ""
                    Gio.DBusError.strip_remote_error(e)
                    code = name.rsplit(".", 1)[-1] if name.startswith("org.openinit.Error.") else "internal"
                    error(code, e.message)
                return
            if done:
                done(*out)
        self.bus.call(BUS, PATH, IFACE, method, GLib.Variant(f"({signature})", args), None,
                      Gio.DBusCallFlags.NONE, 180_000, None, finish)

    def get(self, method, done):
        self.call(method, done=lambda s: done(json.loads(s)))


class LocalState:
    """Per-user preferences that the daemon has no business knowing."""

    def __init__(self):
        self.file = pathlib.Path(GLib.get_user_config_dir()) / "openinit" / "gui.json"
        try:
            self.data = json.loads(self.file.read_text())
        except (OSError, ValueError):
            self.data = {}

    def get(self, key, default=None):
        return self.data.get(key, default)

    def set(self, key, value):
        self.data[key] = value
        self.file.parent.mkdir(parents=True, exist_ok=True)
        tmp = self.file.with_suffix(".tmp")
        tmp.write_text(json.dumps(self.data, ensure_ascii=False, indent=1))
        os.replace(tmp, self.file)


def local_host(host):
    """Where programs on this computer reach a proxy that listens on host."""
    return "127.0.0.1" if host in ("", "0.0.0.0", "::", None) else host


def join(host, port):
    return f"[{host}]:{port}" if ":" in host else f"{host}:{port}"


class SystemProxy:
    """Points GNOME's proxy settings at openinit, and puts the old ones back."""
    IGNORE = ["localhost", "127.0.0.0/8", "::1", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "*.local"]

    def __init__(self, local):
        self.local = local
        schema = Gio.SettingsSchemaSource.get_default()
        self.root = Gio.Settings.new("org.gnome.system.proxy") \
            if schema and schema.lookup("org.gnome.system.proxy", True) else None

    @property
    def available(self):
        return self.root is not None

    @property
    def applied(self):
        return self.local.get("proxy_backup") is not None

    def _parts(self):
        return [(k, self.root.get_child(k)) for k in ("http", "https", "socks")]

    def apply(self, host, port):
        if not self.root:
            return
        if not self.applied:
            self.local.set("proxy_backup", {
                "mode": self.root.get_string("mode"), "ignore": self.root.get_strv("ignore-hosts"),
                **{k: [s.get_string("host"), s.get_int("port")] for k, s in self._parts()}})
        for _, s in self._parts():
            s.set_string("host", local_host(host))
            s.set_int("port", port)
        self.root.set_strv("ignore-hosts", self.IGNORE)
        self.root.set_string("mode", "manual")

    def revert(self):
        old = self.local.get("proxy_backup")
        if not self.root or old is None:
            return
        self.root.set_string("mode", old["mode"])
        self.root.set_strv("ignore-hosts", old["ignore"])
        for k, s in self._parts():
            s.set_string("host", old[k][0])
            s.set_int("port", old[k][1])
        self.local.set("proxy_backup", None)
        Gio.Settings.sync()
