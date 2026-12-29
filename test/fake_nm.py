"""Stands in for NetworkManager: checks the connection with libnm and gives the 'Wi-Fi' card an address."""
import subprocess, sys
import gi
gi.require_version("NM", "1.0")
from gi.repository import Gio, GLib, NM

IFACE = sys.argv[1]
X = """<node><interface name='org.freedesktop.NetworkManager'>
<method name='GetDevices'><arg type='ao' direction='out'/></method>
<method name='AddAndActivateConnection2'><arg type='a{sa{sv}}' direction='in'/><arg type='o' direction='in'/><arg type='o' direction='in'/><arg type='a{sv}' direction='in'/>
<arg type='o' direction='out'/><arg type='o' direction='out'/><arg type='a{sv}' direction='out'/></method>
<method name='DeactivateConnection'><arg type='o' direction='in'/></method></interface>
<interface name='org.freedesktop.NetworkManager.Device'><property name='DeviceType' type='u' access='read'/>
<property name='State' type='u' access='read'/><property name='Interface' type='s' access='read'/></interface>
<interface name='org.freedesktop.NetworkManager.Connection.Active'><property name='State' type='u' access='read'/></interface></node>"""
info = Gio.DBusNodeInfo.new_for_xml(X)
active = 4
BASE = "/org/freedesktop/NetworkManager"


def call(conn, sender, path, iface, method, params, inv):
    global active
    if method == "GetDevices":
        inv.return_value(GLib.Variant("(ao)", ([BASE + "/Devices/1"],)))
    elif method == "AddAndActivateConnection2":
        try:
            c = NM.SimpleConnection.new_from_dbus(params.get_child_value(0))
            c.normalize()
            c.verify()
        except GLib.Error as e:
            inv.return_dbus_error("org.freedesktop.NetworkManager.Bad", e.message)
            return
        w = c.get_setting_wireless()
        assert w.get_mode() == "ap" and c.get_setting_ip4_config().get_method() == "shared"
        subprocess.run(["ip", "addr", "replace", "10.42.0.1/24", "dev", IFACE], check=True)
        active = 2
        inv.return_value(GLib.Variant("(ooa{sv})", (BASE + "/Settings/9", BASE + "/ActiveConnection/9", {})))
    elif method == "DeactivateConnection":
        subprocess.run(["ip", "addr", "flush", "dev", IFACE])
        active = 4
        inv.return_value(None)


def prop(conn, sender, path, iface, name):
    if iface.endswith("Active"):
        return GLib.Variant("u", active)
    return {"DeviceType": GLib.Variant("u", 2), "State": GLib.Variant("u", 30), "Interface": GLib.Variant("s", IFACE)}[name]


def acquired(conn, name):
    for path, i in ((BASE, 0), (BASE + "/Devices/1", 1), (BASE + "/ActiveConnection/9", 2)):
        conn.register_object(path, info.interfaces[i], call, prop, None)


Gio.bus_own_name(Gio.BusType.SYSTEM, "org.freedesktop.NetworkManager", 0, acquired, None, None)
GLib.MainLoop().run()
