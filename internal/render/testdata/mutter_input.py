#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
# Real keys and a real mouse for GUI tests, on a hidden Mutter with a D-Bus session of its own
# (docs/validation.md). Never for a desktop that someone uses. Each line of input is
# "key <evdev code> <0|1>", "move <dx> <dy>" or "button <0|1>", and is answered with "ok".
import sys

import gi

gi.require_version("Gio", "2.0")
from gi.repository import Gio, GLib

bus = Gio.bus_get_sync(Gio.BusType.SESSION)
base = "org.gnome.Mutter.RemoteDesktop"


def call(path, iface, method, args=None):
    return bus.call_sync(base, path, iface, method, args, None, 0, 5000, None)


session = call("/org/gnome/Mutter/RemoteDesktop", base, "CreateSession").unpack()[0]
call(session, base + ".Session", "Start")
print("ready", flush=True)
for line in sys.stdin:
    what, *args = line.split()
    if what == "key":
        call(session, base + ".Session", "NotifyKeyboardKeycode", GLib.Variant("(ub)", (int(args[0]), args[1] == "1")))
    elif what == "move":
        call(session, base + ".Session", "NotifyPointerMotionRelative", GLib.Variant("(dd)", (float(args[0]), float(args[1]))))
    elif what == "button":
        call(session, base + ".Session", "NotifyPointerButton", GLib.Variant("(ib)", (272, args[0] == "1")))
    print("ok", flush=True)
