"""Run only via smoke.sh in its private D-Bus and Wayland namespaces."""
import json
import os
import re
import subprocess
import sys
import time
import gi

if os.environ.get("WAYLAND_DISPLAY") != "wayland-1" or not os.path.samefile(__file__, "/lab/native.py"):
    raise SystemExit("Use smoke.sh")

gi.require_version("Atspi", "2.0")
from gi.repository import Atspi

Atspi.init()
TEXT = "Team review ✓"
PRACTICE = os.environ.get("AFK_LAB_MODE") == "practice"


def walk(node):
    yield node
    for i in range(node.get_child_count()):
        yield from walk(node.get_child_at_index(i))


def controls(pid):
    # Only the two children of this fixture are eligible. Require a single
    # frame, field, button and feedback label within the bound process.
    root, = (n for n in walk(Atspi.get_desktop(0))
             if n.get_role_name() == "frame" and n.get_process_id() == pid)
    nodes = list(walk(root))
    def one(role):
        node, = (n for n in nodes if n.get_role_name() == role)
        return node
    return root, one("text"), one("button"), one("label")


def focused(pid):
    def tree(node):
        yield node
        for child in node.get("nodes", []) + node.get("floating_nodes", []):
            yield from tree(child)
    state = json.loads(subprocess.check_output(["swaymsg", "-t", "get_tree", "-r"]))
    return any(n.get("pid") == pid and n.get("focused") for n in tree(state))


def focus_decoy(child):
    # The accessibility tree can appear before Sway maps the window.
    for _ in range(80):
        if child.poll() is not None:
            break
        if focused(child.pid):
            return
        subprocess.run(["swaymsg", f"[pid={child.pid}] focus"], stdout=subprocess.DEVNULL)
        time.sleep(.05)
    raise RuntimeError("Sway did not focus the decoy")


def values(nodes):
    label = nodes[3].get_name()
    assert label == "Idle" or label.startswith("Previewed ")
    return Atspi.Text.get_text(nodes[1], 0, -1), "" if label == "Idle" else label[10:]


def inspect(app, decoy, close=False):
    with subprocess.Popen(["/afk", "pilot", "inspect"], text=True, stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE) as proc:
        menu = ""
        while not menu.endswith("› "):
            ch = proc.stdout.read(1)
            if not ch:
                raise AssertionError(menu)
            menu += ch
        rows = re.findall(r"^ *(\d+) +\S+ +PID (\d+)", menu, re.M)
        assert len(rows) == 2 and {int(pid) for _, pid in rows} == {app.pid, decoy.pid}, menu
        if close:
            app.terminate()
            app.wait(timeout=2)
        number, = (n for n, pid in rows if int(pid) == app.pid)
        result, errors = proc.communicate(number + "\n", timeout=8)
        assert all(s not in menu + result + errors for s in ("Draft", "Preview", "Decoy", "Target", "PRIVATE"))
        assert focused(decoy.pid)
        if close:
            assert proc.returncode == 1 and "window changed" in errors and "reported controls" not in result, (result, errors)
            print("PASS closed window rejected")
            return
        assert proc.returncode == 0 and not errors, (result, errors)
        assert re.search(r"Editable fields +1\b", result) and re.search(r"Buttons +1\b", result), result
        assert re.search(r"Toggles +0\b", result), result
        print("PASS background window inspected without password or decoy")


def audit_inspection(app, decoy):
    # Catch private reads even if a future reader discards the values.
    address = "unix:path=/tmp/rt/at-spi/bus"
    with open("/tmp/inspection.log", "w+") as trace, subprocess.Popen(
            ["stdbuf", "-oL", "dbus-monitor", "--address", address, "type='method_call'"],
            stdout=trace) as monitor:
        for _ in range(100):
            if os.fstat(trace.fileno()).st_size:
                break
            time.sleep(.01)
        inspect(app, decoy)
        monitor.terminate()
        monitor.wait(timeout=2)
        trace.seek(0)
        calls = trace.read().split("method call ")[1:]
    allowed = {"Hello", "GetId", "GetConnectionUnixProcessID", "GetChildren",
               "Get", "GetRole", "GetState", "GetInterfaces"}
    methods = set()
    for call in calls:
        method = re.search(r"member=(\w+)", call).group(1)
        methods.add(method)
        if method == "Get":
            assert re.findall(r'string "([^"]*)"', call) == ["org.a11y.atspi.Accessible", "Parent"]
    assert methods == allowed, methods
    print("PASS inspection requested only allowed metadata")


