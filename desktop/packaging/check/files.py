#!/usr/bin/env python3
# Another program that gives a file, for linux.sh: a small window to drag it from, or the clipboard.
#
#   files.py drag FILE    a window at the bottom left, to drag the file from
#   files.py copy FILE    the file copied, as a file manager does
#   files.py link FILE    its address copied as a link, as a browser does for a link in a page
import sys

import gi

gi.require_version("Gdk", "3.0")
gi.require_version("Gtk", "3.0")
from gi.repository import Gdk, Gio, GLib, Gtk  # noqa: E402

how, address = sys.argv[1], Gio.File.new_for_path(sys.argv[2]).get_uri()


def show_source():
    window = Gtk.Window(type=Gtk.WindowType.POPUP)
    window.move(0, 900)
    window.set_default_size(200, 100)
    box = Gtk.EventBox()
    box.drag_source_set(Gdk.ModifierType.BUTTON1_MASK, [], Gdk.DragAction.COPY)
    box.drag_source_add_uri_targets()
    box.connect("drag-data-get", lambda _box, _drag, data, _info, _time: data.set_uris([address]))
    window.add(box)
    window.show_all()


def copy_address(targets):
    owner = Gtk.Invisible()
    Gtk.selection_add_targets(owner, Gdk.SELECTION_CLIPBOARD, [Gtk.TargetEntry.new(name, 0, i) for i, name in enumerate(targets)])
    given = {name: f"copy\n{address}" if name.startswith("x-special/") else f"{address}\r\n" for name in targets}
    owner.connect("selection-get", lambda _owner, data, _info, _time: data.set(data.get_target(), 8, given[data.get_target().name()].encode()))
    Gtk.selection_owner_set(owner, Gdk.SELECTION_CLIPBOARD, Gdk.CURRENT_TIME)
    return owner


if how == "drag":
    show_source()
elif how == "copy":
    held = copy_address(["x-special/gnome-copied-files", "text/uri-list", "text/plain"])
else:
    held = copy_address(["text/uri-list", "text/plain"])
GLib.timeout_add_seconds(60, Gtk.main_quit)
print("ready", flush=True)
Gtk.main()
