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
    return "  •  ".join(x for x in (_("{} servers", num(len(servers))), usage_text(p)) if x)


def has_usage(p):
    return bool(p.get("usage") or p.get("total") or p.get("expires"))


def usage_text(p):
    """What the provider of a subscription reports about traffic and time."""
    parts, used, total = [], p.get("used", 0), p.get("total", 0)
    if total:
        parts += [_("{} of {} used", size(used), size(total)), _("{} left", size(max(0, total - used)))]
    elif p.get("usage"):
        parts.append(_("{} used, no limit", size(used)))
    if p.get("expires"):
        days = math.ceil((p["expires"] - time.time()) / 86400)
        parts.append(_("{} days left", num(days)) if days > 0 else _("expired"))
    return "  •  ".join(parts)


def checked_text(p):
    """When openinit last looked for a new version of the list."""
    t = time.localtime(p.get("updated", 0))
    today = time.strftime("%Y-%m-%d", t) == time.strftime("%Y-%m-%d")
    return _("Updates by itself, last checked: {}", ltr(num(time.strftime("%H:%M" if today else "%Y-%m-%d %H:%M", t))))


def show_usage(bar, p):
    """Shows on a progress bar how much of the traffic is used."""
    total = p.get("total", 0)
    part = min(1, p.get("used", 0) / total) if total else 0
    bar.set_visible(bool(total))
    bar.set_fraction(part)
    (bar.add_css_class if part > 0.9 else bar.remove_css_class)("error")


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
                ("document-edit-symbolic", _("HTTP or SOCKS server"), _("Enter the address, port and login yourself"), win.edit_proxy),
                ("document-open-symbolic", _("File"), _("An .ovpn file, a Clash file or a file with links"), win.choose_file)):
            row = Adw.ActionRow(title=title, subtitle=text, activatable=True)
            row.add_prefix(Gtk.Image(icon_name=icon))
            row.add_suffix(Gtk.Image(icon_name="go-next-symbolic"))
            row.connect("activated", lambda _r, f=f: (self.close(), f()))
            g.add(row)
        page.add(g)
        view.set_content(page)
        self.set_child(view)


class Form(Adw.Dialog):
    """Stays open until the action worked, so that nothing has to be typed twice."""

    def __init__(self, win, title, label, height):
        super().__init__(title=title, content_width=440, content_height=height)
        self.win, self.label = win, label
        view = Adw.ToolbarView()
        bar = Adw.HeaderBar(show_start_title_buttons=False, show_end_title_buttons=False)
        cancel = Gtk.Button(label=_("Cancel"))
        cancel.connect("clicked", lambda *_: self.close())
        self.button = Gtk.Button(label=label, css_classes=["suggested-action"])
        self.button.connect("clicked", lambda *_: self.add())
        bar.pack_start(cancel)
        bar.pack_end(self.button)
        view.add_top_bar(bar)
        self.page = Adw.PreferencesPage()
        self.problem = Gtk.Label(css_classes=["warning"], wrap=True, xalign=0, margin_top=12, visible=False, selectable=True)
        view.set_content(self.page)
        self.set_child(view)

    def run(self, method, signature, args, done, busy):
        self.button.set_sensitive(False)
        self.button.set_label(busy)
        self.problem.set_visible(False)

        def worked(*result):
            self.close()
            done(*result)

        def error(code, msg):
            self.button.set_sensitive(True)
            self.button.set_label(self.label)
            self.problem.set_label(explain(code, msg))
            self.problem.set_visible(True)
        self.win.client.call(method, signature, args, done=worked, error=error)


class ProxyForm(Form):
    """The details of an HTTP or SOCKS server, for a new one or to change p."""
    KINDS = ("socks5", "http", "https")

    def __init__(self, win, p=None):
        super().__init__(win, _("Edit server") if p else _("Add an HTTP or SOCKS server"), _("Save") if p else _("Add"), 600)
        self.p = p
        m = (p or {}).get("manual") or {}
        g = Adw.PreferencesGroup()
        self.kind = Adw.ComboRow(title=_("Type"), model=Gtk.StringList.new(["SOCKS5", "HTTP", _("HTTPS (encrypted HTTP proxy)")]))
        self.kind.set_selected(2 if m.get("tls") else self.KINDS.index(m.get("type", "socks5")))
        self.server = Adw.EntryRow(title=_("Address"), text=m.get("server", ""), input_purpose=Gtk.InputPurpose.URL)
        self.port = Adw.EntryRow(title=_("Port"), text=str(m.get("port", "")), input_purpose=Gtk.InputPurpose.DIGITS)
        self.insecure = Adw.SwitchRow(title=_("Accept any certificate (not safe)"), active=bool(m.get("insecure")), visible=bool(m.get("tls")))
        self.kind.connect("notify::selected", lambda r, _p: self.insecure.set_visible(r.get_selected() == 2))
        for row in (self.kind, self.server, self.port, self.insecure):
            g.add(row)
        self.page.add(g)
        g = Adw.PreferencesGroup()
        self.user = Adw.EntryRow(title=_("Username (optional)"), text=m.get("username", ""))
        self.password = Adw.PasswordEntryRow(title=_("New password (empty keeps the old one)") if p and p["has_password"] else _("Password (optional)"))
        self.name = Adw.EntryRow(title=_("Name (optional)"), text=p["name"] if p else "")
        for row in (self.user, self.password, self.name):
            g.add(row)
        for row in (self.server, self.port, self.user, self.password, self.name):
            row.connect("entry-activated", lambda *_: self.add())
        g.add(self.problem)
        self.page.add(g)
        self.set_focus(self.server)

    def add(self):
        if not self.server.get_text().strip() or not self.button.get_sensitive():
            return
        kind, port = self.KINDS[self.kind.get_selected()], self.port.get_text().strip()
        details = {"type": "http" if kind == "https" else kind, "tls": kind == "https",
                   "insecure": kind == "https" and self.insecure.get_active(), "server": self.server.get_text().strip(),
                   "port": int(port) if port.isdecimal() else 0, "username": self.user.get_text().strip(), "password": self.password.get_text()}
        self.run("SaveProxyServer", "sss", (self.p["id"] if self.p else "", self.name.get_text().strip(), json.dumps(details)),
                 lambda s: None if self.p else self.win.added([json.loads(s)]), _("Checking…"))


