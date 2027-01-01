import math

from gi.repository import Adw, Gdk, GLib, Gtk

CSS = """
window { font-family: "Vazirmatn", "Noto Sans Arabic", "Adwaita Sans", sans-serif; }
.power { border-radius: 9999px; min-width: 140px; min-height: 140px; padding: 0;
         background: var(--card-bg-color); box-shadow: 0 1px 3px var(--card-shade-color); }
.power:hover { background: color-mix(in srgb, currentColor 6%, var(--card-bg-color)); }
.power image { -gtk-icon-size: 48px; }
.power.on image { color: var(--success-color); }
.power.busy image { color: var(--accent-color); }
.power.blocked image { color: var(--error-color); }
.status { font-size: 1.5em; font-weight: 700; }
.lane { padding: 10px 14px; border-radius: 12px; }
.lane.vpn { background: color-mix(in srgb, var(--success-bg-color) 16%, transparent); }
.lane.direct { background: color-mix(in srgb, var(--accent-bg-color) 14%, transparent); }
.lane.off { background: color-mix(in srgb, currentColor 6%, transparent); }
.mono { font-family: monospace; font-size: 0.85em; }
.links, .links text { background: transparent; }
.qr { background: white; border-radius: 12px; padding: 12px; }
"""


def load_css():
    p = Gtk.CssProvider()
    p.load_from_string(CSS)
    Gtk.StyleContext.add_provider_for_display(Gdk.Display.get_default(), p, Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)


def named_color(widget, name):
    ok, c = widget.get_style_context().lookup_color(name)
    return c if ok else widget.get_color()


class PowerButton(Gtk.Overlay):
    """The connect button. The ring around it shows the state and moves only while something is pending."""

    def __init__(self, on_click):
        super().__init__(halign=Gtk.Align.CENTER)
        self.state, self.angle, self.tick = "off", 0.0, 0
        self.ring = Gtk.DrawingArea(content_width=174, content_height=174)
        self.ring.set_draw_func(self.draw)
        self.set_child(self.ring)
        self.button = Gtk.Button(icon_name="system-shutdown-symbolic", halign=Gtk.Align.CENTER, valign=Gtk.Align.CENTER)
        self.button.add_css_class("power")
        self.button.connect("clicked", lambda *_: on_click())
        self.add_overlay(self.button)

    def set_state(self, state, label):
        self.button.update_property([Gtk.AccessibleProperty.LABEL], [label])
        self.button.set_tooltip_text(label)
        if state == self.state:
            return
        for c in ("on", "busy", "blocked"):
            (self.button.add_css_class if c == state else self.button.remove_css_class)(c)
        self.state = state
        animate = state == "busy" and Adw.get_enable_animations(self)
        if animate and not self.tick:
            self.tick = self.ring.add_tick_callback(self.step)
        elif not animate and self.tick:
            self.ring.remove_tick_callback(self.tick)
            self.tick = 0
        self.ring.queue_draw()

    def step(self, _w, clock):
        self.angle = clock.get_frame_time() / 1e6 * 2.6 % (2 * math.pi)
        self.ring.queue_draw()
        return GLib.SOURCE_CONTINUE

    def draw(self, area, cr, w, h):
        r = min(w, h) / 2 - 5
        fg = area.get_color()
        cr.set_line_width(6)
        cr.set_line_cap(1)
        cr.set_source_rgba(fg.red, fg.green, fg.blue, 0.10)
        cr.arc(w / 2, h / 2, r, 0, 2 * math.pi)
        cr.stroke()
        if self.state == "off":
            return
        c = named_color(area, {"on": "success_color", "busy": "accent_color", "blocked": "error_color"}[self.state])
        cr.set_source_rgba(c.red, c.green, c.blue, 1)
        if self.state == "busy":
            cr.arc(w / 2, h / 2, r, self.angle, self.angle + 1.6)
        else:
            cr.arc(w / 2, h / 2, r, 0, 2 * math.pi)
        cr.stroke()


class Sparkline(Gtk.DrawingArea):
    """The last minute of download speed (filled) and upload speed (line). Time runs left to right."""
    N = 60

    def __init__(self):
        super().__init__(content_height=54, hexpand=True)
        self.set_direction(Gtk.TextDirection.LTR)
        self.clear()
        self.set_draw_func(self.draw)

    def clear(self):
        self.down, self.up = [0.0] * self.N, [0.0] * self.N
        self.queue_draw()

    def push(self, down, up):
        self.down = self.down[1:] + [down]
        self.up = self.up[1:] + [up]
        self.queue_draw()

    def draw(self, area, cr, w, h):
        top = max(max(self.down), max(self.up), 16 * 1024)

        def path(values):
            for i, v in enumerate(values):
                cr.line_to(i * w / (self.N - 1), h - 2 - v / top * (h - 6))
        d, u = named_color(area, "success_color"), named_color(area, "accent_color")
        path(self.down)
        cr.line_to(w, h)
        cr.line_to(0, h)
        cr.close_path()
        cr.set_source_rgba(d.red, d.green, d.blue, 0.18)
        cr.fill()
        cr.set_line_width(2)
        for values, c in ((self.down, d), (self.up, u)):
            path(values)
            cr.set_source_rgba(c.red, c.green, c.blue, 1)
            cr.stroke()


def icon_button(icon, tooltip, on_click, css="flat"):
    b = Gtk.Button(icon_name=icon, tooltip_text=tooltip, valign=Gtk.Align.CENTER)
    b.add_css_class(css)
    b.connect("clicked", lambda *_: on_click())
    return b


class ListGroup(Adw.PreferencesGroup):
    """A group whose dynamic rows can be replaced as a whole."""

    def __init__(self, **kw):
        super().__init__(**kw)
        self.rows, self.key = [], None

    def fill(self, key, rows):
        """rows is a function; it runs only when key changed."""
        if key == self.key:
            return
        self.key = key
        for r in self.rows:
            self.remove(r)
        self.rows = rows()
        for r in self.rows:
            self.add(r)
