"""The only window class controlled in this isolated test."""
import sys
import gi

gi.require_version("Gtk", "3.0")
from gi.repository import Gtk

window = Gtk.Window(title=sys.argv[1])
box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
window.add(box)
draft = Gtk.Entry()
draft.get_accessible().set_name("Draft")
button = Gtk.Button(label="Preview")
label = Gtk.Label(label="Idle")
# Expose the fixture's monotonic UI revision independently of polling.
revision = 1
window.get_accessible().set_description(str(revision))


def changed(*_):
    global revision
    revision += 1
    window.get_accessible().set_description(str(revision))


draft.connect("changed", changed)
label.connect("notify::label", changed)
if sys.argv[2] != "noop":
    button.connect("clicked", lambda _: label.set_text("Previewed " + draft.get_text()))
for child in (draft, button, label):
    box.add(child)
if sys.argv[2] == "success":
    password = Gtk.Entry()
    password.set_visibility(False)
    password.set_text("PRIVATE value")
    password.get_accessible().set_name("PRIVATE label")
    box.add(password)
    if sys.argv[1] == "Decoy":
        box.add(Gtk.CheckButton(label="PRIVATE decoy"))
window.connect("destroy", Gtk.main_quit)
window.show_all()
Gtk.main()
