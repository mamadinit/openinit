"""Drives the real window against the real daemon and saves a picture of every page."""
import pathlib
import sys
import traceback

sys.path.insert(0, str(pathlib.Path(__file__).parent.parent / "gui"))
from openinit_gui import app  # noqa: E402
from gi.repository import Adw, Gio, GLib, Graphene, Gtk  # noqa: E402

out, ovpn = pathlib.Path(sys.argv[1]), sys.argv[2]
a = app.App()
fails = []
sys.excepthook = lambda *e: (fails.append(str(e[1])), traceback.print_exception(*e))


def shot(name):
    w = a.win
    w.toasts.dismiss_all()
    sleep(0.5)
    p = Gtk.WidgetPaintable.new(w)
    s = Gtk.Snapshot()
    p.snapshot(s, w.get_width(), w.get_height())
    node = s.to_node()
    r = Graphene.Rect().init(0, 0, w.get_width(), w.get_height())
    w.get_native().get_renderer().render_texture(node, r).save_to_png(str(out / f"{name}.png"))


def expect(what, ok):
    print("  ok   " if ok else "  FAIL ", what)
    if not ok:
        fails.append(what)


def wait(cond, sec=10):
    loop, left = GLib.MainContext.default(), [sec * 20]
    t = GLib.timeout_add(50, lambda: left.__setitem__(0, left[0] - 1) or True)
    while left[0] > 0 and not cond():
        loop.iteration(True)
    GLib.source_remove(t)
    return cond()


def sleep(s):
    wait(lambda: False, s)


def scenario():
    w = a.win
    expect("daemon found", wait(lambda: w.settings and w.root.get_visible_child_name() == "main"))
    home, routing, hotspot, profiles = w.pages
    sleep(0.4)
    shot("1-empty")
    w.import_files([Gio.File.new_for_path(ovpn)])
    expect("imported", wait(lambda: len(w.profiles) == 1 and w.settings["last_profile"]))
    home.power.button.emit("clicked")
    expect("connects from the button", wait(lambda: w.state.get("status") == "connected"))
    for _ in range(3):
        Gio.Subprocess.new(["curl", "-4", "-s", "-o", "/dev/null", "http://foreign.com"], Gio.SubprocessFlags.NONE)
        sleep(1.1)
    expect("traffic is counted", home.last and home.last[1] > 0 and home.last[2] > 0)
    shot("2-connected")
    routing.iran.set_active(False)
    expect("Iran switch reaches the daemon", wait(lambda: w.settings["iran_direct"] is False))
    routing.iran.set_active(True)
    wait(lambda: w.settings["iran_direct"])
    e = Gtk.Entry(text="https://aparat.com/x")
    routing.add_domain(e, "direct_domains")
    expect("domain added", wait(lambda: w.settings["direct_domains"] == ["aparat.com"]))
    w.local.set("apps", {"/usr/bin/curl": {"name": "Curl", "icon": "utilities-terminal"}})
    w.call("EditList", "sss", ("exclude_apps", "add", "/usr/bin/curl"))
    wait(lambda: w.settings["exclude_apps"])
    routing.edit_list("vpn_domains", "List")
    d = w.get_visible_dialog()
    d.input.get_buffer().set_text("one.com\nnot*valid, two.org")
    d.add()
    expect("a wrong entry of a list is explained", wait(lambda: d.problem.get_visible()) and "not*valid" in d.problem.get_label())
    d.input.get_buffer().set_text("one.com\ntwo.org three.net")
    d.add()
    expect("list saved", wait(lambda: len(w.settings["vpn_domains"]) == 3 and not w.get_visible_dialog()))
    w.stack.set_visible_child_name("routing")
    sleep(0.6)
    shot("3-routing")
    w.stack.set_visible_child_name("hotspot")
    hotspot.on.set_active(True)
    expect("hotspot on", wait(lambda: w.state.get("hotspot") and hotspot.pending is None))
    sleep(0.8)
    expect("QR drawn", hotspot.qr.get_paintable() is not None)
    shot("4-hotspot")
    w.stack.set_visible_child_name("profiles")
    sleep(0.6)
    shot("5-settings")
    w.stack.set_visible_child_name("home")
    home.mode.set_active_name("proxy")
    wait(lambda: w.settings["mode"] == "proxy")
    home.system.set_active(True)
    root = w.sysproxy.root
    expect("system proxy set", wait(lambda: root.get_string("mode") == "manual" and
                                    root.get_child("socks").get_int("port") == 1080))
    sleep(0.5)
    shot("6-proxy")
    w.close()
    sleep(0.5)
    expect("the close button keeps the window", a.win in a.get_windows())
    w.present()
    home.mode.set_active_name("both")
    expect("tunnel and proxy at once", wait(lambda: w.settings["mode"] == "both" and w.state.get("status") == "connected" and home.proxy.get_visible()))
    expect("no system proxy next to the tunnel", wait(lambda: root.get_string("mode") == "none"))
    home.mode.set_active_name("proxy")
    wait(lambda: root.get_string("mode") == "manual")
    Adw.StyleManager.get_default().set_color_scheme(Adw.ColorScheme.FORCE_LIGHT)
    sleep(0.5)
    shot("7-light")
    home.power.button.emit("clicked")
    expect("disconnects", wait(lambda: w.state.get("status") == "disconnected"))
    expect("system proxy restored", wait(lambda: root.get_string("mode") == "none"))
    sleep(0.4)
    shot("8-off")


