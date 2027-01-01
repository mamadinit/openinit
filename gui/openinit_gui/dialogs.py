"""Adding V2Ray servers and choosing one from a list."""
import json
import math
import time

from gi.repository import Adw, GLib, Gtk

from .client import explain
from .i18n import _, ltr, num, size

SCHEMES = ("vless://", "vmess://", "trojan://", "ss://", "ssr://", "hysteria://", "hysteria2://", "hy2://", "tuic://", "anytls://")


def delay(server):
    ms = server.get("delay", 0)
    return _("{} ms", num(ms)) if ms > 0 else _("no answer") if ms < 0 else ""


def describe(p):
    """The line below the name of a profile."""
    servers = p.get("servers") or []
    if p["kind"] == "server":
        return "  •  ".join(x for x in (servers[0]["type"] if servers else "", ltr(p["server"]), delay(servers[0]) if servers else "") if x)
    if p["kind"] != "subscription":
        return ltr(p["server"])
    parts = [_("{} servers", num(len(servers)))]
    if p.get("total"):
        parts.append(_("{} of {} used", size(p.get("used", 0)), size(p["total"])))
    if p.get("expires"):
        days = math.ceil((p["expires"] - time.time()) / 86400)
        parts.append(_("{} days left", num(days)) if days > 0 else _("expired"))
    return "  •  ".join(parts)


def rank(server):
    """Answering servers first, the fastest on top."""
    ms = server.get("delay", 0)
    return ms if ms > 0 else 2_000_000 if ms < 0 else 1_000_000


class AddDialog(Adw.Dialog):
    """Asks what kind of config to add."""

    def __init__(self, win):
        super().__init__(title=_("Add a config"), content_width=400)
        view, page, g = Adw.ToolbarView(), Adw.PreferencesPage(), Adw.PreferencesGroup()
        view.add_top_bar(Adw.HeaderBar())
        for icon, title, text, f in (
                ("view-list-symbolic", _("Subscription"), _("The address of a list of V2Ray servers"), lambda: win.add_links(True)),
                ("insert-link-symbolic", _("Single server"), _("One or more links, such as vless:// or vmess://"), lambda: win.add_links(False)),
                ("document-open-symbolic", _("File"), _("An .ovpn file, a Clash file or a file with links"), win.choose_file)):
            row = Adw.ActionRow(title=title, subtitle=text, activatable=True)
            row.add_prefix(Gtk.Image(icon_name=icon))
            row.add_suffix(Gtk.Image(icon_name="go-next-symbolic"))
            row.connect("activated", lambda _r, f=f: (self.close(), f()))
            g.add(row)
        page.add(g)
        view.set_content(page)
        self.set_child(view)


class AddLinks(Adw.Dialog):
    """Takes the address of a subscription, or links of single servers.

    It stays open until that worked, so that nothing has to be typed twice."""

    def __init__(self, win, subscription):
        super().__init__(title=_("Add a subscription") if subscription else _("Add a single server"), content_width=440,
                         content_height=360 if subscription else 470)
        self.win, self.subscription = win, subscription
        view = Adw.ToolbarView()
        bar = Adw.HeaderBar(show_start_title_buttons=False, show_end_title_buttons=False)
        cancel = Gtk.Button(label=_("Cancel"))
        cancel.connect("clicked", lambda *_: self.close())
        self.button = Gtk.Button(label=_("Add"), css_classes=["suggested-action"])
        self.button.connect("clicked", lambda *_: self.add())
        bar.pack_start(cancel)
        bar.pack_end(self.button)
        view.add_top_bar(bar)
        page = Adw.PreferencesPage()
        g = Adw.PreferencesGroup()
        if subscription:
            self.input = Adw.EntryRow(title=_("Subscription address"), input_purpose=Gtk.InputPurpose.URL)
            self.input.connect("entry-activated", lambda *_: self.add())
            g.add(self.input)
        else:
            g.set_title(_("Server links, one per line"))
            self.input = Gtk.TextView(wrap_mode=Gtk.WrapMode.CHAR, top_margin=10, bottom_margin=10, left_margin=12,
                                      right_margin=12, accepts_tab=False, css_classes=["mono", "links"])
            self.input.set_direction(Gtk.TextDirection.LTR)
            g.add(Gtk.ScrolledWindow(child=self.input, min_content_height=120, max_content_height=260,
                                     propagate_natural_height=True, css_classes=["card"], overflow=Gtk.Overflow.HIDDEN))
        page.add(g)
        g = Adw.PreferencesGroup()
        self.name = Adw.EntryRow(title=_("Name (optional)"))
        self.name.connect("entry-activated", lambda *_: self.add())
        g.add(self.name)
        self.problem = Gtk.Label(css_classes=["warning"], wrap=True, xalign=0, margin_top=12, visible=False, selectable=True)
        g.add(self.problem)
        page.add(g)
        view.set_content(page)
        self.set_child(view)
        self.set_focus(self.input)
        win.get_clipboard().read_text_async(None, self.pasted)

    def get(self):
        if self.subscription:
            return self.input.get_text().strip()
        b = self.input.get_buffer()
        return b.get_text(b.get_start_iter(), b.get_end_iter(), False).strip()

    def set(self, text):
        self.input.set_text(text) if self.subscription else self.input.get_buffer().set_text(text)

    def pasted(self, clipboard, res):
        """Most people come here with the link already copied."""
        try:
            text = (clipboard.read_text_finish(res) or "").strip()
        except GLib.Error:
            return
        fits = text.startswith(("https://", "http://")) and len(text.split()) == 1 if self.subscription else text.startswith(SCHEMES)
        if fits and not self.get():
            self.set(text)

    def add(self):
        text = self.get()
        if not text or not self.button.get_sensitive():
            return
        self.button.set_sensitive(False)
        self.button.set_label(_("Downloading…") if self.subscription else _("Checking…"))
        self.problem.set_visible(False)

        def done(s):
            r = json.loads(s)
            self.close()
            self.win.added([r] if self.subscription else r)

        def error(code, msg):
            self.button.set_sensitive(True)
            self.button.set_label(_("Add"))
            self.problem.set_label(explain(code, msg))
            self.problem.set_visible(True)
        self.win.client.call("AddSubscription" if self.subscription else "AddServers", "ss",
                             (text, self.name.get_text().strip()), done=done, error=error)


