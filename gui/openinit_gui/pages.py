import json
import shlex
import subprocess
import time

from gi.repository import Adw, Gdk, Gio, GLib, Gtk, Pango

from .client import STEPS, explain, join, local_host
from .dialogs import ListForm, describe, has_usage, show_usage, usage_text
from .i18n import _, ltr, num, size
from .widgets import ListGroup, PowerButton, Sparkline, icon_button

# Long lists are shown in part; the editor has all of it.
SHOWN = 40
ACTIVE = ("connecting", "auth", "connected", "reconnecting", "blocked")


class Page(Adw.Bin):
    def __init__(self, win):
        super().__init__()
        self.win, self.loading = win, False
        self.box = Adw.PreferencesPage()
        self.set_child(self.box)

    def group(self, title="", description="", cls=Adw.PreferencesGroup):
        g = cls(title=title, description=description)
        self.box.add(g)
        return g

    def switch(self, group, title, subtitle, key, invert=False):
        """A switch bound to a boolean daemon setting."""
        row = Adw.SwitchRow(title=title, subtitle=subtitle)
        group.add(row)
        row.key, row.invert = key, invert
        row.connect("notify::active", lambda r, _: self.loading or self.win.patch({key: r.get_active() != invert}))
        return row

    def load(self, f):
        self.loading = True
        try:
            f()
        finally:
            self.loading = False


