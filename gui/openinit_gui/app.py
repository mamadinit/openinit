import json
import sys

import gi

gi.require_version("Gtk", "4.0")
gi.require_version("Adw", "1")
from gi.repository import Adw, Gdk, Gio, GLib, Gtk  # noqa: E402

from . import i18n  # noqa: E402
from .client import Client, LocalState, SystemProxy, explain  # noqa: E402
from .i18n import _, num  # noqa: E402
from .dialogs import AddDialog, AddLinks, ProxyForm, ServersDialog  # noqa: E402
from .pages import ACTIVE, HomePage, HotspotPage, ProfilesPage, RoutingPage  # noqa: E402
from .widgets import load_css  # noqa: E402

APP_ID = "org.openinit.App"


class Window(Adw.ApplicationWindow):
    def __init__(self, app):
        super().__init__(application=app, title="openinit", default_width=460, default_height=780,
                         width_request=360, height_request=420)
        self.state, self.settings, self.profiles = {}, {}, []
        self.servers_dialog, self.leaving = None, False
        self.auth_dialog, self.present_now, self.queued = None, False, False
        self.local = LocalState()
        self.sysproxy = SystemProxy(self.local)

        self.stack = Adw.ViewStack(enable_transitions=True)
        self.pages = []
        for name, title, icon, cls in (("home", _("Home"), "go-home-symbolic", HomePage),
                                       ("routing", _("Routing"), "network-workgroup-symbolic", RoutingPage),
                                       ("hotspot", _("Hotspot"), "network-wireless-hotspot-symbolic", HotspotPage),
                                       ("profiles", _("Settings"), "emblem-system-symbolic", ProfilesPage)):
            page = cls(self)
            self.pages.append(page)
            self.stack.add_titled_with_icon(page, name, title, icon)
        self.missing = Adw.StatusPage(icon_name="network-offline-symbolic", title=_("The openinit service is not running"),
                                      description=_("Run this command in a terminal:"))
        cmd = Gtk.Button(label="sudo systemctl enable --now openinitd", halign=Gtk.Align.CENTER, css_classes=["pill", "mono"],
                         tooltip_text=_("Copy"))
        cmd.connect("clicked", lambda b: (self.get_clipboard().set(b.get_label()), self.toast(_("Copied"))))
        self.missing.set_child(cmd)

        self.root = Gtk.Stack(transition_type=Gtk.StackTransitionType.CROSSFADE)
        self.root.add_named(Gtk.Box(), "wait")
        self.root.add_named(self.stack, "main")
        self.root.add_named(self.missing, "missing")

        view = Adw.ToolbarView()
        view.add_top_bar(Adw.HeaderBar(title_widget=Adw.WindowTitle(title="openinit")))
        self.bar = Adw.ViewSwitcherBar(stack=self.stack, reveal=True)
        view.add_bottom_bar(self.bar)
        view.set_content(self.root)
        self.toasts = Adw.ToastOverlay(child=view)
        self.set_content(self.toasts)

        drop = Gtk.DropTarget.new(Gdk.FileList, Gdk.DragAction.COPY)
        drop.connect("drop", lambda _t, files, *_: self.import_files(files.get_files()) or True)
        self.add_controller(drop)
        self.connect("close-request", self.closing)

        self.client = Client(self.changed, self.presence)
        GLib.timeout_add_seconds(1, self.tick)

    # -- data --

    def presence(self, on):
        self.present_now = on
        self.bar.set_reveal(on)
        if on:
            self.reload_all()
        else:
            self.state = {}
            self.root.set_visible_child_name("missing")
            self.sync_proxy()

    def changed(self, _kind):
        # Several signals often arrive together; read once.
        if not self.queued:
            self.queued = True
            GLib.timeout_add(60, self.reload_all)

    def reload_all(self):
        self.queued = False

        def got_state(st):
            self.state = st
            self.client.get("GetSettings", got_settings)

        def got_settings(se):
            self.settings = se
            self.client.get("ListProfiles", got_profiles)

        def got_profiles(profiles):
            self.profiles = profiles
            for p in self.pages:
                p.refresh()
            if self.servers_dialog:
                self.servers_dialog.refresh()
            self.root.set_visible_child_name("main")
            self.sync_proxy()
            self.sync_auth()
        self.client.get("GetState", got_state)
        return GLib.SOURCE_REMOVE

    def tick(self):
        if self.present_now and self.settings and self.is_visible():
            if self.state.get("status") in ("connected", "reconnecting"):
                self.client.get("GetState", self.pages[0].update_traffic)
            if self.state.get("hotspot") and self.stack.get_visible_child_name() == "hotspot":
                self.pages[2].poll()
        return GLib.SOURCE_CONTINUE

    # -- actions --

    def toast(self, text):
        self.toasts.add_toast(Adw.Toast(title=GLib.markup_escape_text(text), timeout=4))

    def error(self, code, message):
        if code in ("internal", "invalid", "denied") and not message:
            message = code
        d = Adw.AlertDialog(heading=_("That did not work"), body=explain(code, message))
        d.add_response("ok", _("OK"))
        d.present(self)

    def call(self, method, signature="", args=(), done=None, error=None):
        def failed(code, msg):
            (error or self.error)(code, msg)
            self.reload_all()
        self.client.call(method, signature, args, done=done, error=failed)

    def patch(self, values):
        self.call("UpdateSettings", "s", (json.dumps(values),))

    def connect_profile(self, pid):
        self.call("Connect", "s", (pid,))

    # -- adding --

    def add_any(self):
        AddDialog(self).present(self)

    def add_links(self, subscription):
        AddLinks(self, subscription).present(self)

    def edit_proxy(self, p=None):
        ProxyForm(self, p).present(self)

    def show_servers(self, pid):
        if not self.servers_dialog:
            self.servers_dialog = ServersDialog(self, pid)
            self.servers_dialog.connect("closed", lambda *_: setattr(self, "servers_dialog", None))
            self.servers_dialog.present(self)

    def update_subscription(self, pid, button=None):
        if button:
            button.set_sensitive(False)

        def done(s):
            if button:
                button.set_sensitive(True)
            self.toast(_("List updated, {} servers", num(len(json.loads(s)["servers"]))))

        def error(code, msg):
            if button:
                button.set_sensitive(True)
            self.error(code, msg)
        self.call("UpdateSubscription", "s", (pid,), done=done, error=error)

    def test_servers(self, pid, done, error=None):
        def failed(code, msg):
            if error:
                error()
            self.error(code, msg)
        self.call("TestServers", "s", (pid,), done=lambda s: done(json.loads(s)), error=failed)

    def added(self, profiles):
        if self.state.get("status") == "disconnected":
            self.patch({"last_profile": profiles[0]["id"]})
        self.toast(_("“{}” added", profiles[0]["name"]) if len(profiles) == 1 else _("{} servers added", num(len(profiles))))

    def choose_file(self):
        f = Gtk.FileFilter(name=_("Config files"))
        for p in ("*.ovpn", "*.conf", "*.yaml", "*.yml", "*.txt"):
            f.add_pattern(p)
        filters = Gio.ListStore.new(Gtk.FileFilter)
        filters.append(f)
        d = Gtk.FileDialog(title=_("Choose a config file"), filters=filters)

        def done(dialog, res):
            try:
                self.import_files(list(dialog.open_multiple_finish(res)))
            except GLib.Error:
                pass  # cancelled
        d.open_multiple(self, None, done)

    def import_files(self, files):
        for f in files:
            path = f.get_path()
            if not path:
                self.toast(_("Only files on this computer can be added"))
                continue
            # The command-line client reads keys next to the config as this user.
            p = Gio.Subprocess.new(["openinit", "import", "--json", path],
                                   Gio.SubprocessFlags.STDOUT_PIPE | Gio.SubprocessFlags.STDERR_PIPE)
            p.communicate_utf8_async(None, None, self.imported)

    def imported(self, p, res):
        _ok, out, err = p.communicate_utf8_finish(res)
        if not p.get_successful():
            self.error("config", err.strip().removeprefix("openinit: "))
            return
        r = json.loads(out)
        if self.state.get("status") == "disconnected":
            self.patch({"last_profile": r["profile"]["id"]})
        self.toast(_("“{}” added", r["profile"]["name"]) if r["added"] == 1 else _("{} servers added", num(r["added"])))
        if r["warnings"]:
            self.toast(_("Unsafe options in the file were ignored"))

    # -- login --

    def sync_auth(self):
        req = self.state.get("auth")
        if not req or self.auth_dialog:
            return
        d = Adw.AlertDialog(heading=_("Sign in to the VPN"), body=_("The previous username or password was not accepted.") if req["failed"] else "")
        g = Adw.PreferencesGroup()
        user, pw = Adw.EntryRow(title=_("Username"), text=req["username"]), Adw.PasswordEntryRow(
            title=_("Password") if req["type"] == "Auth" else _("Private key password"))
        otp = Adw.EntryRow(title=GLib.markup_escape_text(req["challenge"] or _("Code")))
        keep = Adw.SwitchRow(title=_("Remember"))
        if req["type"] == "Auth":
            g.add(user)
        g.add(pw)
        g.add(otp if req["challenge"] else keep)
        d.set_extra_child(g)
        d.add_response("cancel", _("Cancel"))
        d.add_response("ok", _("Sign in"))
        d.set_response_appearance("ok", Adw.ResponseAppearance.SUGGESTED)
        d.set_default_response("ok")
        d.set_focus(pw if req["username"] else user)

        def done(_d, response):
            self.auth_dialog = None
            if response == "ok":
                self.call("SubmitAuth", "sssb", (user.get_text(), pw.get_text(), otp.get_text(), keep.get_active()))
            elif self.state.get("auth"):
                self.call("Disconnect")
        d.connect("response", done)
        self.auth_dialog = d
        d.present(self)

    # -- system proxy --

    def set_system_proxy(self, on):
        self.local.set("system_proxy", on)
        self.sync_proxy()

    def sync_proxy(self):
        want = self.local.get("system_proxy") and self.settings.get("mode") == "proxy" and \
            self.state.get("status") in ("connected", "reconnecting", "blocked")
        if want:
            self.sysproxy.apply(self.settings["proxy_host"], self.settings["proxy_port"])
        elif self.sysproxy.applied:
            self.sysproxy.revert()
        if self.leaving and not self.sysproxy.applied:
            self.get_application().quit()

    # -- closing --

    def closing(self, *_args):
        """The close button only minimizes; there is an exit in the settings."""
        self.minimize()
        return True

    def quit(self):
        if self.state.get("status") not in ACTIVE:
            self.leave()
            return
        self.present()
        d = Adw.AlertDialog(heading=_("Exit openinit?"), body=_("The VPN is on. It can stay on without this window."))
        d.add_response("cancel", _("Cancel"))
        d.add_response("keep", _("Exit, keep the VPN"))
        d.add_response("off", _("Disconnect and exit"))
        d.set_response_appearance("off", Adw.ResponseAppearance.SUGGESTED)

        def done(_d, response):
            if response == "keep":
                self.leave()
            elif response == "off":
                self.call("Disconnect", done=self.leave)
        d.connect("response", done)
        d.present(self)

    def leave(self):
        # Someone has to undo the system proxy when the VPN stops, so stay
        # around in the background while the VPN is on and it is set.
        if self.sysproxy.applied and self.state.get("status") in ACTIVE:
            self.leaving = True
            self.set_visible(False)
            self.reload_all()
        else:
            self.get_application().quit()


class App(Adw.Application):
    def __init__(self):
        super().__init__(application_id=APP_ID, flags=Gio.ApplicationFlags.HANDLES_OPEN)
        self.win = None

    def do_startup(self):
        Adw.Application.do_startup(self)
        i18n.setup(LocalState().get("lang"))
        load_css()
        quit_action = Gio.SimpleAction.new("quit", None)
        quit_action.connect("activate", lambda *_: self.win and self.win.quit())
        self.add_action(quit_action)
        self.set_accels_for_action("app.quit", ["<Control>q"])

    def do_activate(self):
        if not self.win or self.win not in self.get_windows():
            self.win = Window(self)
        self.win.leaving = False
        self.win.present()

    def do_open(self, files, _n, _hint):
        self.do_activate()
        self.win.import_files(files)


def main():
    GLib.set_prgname(APP_ID)
    GLib.set_application_name("openinit")
    return App().run(sys.argv)
