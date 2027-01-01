"""Language of the window: English in the source, Persian in fa.json."""
import json
import os
import pathlib

from gi.repository import GLib, Gtk

_table = {}
lang = "en"


def _(text, *values):
    text = _table.get(text, text)
    for v in values:
        text = text.replace("{}", str(v), 1)
    return text


def automatic():
    locale = next((v for v in map(os.environ.get, ("LC_ALL", "LC_MESSAGES", "LANG")) if v), "")
    zone = GLib.TimeZone.new_local().get_identifier() or ""
    if not zone or zone.startswith("/"):
        zone = os.path.realpath("/etc/localtime")
    return "fa" if locale.startswith("fa") or zone.endswith("Asia/Tehran") else "en"


def setup(preference):
    """preference is "en", "fa" or anything else for automatic."""
    global lang
    lang = preference if preference in ("en", "fa") else automatic()
    _table.clear()
    if lang == "fa":
        _table.update(json.loads((pathlib.Path(__file__).parent / "fa.json").read_text(encoding="utf-8")))
    Gtk.Widget.set_default_direction(Gtk.TextDirection.RTL if lang == "fa" else Gtk.TextDirection.LTR)


def num(value):
    """Digits a person reads, not addresses."""
    return str(value).translate(str.maketrans("0123456789.", "۰۱۲۳۴۵۶۷۸۹٫")) if lang == "fa" else str(value)


def ltr(text):
    """Keeps addresses and names readable inside right-to-left text."""
    return f"\u2068\u200e{text}\u2069" if text else ""


def size(n):
    for unit in ("B", "KB", "MB", "GB", "TB"):
        if n < 1024 or unit == "TB":
            return f"{num(f'{n:.0f}' if unit == 'B' or n >= 100 else f'{n:.1f}')} {_(unit)}"
        n /= 1024