class HomePage(Page):
    def __init__(self, win):
        super().__init__(win)
        self.ids, self.last = [], None

        top = self.group()
        col = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
        top.add(col)
        self.power = PowerButton(self.toggle)
        col.append(self.power)
        self.title = Gtk.Label(css_classes=["status"], margin_top=10)
        self.detail = Gtk.Label(css_classes=["dim-label"], wrap=True, justify=Gtk.Justification.CENTER,
                                wrap_mode=Pango.WrapMode.WORD_CHAR, max_width_chars=44)
        self.problem = Gtk.Label(css_classes=["caption", "warning"], wrap=True, justify=Gtk.Justification.CENTER,
                                 wrap_mode=Pango.WrapMode.WORD_CHAR, max_width_chars=44, visible=False)
        for w in (self.title, self.detail, self.problem):
            col.append(w)

        self.traffic = self.group()
        card = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8, css_classes=["card"])
        inner = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8, margin_top=12, margin_bottom=12,
                        margin_start=14, margin_end=14)
        card.append(inner)
        line = Gtk.Box(homogeneous=True)
        self.down, self.up = (Gtk.Label(xalign=x, use_markup=True) for x in (0, 1))
        line.append(self.down)
        line.append(self.up)
        inner.append(line)
        self.spark = Sparkline()
        inner.append(self.spark)
        self.traffic.add(card)

        g = self.group()
        self.profile = Adw.ComboRow(title=_("Config"))
        self.profile.connect("notify::selected", self.pick)
        self.profile.add_suffix(icon_button("list-add-symbolic", _("Add a config"), win.add_any))
        g.add(self.profile)
        self.server = Adw.ActionRow(title=_("Server"), activatable=True)
        self.server.add_suffix(Gtk.Image(icon_name="go-next-symbolic"))
        self.server.connect("activated", lambda *_: win.show_servers(self.chosen["id"]))
        g.add(self.server)
        self.usage = Adw.ActionRow(title=_("Data used"))
        self.usage_bar = Gtk.ProgressBar(valign=Gtk.Align.CENTER, width_request=90)
        self.usage.add_suffix(self.usage_bar)
        g.add(self.usage)
        self.add_profile = Adw.ButtonRow(title=_("Add a config"), start_icon_name="list-add-symbolic")
        self.add_profile.add_css_class("suggested-action")
        self.add_profile.connect("activated", lambda *_: win.add_any())
        g.add(self.add_profile)

        mode_row = Adw.ActionRow(title=_("Mode"))
        self.mode_row = mode_row
        self.mode = Adw.ToggleGroup(valign=Gtk.Align.CENTER)
        self.mode.add(Adw.Toggle(name="tunnel", label=_("Tunnel")))
        self.mode.add(Adw.Toggle(name="proxy", label=_("Proxy")))
        self.mode.add(Adw.Toggle(name="both", label=_("Both")))
        self.mode.connect("notify::active-name", lambda t, _: self.loading or win.patch({"mode": t.get_active_name()}))
        mode_row.add_suffix(self.mode)
        g.add(mode_row)
        self.proxy = Adw.ActionRow(title=_("Proxy address"), subtitle="", subtitle_selectable=True)
        self.proxy.add_suffix(icon_button("edit-copy-symbolic", _("Copy the address"), lambda: self.copy(self.address)))
        g.add(self.proxy)
        self.lan, self.address, self.lan_addresses = Adw.ActionRow(title=_("Proxy address for other devices"), subtitle_selectable=True), "", []
        self.lan.add_suffix(icon_button("edit-copy-symbolic", _("Copy the address"), lambda: self.copy(self.lan_addresses[0])))
        g.add(self.lan)
        self.system = Adw.SwitchRow(title=_("System proxy"),
                                    subtitle=_("Browsers and most programs use this proxy automatically"))
        self.system.connect("notify::active", lambda r, _: self.loading or win.set_system_proxy(r.get_active()))
        g.add(self.system)

        g = self.group(_("Where traffic goes"))
        lanes = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
        g.add(lanes)
        self.lanes = []
        for name in (_("Foreign sites and apps"), _("Iranian sites")):
            lane = Gtk.Box(spacing=10, css_classes=["lane"])
            lane.append(Gtk.Label(label=name, xalign=0, hexpand=True, ellipsize=Pango.EllipsizeMode.END))
            lane.icon = Gtk.Image()
            lane.value = Gtk.Label(css_classes=["heading"])
            lane.append(lane.icon)
            lane.append(lane.value)
            lanes.append(lane)
            self.lanes.append(lane)

    def toggle(self):
        if self.win.state.get("status") in ACTIVE:
            self.win.call("Disconnect")
        elif not self.ids:
            self.win.add_any()
        else:
            self.win.connect_profile(self.ids[max(0, self.profile.get_selected())])

    def pick(self, *_):
        i = self.profile.get_selected()
        if self.loading or i >= len(self.ids):
            return
        if self.win.state.get("status") in ("connected", "reconnecting", "connecting"):
            self.win.connect_profile(self.ids[i])
        else:
            self.win.patch({"last_profile": self.ids[i]})

    def copy(self, address):
        self.win.get_clipboard().set(address)
        self.win.toast(_("Address copied"))

    def refresh(self):
        self.load(self._refresh)

    def _refresh(self):
        st, se, profiles = self.win.state, self.win.settings, self.win.profiles
        status = st.get("status", "disconnected")
        ids = [p["id"] for p in profiles]
        names = [p["name"] for p in profiles]
        if (ids, names) != (self.ids, getattr(self, "names", None)):
            self.ids, self.names = ids, names
            self.profile.set_model(Gtk.StringList.new(names))
        want = st.get("profile_id") if status in ACTIVE else se.get("last_profile")
        if want in ids:
            self.profile.set_selected(ids.index(want))
        self.profile.set_visible(bool(ids))
        self.add_profile.set_visible(not ids)
        self.chosen = next((p for p in profiles if p["id"] == want), profiles[0] if profiles else None)
        listed_servers = bool(self.chosen) and self.chosen["kind"] == "subscription"
        self.server.set_visible(listed_servers)
        if listed_servers:
            self.server.set_subtitle(ltr(GLib.markup_escape_text(self.chosen["selected"])) or _("The fastest, chosen automatically"))

        self.usage.set_visible(listed_servers and has_usage(self.chosen))
        if listed_servers:
            self.usage.set_subtitle(usage_text(self.chosen))
            show_usage(self.usage_bar, self.chosen)

        proxy, both = se.get("mode") == "proxy", se.get("mode") == "both"
        self.mode.set_active_name(se.get("mode", "tunnel"))
        self.mode_row.set_subtitle(_("Only programs that are set to use the proxy") if proxy else
                                   _("All traffic of this computer, plus a proxy port") if both else _("All traffic of this computer"))
        self.address = join(local_host(se.get("proxy_host")), se.get("proxy_port"))
        self.proxy.set_visible(proxy or both)
        self.proxy.set_subtitle(ltr(self.address) + " — SOCKS5, HTTP")
        self.lan_addresses = [x for x in (join(a, se.get("proxy_port")) for a in st.get("proxy_lan") or []) if x != self.address]
        self.lan.set_visible(bool(self.lan_addresses) and (proxy or both))
        self.lan.set_subtitle("  •  ".join(ltr(a) for a in self.lan_addresses))
        self.system.set_visible(proxy and self.win.sysproxy.available)
        self.system.set_active(bool(self.win.local.get("system_proxy")))

        title, detail, look, action = {
            "connected": (_("Connected"), "", "on", _("Disconnect")),
            "connecting": (_("Connecting…"), _(STEPS.get(st.get("step"), "")), "busy", _("Cancel")),
            "auth": (_("Waiting for your login"), _("Enter your username and password"), "busy", _("Cancel")),
            "reconnecting": (_("Reconnecting…"), _("VPN traffic is paused until the connection is back"), "busy", _("Disconnect")),
            "disconnecting": (_("Disconnecting…"), "", "busy", _("Please wait")),
            "blocked": (_("The VPN stopped"), _("Traffic stays blocked so that nothing leaks. Press the button to open the internet again."), "blocked", _("Open the internet")),
        }.get(status, (_("Disconnected"), _("Press the button to connect") if ids else _("Add a config to begin"), "off", _("Connect")))
        if status == "disconnected" and st.get("error_code"):
            title, detail = _("Could not connect"), explain(st["error_code"], st.get("error", ""))
        if status == "connected":
            detail = _("Server {}", ltr(st.get("server")))
            if st.get("ip"):
                detail += "  •  " + _("Address {}", ltr(st["ip"]))
            if st.get("other_vpn"):
                detail += "\n" + _("Another VPN ({}) is active too. “Direct” traffic goes through it.", ltr(st["other_vpn"]))
        self.title.set_label(title)
        self.detail.set_label(detail)
        self.power.set_state(look, action)
        problem = st.get("last_problem", "") if status in ("connecting", "reconnecting") else ""
        self.problem.set_label(ltr(problem))
        self.problem.set_visible(bool(problem))
        self.update_traffic(st)

        on = status in ("connected", "reconnecting", "blocked")
        listed = se.get("split") == "listed" and not proxy
        foreign = ("off", _("Direct")) if not on else ("vpn", _("Selected only")) if listed else \
            ("vpn", _("Proxy")) if proxy else ("vpn", "VPN")
        iran = ("off", _("Direct")) if not on else ("direct", _("Direct")) if se.get("iran_direct") or listed else ("vpn", "VPN")
        for lane, (cls, text) in zip(self.lanes, (foreign, iran)):
            lane.set_css_classes(["lane", cls])
            lane.value.set_label(text)
            lane.icon.set_from_icon_name("channel-secure-symbolic" if cls == "vpn" else "network-wired-symbolic")

    def update_traffic(self, st):
        on = st.get("status") in ("connected", "reconnecting")
        self.traffic.set_visible(on)
        if not on:
            self.last = None
            self.spark.clear()
            return
        now = time.monotonic()
        if self.last and now - self.last[0] < 0.9:
            return
        if self.last:
            dt = now - self.last[0]
            d, u = max(0, st["rx"] - self.last[1]) / dt, max(0, st["tx"] - self.last[2]) / dt
            self.spark.push(d, u)
            for label, name, rate, total in ((self.down, _("Down"), d, st["rx"]), (self.up, _("Up"), u, st["tx"])):
                label.set_markup(f"{name} <b>{size(rate)}</b>{_('/s')}\n<small>{_('{} in total', size(total))}</small>")
        else:
            self.down.set_markup(_("Down") + "\n<small> </small>")
            self.up.set_markup(_("Up") + "\n<small> </small>")
        self.last = (now, st["rx"], st["tx"])