class ServersDialog(Adw.Dialog):
    """The servers of a subscription: choose one, test them, update the list."""

    def __init__(self, win, pid):
        super().__init__(content_width=460, content_height=640)
        self.win, self.pid, self.key = win, pid, None
        view = Adw.ToolbarView()
        bar = Adw.HeaderBar()
        self.heading = Adw.WindowTitle()
        bar.set_title_widget(self.heading)
        view.add_top_bar(bar)
        box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10, margin_top=6, margin_bottom=16, margin_start=14, margin_end=14)
        tools = Gtk.Box(spacing=8, homogeneous=True)
        self.test = Gtk.Button(label=_("Test the speed"))
        self.test.connect("clicked", lambda *_: self.run_test())
        self.update = Gtk.Button(label=_("Update the list"))
        self.update.connect("clicked", lambda b: win.update_subscription(pid, b))
        tools.append(self.test)
        tools.append(self.update)
        box.append(tools)
        self.search = Gtk.SearchEntry(placeholder_text=_("Search"))
        self.search.connect("search-changed", lambda *_: self.list.invalidate_filter())
        box.append(self.search)
        self.list = Gtk.ListBox(selection_mode=Gtk.SelectionMode.NONE, css_classes=["boxed-list"], valign=Gtk.Align.START)
        self.list.set_filter_func(lambda r: r.server == "" or self.search.get_text().lower() in r.server.lower())
        self.list.connect("row-activated", lambda _l, r: win.call("SelectServer", "ss", (pid, r.server)))
        box.append(Gtk.ScrolledWindow(child=self.list, vexpand=True, hscrollbar_policy=Gtk.PolicyType.NEVER))
        view.set_content(box)
        self.set_child(view)
        self.refresh()

    def run_test(self):
        self.test.set_sensitive(False)
        self.test.set_label(_("Testing…"))

        def done(*_args):
            self.test.set_sensitive(True)
            self.test.set_label(_("Test the speed"))
        self.win.test_servers(self.pid, done, done)

    def refresh(self):
        p = next((p for p in self.win.profiles if p["id"] == self.pid), None)
        if not p:
            self.close()
            return
        st = self.win.state
        now = st.get("server", "") if st.get("status") == "connected" and st.get("profile_id") == self.pid else ""
        if (p, now) == self.key:
            return
        self.key = (p, now)
        servers = p.get("servers") or []
        self.heading.set_title(p["name"])
        self.heading.set_subtitle(describe(p))
        self.update.set_visible(p["online"])
        self.search.set_visible(len(servers) > 8)
        self.list.remove_all()
        first = None

        def add(server, title, subtitle, suffix=None):
            nonlocal first
            row = Adw.ActionRow(title=GLib.markup_escape_text(title), subtitle=GLib.markup_escape_text(subtitle), activatable=True)
            row.server = server
            check = Gtk.CheckButton(active=p["selected"] == server, can_target=False, can_focus=False, valign=Gtk.Align.CENTER)
            if first:
                check.set_group(first)
            first = first or check
            row.add_prefix(check)
            if suffix:
                row.add_suffix(suffix)
            self.list.append(row)
        add("", _("The fastest"), _("Now: {}", ltr(now)) if now and not p["selected"] else _("Chosen automatically"))
        for s in sorted(servers, key=rank):
            ms = s.get("delay", 0)
            add(s["name"], ltr(s["name"]), s["type"],
                Gtk.Label(label=delay(s), css_classes=["numeric", "success" if 0 < ms < 400 else "dim-label" if ms <= 0 else "body"]))
