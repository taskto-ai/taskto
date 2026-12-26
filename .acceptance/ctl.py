import sys, gi
gi.require_version('Gtk','3.0'); gi.require_version('WebKit2','4.1')
from gi.repository import Gtk, WebKit2, GLib
w = Gtk.Window(); v = WebKit2.WebView(); w.add(v); w.set_default_size(760,720); w.set_title('control')
def ch(v, e):
    if e == WebKit2.LoadEvent.FINISHED: print('finished', flush=True); GLib.timeout_add(300, Gtk.main_quit)
v.connect('load-changed', ch); w.show_all(); v.load_html('<h1>hello</h1>', 'http://localhost/')
GLib.timeout_add(5000, lambda: (print('blank', flush=True), Gtk.main_quit()))
Gtk.main()