class RoutingPage(Page):
    def __init__(self, win):
        super().__init__(win)
        g = self.group(_("Iranian sites"))
        self.iran = self.switch(g, _("Open without the VPN"), _(".ir domains and every address inside Iran"), "iran_direct")
        self.update = Adw.ActionRow(title=_("Iran address list"), subtitle=_("Refresh it if a site is recognised wrongly"))
        self.update_button = Gtk.Button(label=_("Update"), valign=Gtk.Align.CENTER)
        self.update_button.connect("clicked", self.update_lists)
        self.update.add_suffix(self.update_button)
        g.add(self.update)

        g = self.group(_("Apps"))
        self.split = Adw.ComboRow(title=_("What uses the VPN"), use_subtitle=False,
                                  model=Gtk.StringList.new([_("Everything except selected apps"), _("Only selected apps and sites")]))
        self.split.connect("notify::selected", lambda r, _: self.loading or
                           win.patch({"split": ("all", "listed")[r.get_selected()]}))
        g.add(self.split)
        self.apps = self.group(cls=ListGroup)
        buttons = Gtk.Box()
        buttons.append(icon_button("document-edit-symbolic", _("Edit as a list"), lambda: self.edit_list(self.app_key(), self.apps.get_title())))
        buttons.append(icon_button("list-add-symbolic", _("Add an app"), self.add_app))
        self.apps.set_header_suffix(buttons)
        self.note = self.group()
        self.note.set_description(_("App rules have no effect in proxy mode. Set the proxy in each program instead."))

        self.domains = {}
        for key, title, text in (("direct_domains", _("Sites that bypass the VPN"), _("Subdomains are included")),
                                 ("vpn_domains", _("Sites that always use the VPN"), _("Even if they are Iranian"))):
            g = self.group(title, text, ListGroup)
            g.set_header_suffix(icon_button("document-edit-symbolic", _("Edit as a list"), lambda key=key, title=title: self.edit_list(key, title)))
            entry = Adw.EntryRow(title=_("Add a site, e.g. example.com"), show_apply_button=True,
                                 input_purpose=Gtk.InputPurpose.URL)
            entry.connect("apply", self.add_domain, key)
            g.add(entry)
            self.domains[key] = g

    def update_lists(self, *_args):
        self.update_button.set_sensitive(False)

        def done(n):
            self.update_button.set_sensitive(True)
            self.win.toast(_("{} address ranges received", num(n)))

        def error(code, msg):
            self.update_button.set_sensitive(True)
            self.win.error(code, msg)
        self.win.client.call("UpdateLists", done=done, error=error)

    def add_domain(self, entry, key):
        text = entry.get_text().strip()
        if text:
            self.win.call("EditList", "sss", (key, "add", text), done=lambda: entry.set_text(""),
                          error=lambda c, m: self.win.toast(_("This is not a valid site name")))

    def app_key(self):
        return "include_apps" if self.win.settings.get("split") == "listed" else "exclude_apps"

    def edit_list(self, key, title):
        ListForm(self.win, key, title).present(self.win)

    def more(self, key, title):
        """A row for the entries that are not shown."""
        n = len(self.win.settings[key]) - SHOWN
        if n <= 0:
            return []
        row = Adw.ActionRow(title=_("{} more", num(n)), activatable=True)
        row.add_suffix(Gtk.Image(icon_name="go-next-symbolic"))
        row.connect("activated", lambda *_: self.edit_list(key, title))
        return [row]

    def add_app(self):
        AppChooser(self.win, self.app_key()).present(self.win)

    def refresh(self):
        self.load(self._refresh)

    def _refresh(self):
        se = self.win.settings
        self.iran.set_active(se["iran_direct"])
        self.split.set_selected(int(se["split"] == "listed"))
        self.note.set_visible(se["mode"] == "proxy")
        key = self.app_key()
        self.apps.set_title(_("Only these apps use the VPN") if key == "include_apps" else _("These apps bypass the VPN"))
        known = self.win.local.get("apps", {})

        def app_rows():
            rows = []
            for m in se[key][:SHOWN]:
                row = Adw.ActionRow(title=GLib.markup_escape_text(known.get(m, {}).get("name") or m.split(":")[-1].split("/")[-1]),
                                    subtitle=ltr(GLib.markup_escape_text(m)))
                icon = Gtk.Image(pixel_size=32)
                g = known.get(m, {}).get("icon")
                try:
                    icon.set_from_gicon(Gio.Icon.new_for_string(g))
                except (GLib.Error, TypeError):
                    icon.set_from_icon_name("application-x-executable")
                row.add_prefix(icon)
                row.add_suffix(icon_button("user-trash-symbolic", _("Remove"), lambda m=m: self.win.call("EditList", "sss", (key, "remove", m))))
                rows.append(row)
            if not rows:
                rows.append(Adw.ActionRow(title=_("No apps selected yet"), css_classes=["dim-label"]))
            return rows + self.more(key, self.apps.get_title())
        self.apps.fill([key, se[key], sorted(known)], app_rows)

        for k, g in self.domains.items():
            def rows(k=k, g=g):
                out = []
                for d in se[k][:SHOWN]:
                    row = Adw.ActionRow(title=ltr(d))
                    row.add_suffix(icon_button("user-trash-symbolic", _("Remove"), lambda d=d: self.win.call("EditList", "sss", (k, "remove", d))))
                    out.append(row)
                return out + self.more(k, g.get_title())
            g.fill(se[k], rows)