def find(widget, test):
    """The first widget below this one that passes the test."""
    c = widget.get_first_child()
    while c:
        r = c if test(c) else find(c, test)
        if r:
            return r
        c = c.get_next_sibling()
    return None


def v2ray():
    w = a.win
    expect("daemon found", wait(lambda: w.settings and w.root.get_visible_child_name() == "main"))
    home, _routing, _hotspot, profiles = w.pages
    links = pathlib.Path(ovpn).read_text(encoding="utf-8").split()
    sleep(0.3)
    home.power.button.emit("clicked")
    sleep(0.6)
    shot("1-add")
    w.get_visible_dialog().close()
    sleep(0.5)

    w.add_links(True)
    d = w.get_visible_dialog()
    d.set(links[0])
    d.add()
    expect("a wrong kind of link is explained", wait(lambda: d.problem.get_visible()))
    sleep(0.3)
    shot("2-subscription")
    d.set("http://panel.com/sub/secret")
    d.name.set_text("My servers")
    d.add()
    expect("subscription added", wait(lambda: len(w.profiles) == 1 and len(w.profiles[0]["servers"]) == 6 and not w.get_visible_dialog()))
    sub = w.profiles[0]

    def current():
        return next(p for p in w.profiles if p["id"] == sub["id"])
    w.add_links(False)
    d = w.get_visible_dialog()
    d.set("\n".join(links[4:6]))
    sleep(0.5)
    shot("3-links")
    d.add()
    expect("two single servers added", wait(lambda: len(w.profiles) == 3))
    w.edit_proxy()
    d = w.get_visible_dialog()
    d.server.set_text("198.51.100.1")
    d.port.set_text("2031")
    d.user.set_text("ali")
    d.password.set_text("p:w")
    d.name.set_text("My SOCKS")
    sleep(0.5)
    shot("3-proxy")
    d.add()
    expect("SOCKS server added by hand", wait(lambda: any(p.get("manual") for p in w.profiles)))
    w.patch({"last_profile": sub["id"]})
    wait(lambda: w.settings["last_profile"] == sub["id"])
    sleep(0.3)
    expect("server row is shown", home.server.get_visible())
    home.power.button.emit("clicked")
    expect("connects", wait(lambda: w.state.get("status") == "connected"))
    expect("no address is shown", "10." not in home.detail.get_label() and "198." not in home.detail.get_label())
    shot("4-connected")

    home.server.emit("activated")
    wait(lambda: w.servers_dialog)
    w.servers_dialog.test.emit("clicked")
    expect("all servers tested", wait(lambda: sum(s["delay"] > 0 for s in current()["servers"]) == 4
                                      and w.servers_dialog.test.get_sensitive(), 15))
    sleep(0.3)
    shot("5-servers")
    row = find(w.servers_dialog.list, lambda c: getattr(c, "server", None) == "Shadowsocks")
    w.servers_dialog.list.emit("row-activated", row)
    expect("another server is used", wait(lambda: w.state.get("server") == "Shadowsocks" and w.state["status"] == "connected"))
    w.servers_dialog.update.emit("clicked")
    sleep(1.5)
    expect("list updated", current()["selected"] == "Shadowsocks" and w.servers_dialog.update.get_sensitive())
    w.servers_dialog.close()
    w.stack.set_visible_child_name("profiles")
    sleep(0.6)
    shot("6-settings")
    single = next(p for p in w.profiles if p["kind"] == "server")
    button = find(profiles.lists["server"], lambda c: isinstance(c, Gtk.Button) and c.get_icon_name() == "network-transmit-receive-symbolic")
    button.emit("clicked")
    expect("single server tested", wait(lambda: any(s["delay"] > 0 for p in w.profiles if p["kind"] == "server" for s in p["servers"]), 15))
    w.connect_profile(single["id"])
    expect("switches to a single server", wait(lambda: w.state.get("profile_id") == single["id"] and w.state["status"] == "connected"))
    w.call("Disconnect")
    expect("disconnects", wait(lambda: w.state.get("status") == "disconnected"))


def go():
    try:
        v2ray() if ovpn.endswith("links.txt") else scenario()
    except Exception:
        traceback.print_exc()
        fails.append("exception")
    a.quit()
    return False


a.connect_after("activate", lambda *_: GLib.idle_add(go))
a.run([])
sys.exit(bool(fails))