class ListForm(Form):
    """A whole list of apps or sites as text, to paste, change or empty it at once."""

    def __init__(self, win, key, title):
        super().__init__(win, title, _("Save"), 560)
        self.key = key
        apps = key.endswith("_apps")
        g = Adw.PreferencesGroup(description=_("One per line: the process name, such as firefox, or the full path. Put dir: before the path of a folder for all programs in it.")
                                 if apps else _("One site per line, or separated by commas or spaces. Subdomains are included."))
        self.input = Gtk.TextView(wrap_mode=Gtk.WrapMode.CHAR, top_margin=10, bottom_margin=10, left_margin=12,
                                  right_margin=12, accepts_tab=False, css_classes=["mono", "links"])
        self.input.set_direction(Gtk.TextDirection.LTR)
        self.input.get_buffer().set_text("\n".join(m.removeprefix("name:") if apps else m for m in win.settings[key]))
        g.add(Gtk.ScrolledWindow(child=self.input, min_content_height=260, max_content_height=340, propagate_natural_height=True,
                                 css_classes=["card"], overflow=Gtk.Overflow.HIDDEN))
        g.add(self.problem)
        self.page.add(g)
        self.set_focus(self.input)

    def add(self):
        if not self.button.get_sensitive():
            return
        b = self.input.get_buffer()
        self.run("EditList", "sss", (self.key, "set", b.get_text(b.get_start_iter(), b.get_end_iter(), False)),
                 lambda *_args: self.win.toast(_("List saved")), _("Checking…"))


class AddLinks(Form):
    """Takes the address of a subscription, or links of single servers."""

    def __init__(self, win, subscription):
        super().__init__(win, _("Add a subscription") if subscription else _("Add a single server"), _("Add"), 360 if subscription else 540)
        self.subscription = subscription
        page = self.page
        g = Adw.PreferencesGroup()
        if subscription:
            self.input = Adw.EntryRow(title=_("Subscription address"), input_purpose=Gtk.InputPurpose.URL)
            self.input.connect("entry-activated", lambda *_: self.add())
            g.add(self.input)
        else:
            manual = Adw.PreferencesGroup()
            row = Adw.ActionRow(title=_("HTTP or SOCKS server"), subtitle=_("Enter the address, port and login yourself"), activatable=True)
            row.add_prefix(Gtk.Image(icon_name="list-add-symbolic"))
            row.connect("activated", lambda *_: (self.close(), win.edit_proxy()))
            manual.add(row)
            page.add(manual)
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
        g.add(self.problem)
        page.add(g)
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
        self.run("AddSubscription" if self.subscription else "AddServers", "ss", (text, self.name.get_text().strip()),
                 lambda s: self.win.added([json.loads(s)] if self.subscription else json.loads(s)),
                 _("Downloading…") if self.subscription else _("Checking…"))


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
        self.usage = Gtk.ProgressBar(visible=False)
        box.append(self.usage)
        tools = Gtk.Box(spacing=8, homogeneous=True)
        self.test = Gtk.Button(label=_("Test the speed"))
        self.test.connect("clicked", lambda *_: self.run_test())
        self.update = Gtk.Button(label=_("Update the list"))
        self.update.connect("clicked", lambda b: win.update_subscription(pid, b))
        tools.append(self.test)
        tools.append(self.update)
        box.append(tools)
        self.checked = Gtk.Label(css_classes=["dim-label", "caption"], wrap=True, xalign=0)
        box.append(self.checked)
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
        show_usage(self.usage, p)
        self.update.set_visible(p["online"])
        self.checked.set_visible(p["online"] and bool(p.get("updated")))
        self.checked.set_label(checked_text(p))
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