def launch_command(info):
    """The program a desktop entry really starts, or a flatpak matcher."""
    if fid := info.get_string("X-Flatpak"):
        return f"flatpak:{fid}"
    try:
        words = shlex.split(info.get_commandline() or "")
    except ValueError:
        return None
    while words and (words[0].rsplit("/", 1)[-1] == "env" or "=" in words[0] or words[0].startswith("-")):
        words.pop(0)
    return words[0] if words else None


class AppChooser(Adw.Dialog):
    def __init__(self, win, key):
        super().__init__(title=_("Choose an app"), content_width=420, content_height=560)
        self.win, self.key = win, key
        view = Adw.ToolbarView()
        view.add_top_bar(Adw.HeaderBar())
        search = Gtk.SearchEntry(placeholder_text=_("Search"), margin_start=12, margin_end=12, margin_bottom=8)
        view.add_top_bar(search)
        lst = Gtk.ListBox(css_classes=["boxed-list"], valign=Gtk.Align.START, selection_mode=Gtk.SelectionMode.NONE,
                          margin_start=12, margin_end=12, margin_top=4, margin_bottom=12)
        lst.set_placeholder(Gtk.Label(label=_("No app found"), margin_top=24, margin_bottom=24))
        for info in sorted((a for a in Gio.AppInfo.get_all() if a.should_show()), key=lambda a: a.get_name().lower()):
            row = Adw.ActionRow(title=GLib.markup_escape_text(info.get_name()), activatable=True)
            row.info = info
            img = Gtk.Image(pixel_size=32)
            img.set_from_gicon(info.get_icon() or Gio.ThemedIcon.new("application-x-executable"))
            row.add_prefix(img)
            row.connect("activated", self.chosen)
            lst.append(row)
        lst.set_filter_func(lambda r: search.get_text().lower() in f"{r.info.get_name()} {r.info.get_id()}".lower())
        search.connect("search-changed", lambda *_: lst.invalidate_filter())
        view.set_content(Gtk.ScrolledWindow(child=lst, vexpand=True, hscrollbar_policy=Gtk.PolicyType.NEVER))
        self.set_child(view)
        self.set_focus(search)

    def chosen(self, row):
        command = launch_command(row.info)
        if not command:
            self.win.toast(_("The program file of this app was not found"))
            return

        def resolved(matcher):
            apps = dict(self.win.local.get("apps", {}))
            icon = row.info.get_icon()
            apps[matcher] = {"name": row.info.get_name(), "icon": icon.to_string() if icon else None}
            self.win.local.set("apps", apps)
            self.win.call("EditList", "sss", (self.key, "add", matcher))
            self.close()
        self.win.client.call("ResolveApp", "s", (command,), done=resolved,
                             error=lambda c, m: self.win.toast(_("The program file of this app was not found")))


