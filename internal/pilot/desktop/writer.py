"""Embedded helper for Pilot's disposable Writer. Run only inside Bubblewrap."""
import json
import os
import socket
import subprocess
import time

import uno
import unohelper
from com.sun.star.util import XModifyListener
from com.sun.star.frame.InfobarType import INFO
from com.sun.star.uno import RuntimeException


class Changes(unohelper.Base, XModifyListener):
    revision = 0
    text = ""
    closed = False

    def modified(self, event):
        # Writer also notifies while laying out an untouched document.
        # Count content transitions, including an edit followed by undo.
        current = event.Source.Text.String
        if current != self.text:
            self.revision += 1
            self.text = current

    def disposing(self, event):
        self.closed = True


def require(condition):
    if not condition:
        raise RuntimeError("Writer target changed")


def wait_for_preview(doc, previous, frame):
    # Dispatch can succeed while the outgoing controller still reports
    # Default or throws on property access. Wait only for its replacement
    # on the original document. Never redispatch or retry a wrong view.
    # Check immediately and after each of twenty 25 ms intervals.
    preview = None
    for attempt in range(21):
        if attempt:
            time.sleep(.025)
        current = doc.CurrentController
        if preview is not None:
            require(current == preview)
        if current != previous:
            require(current is not None and current.ViewControllerName == "PrintPreview")
            # The replacement may be published before its frame is attached.
            # Wait only for this same controller, never for a different frame.
            preview = current
            attached = current.Frame
            if attached is None:
                continue
            require(attached == frame)
            return
    raise RuntimeError("Writer preview unavailable")


def connect():
    # The UNO pipe is local to this private /tmp and network namespace.
    pipe = "pipe,name=pilot;urp;"
    office = subprocess.Popen([
        "/usr/bin/soffice", "-env:UserInstallation=file:///tmp/profile",
        "--nodefault", "--norestore", "--nologo", "--nofirststartwizard",
        "--accept=" + pipe,
    ], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    local = uno.getComponentContext()
    resolver = local.ServiceManager.createInstanceWithContext(
        "com.sun.star.bridge.UnoUrlResolver", local)
    for _ in range(200):
        try:
            return resolver.resolve("uno:" + pipe + "StarOffice.ComponentContext")
        except Exception:
            if office.poll() is not None:
                raise
            time.sleep(.05)
    raise RuntimeError("Writer unavailable")


def run(channel):
    codes = channel.recv(16)
    require(len(codes) == 8 and codes.isdigit() and codes[:4] != codes[4:])
    remote = connect()

    def create(service):
        return remote.ServiceManager.createInstanceWithContext(
            "com.sun.star.frame." + service, remote)

    desktop = create("Desktop")
    hidden = uno.createUnoStruct("com.sun.star.beans.PropertyValue")
    hidden.Name, hidden.Value = "Hidden", True
    doc = desktop.loadComponentFromURL("private:factory/swriter", "_blank", 0, (hidden,))
    require(doc.supportsService("com.sun.star.text.TextDocument"))
    frame = doc.CurrentController.Frame
    window = frame.ContainerWindow
    # Map the new window only after disabling user input. Never choose a
    # document by foreground, title, accessibility label or file path.
    window.setEnable(False)
    window.setVisible(True)
    changes = Changes()
    doc.addModifyListener(changes)
    note, view, receipt = "", "Default", b"empty"

    def show_code(digits, action):
        controller = doc.CurrentController
        # The frame can become visible before its UI layout is ready.
        for _ in range(40):
            try:
                controller.appendInfobar("pilot", "AFK Pilot   " + digits.decode("ascii"),
                                         "For " + action + ", type the terminal digits first, then these four digits.",
                                         INFO, (), False)
                return
            except RuntimeException:
                if controller.hasInfobar("pilot"):
                    raise
                time.sleep(.05)
        raise RuntimeError("Writer approval bar unavailable")

    show_code(codes[:4], "Insert")

    def check():
        controller = doc.CurrentController
        require(controller.Frame == frame and frame.ContainerWindow == window
                and frame.Controller == controller and controller.Model == doc
                and window.isVisible() and not window.isEnabled() and not doc.URL
                and controller.ViewControllerName == view and doc.Text.String == note
                and (view == "PrintPreview" or controller.hasInfobar("pilot"))
                and doc.isModified() == bool(note) and changes.text == note
                and len(doc.UndoManager.getAllUndoActionTitles()) == int(bool(note))
                and not changes.closed and changes.revision == int(bool(note)))

    # Also notice disposal while the user is considering a prompt.
    channel.settimeout(.25)
    while True:
        try:
            packet = channel.recv(4096)
        except TimeoutError:
            check()
            continue
        if not packet:
            return
        check()
        if packet == b"observe":
            # The Go side compares both native properties independently
            # with its expected state. Neither is passed to the model.
            channel.sendall(b"\n".join((receipt, doc.CurrentController.ViewControllerName.encode(),
                                        doc.Text.String.encode())))
            continue
        command = json.loads(packet)
        step = command["action"]
        token = command["id"].encode("ascii")
        doc.CurrentController.removeInfobar("pilot")
        if step == "set_draft":
            require(not note and command["text"])
            note = command["text"]
            doc.Text.String = note
            show_code(codes[4:], "Print Preview")
        elif step == "preview":
            require(note and view == "Default")
            previous = doc.CurrentController
            result = create("DispatchHelper").executeDispatch(frame, ".uno:PrintPreview", "", 0, ())
            require(result.State == 1)
            wait_for_preview(doc, previous, frame)
            view = "PrintPreview"
        else:
            raise RuntimeError("Invalid action")
        # Print Preview replaces the controller. Verify the new view on
        # the original document, including the exact text, before ack.
        check()
        receipt = step.encode("ascii") + b" " + token


if __name__ == "__main__":
    with socket.socket(fileno=3) as channel:
        os.set_inheritable(channel.fileno(), False)
        run(channel)
