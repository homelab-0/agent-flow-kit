"""GTK 4 accessibility fixture. Only run in the private lab."""
import gi

gi.require_version("Gtk", "4.0")
from gi.repository import GLib, Gtk

window = Gtk.Window(title="PRIVATE GTK4")
box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
window.set_child(box)
for widget in (Gtk.Entry(), Gtk.Button(label="PRIVATE button"),
               Gtk.CheckButton(), Gtk.Switch(), Gtk.Button(sensitive=False),
               Gtk.PasswordEntry(text="PRIVATE password")):
    box.append(widget)
window.present()
GLib.MainLoop().run()