class HotspotPage(Page):
    def __init__(self, win):
        super().__init__(win)
        g = self.group()
        self.on = Adw.SwitchRow(title=_("Hotspot"), subtitle=_("Share this computer's internet over Wi-Fi"))
        self.on.connect("notify::active", self.toggle)
        g.add(self.on)
        self.busy = Adw.Spinner(visible=False)
        self.on.add_suffix(self.busy)
        self.via = Adw.SwitchRow(title=_("Connected devices use the VPN"), subtitle=_("The rule for Iranian sites applies to them too"))
        self.via.connect("notify::active", lambda r, _: self.loading or win.patch({"hotspot": {"via_vpn": r.get_active()}}))
        g.add(self.via)

        self.qr_group = self.group(_("Scan to connect"), _("Point your phone's camera at the code"))
        self.qr = Gtk.Picture(width_request=190, height_request=190, can_shrink=True)
        frame = Gtk.Box(halign=Gtk.Align.CENTER, css_classes=["qr"])
        frame.append(self.qr)
        self.qr_group.add(frame)
        self.clients = self.group(_("Connected devices"), cls=ListGroup)

        self.net = self.group(_("Network"))
        self.ssid = Adw.EntryRow(title=_("Network name"), show_apply_button=True)
        self.password = Adw.PasswordEntryRow(title=_("Password (at least 8 Latin letters or digits)"), show_apply_button=True)
        for row, key in ((self.ssid, "ssid"), (self.password, "password")):
            row.connect("apply", self.edit, key)
            self.net.add(row)
        self.band = Adw.ComboRow(title=_("Band"), model=Gtk.StringList.new([f"{num('2.4')} {_('GHz (longer range)')}", f"{num('5')} {_('GHz (faster)')}"]))
        self.band.connect("notify::selected", lambda r, _: self.loading or
                          self.save({"band": ("2.4", "5")[r.get_selected()]}))
        self.net.add(self.band)
        self.pending = self.qr_key = None

    def edit(self, row, key):
        self.save({key: row.get_text()})

    def save(self, values):
        def done():
            if self.win.state.get("hotspot"):
                self.win.toast(_("Turn the hotspot off and on to apply this"))

        def error(code, msg):
            self.win.toast(_("The name needs 1–32 characters, the password 8–63 Latin letters, digits or symbols"))
            self.win.reload_all()
        self.win.client.call("UpdateSettings", "s", (json.dumps({"hotspot": values}),), done=done, error=error)

    def toggle(self, row, _):
        if self.loading:
            return
        self.pending = row.get_active()
        self.busy.set_visible(True)

        def finish(code=None, msg=""):
            self.pending = None
            self.busy.set_visible(False)
            if code:
                self.win.error(code, msg)
            self.win.reload_all()
        self.win.client.call("StartHotspot" if self.pending else "StopHotspot", done=finish, error=finish)

    def refresh(self):
        self.load(self._refresh)

    def _refresh(self):
        h, on = self.win.settings["hotspot"], bool(self.win.state.get("hotspot"))
        self.on.set_active(on if self.pending is None else self.pending)
        self.on.set_sensitive(self.pending is None)
        self.via.set_active(h["via_vpn"])
        for row, key in ((self.ssid, "ssid"), (self.password, "password")):
            if not row.has_focus() and not row.get_delegate().has_focus() and row.get_text() != h[key]:
                row.set_text(h[key])
        self.band.set_selected(int(h["band"] == "5"))
        self.qr_group.set_visible(on)
        self.clients.set_visible(on)
        if on:
            self.draw_qr(h)
            self.poll()

    def draw_qr(self, h):
        key = (h["ssid"], h["password"])
        if key == self.qr_key:
            return
        self.qr_key = key

        def esc(s):
            return "".join("\\" + c if c in '\\;,":' else c for c in s)
        text = f"WIFI:T:WPA;S:{esc(h['ssid'])};P:{esc(h['password'])};;"
        try:
            png = subprocess.run(["qrencode", "-s", "8", "-m", "0", "-t", "PNG", "-o", "-"], input=text.encode(),
                                 capture_output=True, check=True, timeout=5).stdout
            self.qr.set_paintable(Gdk.Texture.new_from_bytes(GLib.Bytes.new(png)))
            self.qr.set_alternative_text(_("Wi-Fi QR code"))
        except (OSError, subprocess.SubprocessError, GLib.Error):
            self.qr_group.set_visible(False)

    def poll(self):
        self.win.client.get("HotspotClients", self.show_clients)

    def show_clients(self, clients):
        def rows():
            if not clients:
                return [Adw.ActionRow(title=_("No device connected yet"), css_classes=["dim-label"])]
            return [Adw.ActionRow(title=GLib.markup_escape_text(c["name"] or _("Unnamed device")),
                                  subtitle=ltr(f"{c['ip']}  {c['mac']}".strip())) for c in clients]
        self.clients.fill(clients, rows)


