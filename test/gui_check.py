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
    Adw.StyleManager.get_default().set_color_scheme(Adw.ColorScheme.FORCE_LIGHT)
    sleep(0.5)
    shot("7-light")
    home.power.button.emit("clicked")
    expect("disconnects", wait(lambda: w.state.get("status") == "disconnected"))
    expect("system proxy restored", wait(lambda: root.get_string("mode") == "none"))
    sleep(0.4)
    shot("8-off")


def go():
    try:
        scenario()
    except Exception:
        traceback.print_exc()
        fails.append("exception")
    a.quit()
    return False


a.connect_after("activate", lambda *_: GLib.idle_add(go))
a.run([])
sys.exit(bool(fails))