def run(scenario, app, decoy):
    bound = controls(app.pid)
    assert bound[1].get_name() == "Draft" and bound[2].get_name() == "Preview"
    assert focused(decoy.pid) and values(bound) == ("", "")
    applied = {}
    def read():
        assert app.poll() is None and decoy.poll() is None
        assert controls(app.pid) == bound
        assert focused(decoy.pid) and values(controls(decoy.pid)) == ("", "")
        current = values(bound)
        revision = int(bound[0].get_description())
        return dict(Target=dict(Process=str(app.pid), Window="frame", Field="entry", Button="preview"),
                    Revision=revision, AppliedID=applied.get(revision, ""), Eligible=True, Draft=current[0], Preview=current[1])

    posts, observations = [], 0
    with subprocess.Popen(["/controller", scenario], text=True, stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE) as controller:
        for msg in controller.stdout:
            if msg.strip() == "end":
                break
            if PRACTICE and msg.strip() == "rejected":
                assert controller.wait(timeout=2) == 0
                print("REJECTED", flush=True)
                raise SystemExit(1)
            if PRACTICE and msg.strip() in ("PLAN empty", "PLAN filled"):
                print(msg.strip(), flush=True)
                action = input()
                if action not in ("set_draft", "preview"):
                    raise RuntimeError("Invalid proposal")
                print(json.dumps(action), file=controller.stdin, flush=True)
                continue
            if msg.strip() == "observe":
                observations += 1
                if scenario == "drift" and observations == 3:
                    assert bound[1].set_text_contents("Manual edit")
                # The no-op deadline can expire during this last round trip.
                # Use an unbuffered pipe write so close cannot retry a late
                # reply. Still require the driver's final receipt and exit.
                reply = (json.dumps(read()) + "\n").encode()
                try:
                    if os.write(controller.stdin.fileno(), reply) != len(reply):
                        raise RuntimeError("short observation write")
                except BrokenPipeError:
                    if scenario != "noop":
                        raise
                continue
            step = json.loads(msg)
            assert step["Before"] == read() and step["Draft"] == TEXT
            posts.append(step["Action"])
            if posts == ["set_draft"]:
                assert bound[1].set_text_contents(TEXT)
                if scenario == "restore":
                    assert bound[1].set_text_contents("Manual edit")
                    assert bound[1].set_text_contents(TEXT)
            else:
                assert posts == ["set_draft", "preview"]
                button = bound[2]
                assert button.get_n_actions() == 1 and button.get_action_name(0) == "click"
                assert button.do_action(0)
            # Only the immediately following revision can be ours. No
            # other processes may interact with these sandbox windows.
            applied[step["Before"]["Revision"] + 1] = step["ID"]
        else:
            raise AssertionError("controller terminated without a receipt")
        assert controller.wait(timeout=2) == 0
    want = {"success": (TEXT, TEXT), "noop": (TEXT, ""), "stop": (TEXT, ""),
            "drift": ("Manual edit", ""), "restore": (TEXT, "")}[scenario]
    assert len(posts) == {"drift": 0, "stop": 1, "restore": 1}.get(scenario, 2)
    read()
    assert values(bound) == want
    print("PASS", scenario, posts, "foreground untouched", flush=True)


def inspect_gtk4():
    child = subprocess.Popen([sys.executable, "-I", "/lab/view4.py"],
                             env=dict(os.environ, GDK_DEBUG="no-portals", GSK_RENDERER="cairo"))
    try:
        for _ in range(80):
            time.sleep(.05)
            if child.poll() is not None:
                raise RuntimeError("GTK 4 fixture exited")
            if any(n.get_role_name() == "frame" and n.get_process_id() == child.pid
                   for n in walk(Atspi.get_desktop(0))):
                break
        else:
            raise RuntimeError("GTK 4 accessibility unavailable")
        proc = subprocess.run(["/afk", "pilot", "inspect"], input="1\n", text=True,
                              capture_output=True, timeout=12)
        out = proc.stdout
        assert proc.returncode == 0 and not proc.stderr, (out, proc.stderr)
        assert "PRIVATE" not in out and f"PID {child.pid}" in out
        for label, count in (("Editable fields", 1), ("Buttons", 1), ("Toggles", 2)):
            total = sum(map(int, re.findall(rf"{label} +(\d+)", out)))
            assert total == count, out
        print("PASS GTK 4 fields, buttons and toggles without disabled or password controls")
    finally:
        child.terminate()
        child.wait(timeout=2)


if not PRACTICE:
    inspect_gtk4()
cases = ("success", "stop") if PRACTICE else ("success", "stop", "drift", "restore", "noop")
for case in cases:
    def launch(title):
        child = subprocess.Popen([sys.executable, "-I", "/lab/view.py", title, case])
        for _ in range(80):
            time.sleep(.05)
            try:
                controls(child.pid)
                return child
            except ValueError:
                pass
        child.terminate()
        raise RuntimeError("GTK accessibility unavailable")

    children = []
    try:
        children.append(launch("Target"))
        children.append(launch("Decoy"))
        focus_decoy(children[1])
        if case == "success" and not PRACTICE:
            audit_inspection(*children)
        run(case, *children)
        if case == "success" and not PRACTICE:
            inspect(*children, close=True)
    finally:
        for proc in children:
            proc.terminate()
            proc.wait(timeout=2)