class ProfilesPage(Page):
    def __init__(self, win):
        super().__init__(win)
        self.lists = {}
        for kind, title, text, label, add in (
                ("subscription", _("Subscriptions"), _("Lists of V2Ray servers that stay up to date"), _("Add a subscription"), lambda: win.add_links(True)),
                ("server", _("Single servers"), _("V2Ray links, or HTTP and SOCKS servers entered by hand"), _("Add a single server"), lambda: win.add_links(False)),
                ("openvpn", "OpenVPN", _("Drop an .ovpn file here or add one"), _("Add a file"), win.choose_file)):
            g = self.group(title, text, ListGroup)
            g.set_header_suffix(icon_button("list-add-symbolic", label, add))
            self.lists[kind] = g
        g = self.group(_("Connection"))
        self.auto = self.switch(g, _("Connect automatically"), _("Use the last config when the computer starts"), "auto_connect")
        self.kill = self.switch(g, _("Kill switch"), _("If the VPN stops unexpectedly, keep foreign traffic blocked so your real address does not leak"), "kill_switch")
        g = self.group(_("Proxy"), _("With the host 127.0.0.1 only this computer can use the proxy. With 0.0.0.0 every device in your network can, without a password."))
        self.host = Adw.EntryRow(title=_("Proxy host"), show_apply_button=True)
        self.host.connect("apply", self.host_changed)
        g.add(self.host)
        self.port = Adw.SpinRow.new_with_range(1024, 65535, 1)
        self.port.set_title(_("Proxy port"))
        self.port_timer = 0
        self.port.connect("notify::value", self.port_changed)
        g.add(self.port)
        g = self.group("DNS", _("Leave empty for automatic. Separate several addresses with spaces."))
        self.dns = {}
        for key, title in (("vpn_dns", _("For foreign sites")), ("direct_dns", _("For Iranian sites"))):
            row = Adw.EntryRow(title=title, show_apply_button=True)
            row.connect("apply", lambda r, key=key: win.patch({key: r.get_text().replace(",", " ").split()}))
            g.add(row)
            self.dns[key] = row
        g = self.group()
        self.lang = Adw.ComboRow(title=_("Language"), model=Gtk.StringList.new([_("Automatic"), "English", "فارسی"]))
        self.lang.set_selected({"en": 1, "fa": 2}.get(win.local.get("lang"), 0))
        self.lang.connect("notify::selected", self.pick_language)
        g.add(self.lang)
        row = Adw.ActionRow(title=_("Connection log"), subtitle=_("Helps to find out why a connection fails"), activatable=True)
        row.add_suffix(Gtk.Image(icon_name="go-next-symbolic"))
        row.connect("activated", lambda *_: LogDialog(win).present(win))
        g.add(row)
        g = self.group(_("Contact the developer"), _("Developed by {}", "mamadinit"))
        for title, text, url in ((_("Telegram"), "@mamadinit", "https://t.me/mamadinit"),
                                 (_("Project on GitHub"), "github.com/mamadinit/openinit", "https://github.com/mamadinit/openinit")):
            row = Adw.ActionRow(title=title, subtitle=ltr(text), activatable=True)
            row.add_suffix(Gtk.Image(icon_name="adw-external-link-symbolic"))
            row.connect("activated", lambda _r, url=url: Gtk.UriLauncher.new(url).launch(win, None, None))
            g.add(row)
        g = self.group()
        row = Adw.ActionRow(title=_("Exit openinit"), subtitle=_("The window's close button only minimizes it"), activatable=True)
        row.add_prefix(Gtk.Image(icon_name="system-shutdown-symbolic"))
        row.connect("activated", lambda *_: win.quit())
        g.add(row)

    def pick_language(self, row, _p):
        self.win.local.set("lang", ("auto", "en", "fa")[row.get_selected()])
        self.win.toast(_("Reopen the window to change the language"))

    def host_changed(self, row):
        def error(_code, _msg):
            self.win.toast(_("This is not a valid address"))
        self.win.call("UpdateSettings", "s", (json.dumps({"proxy_host": row.get_text().strip()}),), error=error)

    def port_changed(self, row, _):
        if self.loading:
            return
        if self.port_timer:
            GLib.source_remove(self.port_timer)

        def save():
            self.port_timer = 0
            self.win.patch({"proxy_port": int(row.get_value())})
            return GLib.SOURCE_REMOVE
        self.port_timer = GLib.timeout_add(900, save)

    def refresh(self):
        self.load(self._refresh)

    def _refresh(self):
        se, st = self.win.settings, self.win.state
        self.auto.set_active(se["auto_connect"])
        self.kill.set_active(se["kill_switch"])
        if not self.port_timer:
            self.port.set_value(se["proxy_port"])
        if not self.host.get_delegate().has_focus():
            self.host.set_text(se["proxy_host"])
        for key, row in self.dns.items():
            if not row.get_delegate().has_focus():
                row.set_text(" ".join(se[key]))
        active = st.get("profile_id") if st.get("status") in ACTIVE else None

        def rows(kind, profiles):
            out = []
            for p in profiles:
                row = Adw.ActionRow(title=GLib.markup_escape_text(p["name"]), subtitle=GLib.markup_escape_text(describe(p)))
                row.add_prefix(Gtk.Image(icon_name="object-select-symbolic" if p["id"] == active else "channel-secure-symbolic"))
                if kind == "subscription":
                    bar = Gtk.ProgressBar(valign=Gtk.Align.CENTER, width_request=60)
                    show_usage(bar, p)
                    row.add_suffix(bar)
                    row.set_activatable(True)
                    row.set_tooltip_text(_("Show the servers"))
                    row.connect("activated", lambda _r, p=p: self.win.show_servers(p["id"]))
                    if p["online"]:
                        b = icon_button("view-refresh-symbolic", _("Update the list"), lambda: None)
                        b.connect("clicked", lambda b, p=p: self.win.update_subscription(p["id"], b))
                        row.add_suffix(b)
                elif kind == "server":
                    b = icon_button("network-transmit-receive-symbolic", _("Test the speed"), lambda: None)
                    b.connect("clicked", lambda b, p=p: self.test(p, b))
                    row.add_suffix(b)
                row.add_suffix(icon_button("document-edit-symbolic", _("Edit"), lambda p=p: self.edit(p)))
                row.add_suffix(icon_button("user-trash-symbolic", _("Remove"), lambda p=p: self.delete(p)))
                out.append(row)
            if not out:
                out.append(Adw.ActionRow(title={"subscription": _("No subscriptions yet"), "server": _("No single servers yet")}
                                         .get(kind, _("No configs yet")), css_classes=["dim-label"]))
            return out
        for kind, g in self.lists.items():
            l = [p for p in self.win.profiles if p["kind"] == kind]
            g.fill([l, active], lambda kind=kind, l=l: rows(kind, l))

    def test(self, p, button):
        button.set_sensitive(False)

        def done(servers):
            button.set_sensitive(True)
            ms = servers[0]["delay"] if servers else -1
            self.win.toast(_("{} answers in {} ms", p["name"], num(ms)) if ms > 0 else _("{} does not answer", p["name"]))
        self.win.test_servers(p["id"], done, lambda: button.set_sensitive(True))

    def edit(self, p):
        if p.get("manual"):
            self.win.edit_proxy(p)
            return
        d = Adw.AlertDialog(heading=_("Edit config"))
        g = Adw.PreferencesGroup()
        name = Adw.EntryRow(title=_("Name"), text=p["name"])
        g.add(name)
        user, pw = Adw.EntryRow(title=_("Username"), text=p.get("username", "")), Adw.PasswordEntryRow(
            title=_("New password (empty keeps the old one)") if p["has_password"] else _("Password"))
        if p["need_auth"]:
            g.add(user)
            g.add(pw)
        d.set_extra_child(g)
        d.add_response("cancel", _("Cancel"))
        d.add_response("save", _("Save"))
        d.set_response_appearance("save", Adw.ResponseAppearance.SUGGESTED)
        d.set_default_response("save")

        def done(_d, response):
            if response != "save":
                return
            if name.get_text().strip() != p["name"]:
                self.win.call("RenameProfile", "ss", (p["id"], name.get_text()))
            if p["need_auth"] and pw.get_text():
                self.win.call("SetCredentials", "sss", (p["id"], user.get_text(), pw.get_text()))
        d.connect("response", done)
        d.present(self.win)

    def delete(self, p):
        d = Adw.AlertDialog(heading=_("Delete this config?"), body=_("“{}” and its keys are removed from openinit. Your original file stays.", p["name"])
                            if p["kind"] == "openvpn" else _("“{}” is removed from openinit.", p["name"]))
        d.add_response("cancel", _("Cancel"))
        d.add_response("delete", _("Remove"))
        d.set_response_appearance("delete", Adw.ResponseAppearance.DESTRUCTIVE)
        d.connect("response", lambda _d, r: r == "delete" and self.win.call("DeleteProfile", "s", (p["id"],)))
        d.present(self.win)


class LogDialog(Adw.Dialog):
    def __init__(self, win):
        super().__init__(title=_("Connection log"), content_width=720, content_height=560)
        self.win, self.lines = win, None
        view = Adw.ToolbarView()
        bar = Adw.HeaderBar()
        bar.pack_start(icon_button("edit-copy-symbolic", _("Copy all"), self.copy))
        view.add_top_bar(bar)
        self.text = Gtk.TextView(editable=False, monospace=True, cursor_visible=False, wrap_mode=Gtk.WrapMode.WORD_CHAR,
                                 left_margin=12, right_margin=12, top_margin=8, bottom_margin=8, css_classes=["mono"])
        self.text.set_direction(Gtk.TextDirection.LTR)
        self.scroll = Gtk.ScrolledWindow(child=self.text, vexpand=True)
        view.set_content(self.scroll)
        self.set_child(view)
        self.timer = GLib.timeout_add_seconds(1, self.load)
        self.connect("closed", lambda *_: GLib.source_remove(self.timer))
        self.load()

    def load(self):
        self.win.client.call("GetLogs", done=self.show)
        return GLib.SOURCE_CONTINUE

    def show(self, lines):
        if lines == self.lines:
            return
        adj = self.scroll.get_vadjustment()
        at_end = self.lines is None or adj.get_value() + adj.get_page_size() >= adj.get_upper() - 40
        self.lines = lines
        self.text.get_buffer().set_text("\n".join(lines) or _("Nothing recorded yet"))
        if at_end:
            GLib.idle_add(lambda: adj.set_value(adj.get_upper()) and False)

    def copy(self):
        self.win.get_clipboard().set("\n".join(self.lines or []))
        self.win.toast(_("Log copied. Remove the server address before you share it."))
