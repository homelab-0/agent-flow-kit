"""Exercise the real composer in a Linux PTY against an isolated offline CLI."""

import fcntl
import json
import os
from pathlib import Path
import pty
import re
import select
import shutil
import struct
import subprocess
import sys
import tempfile
import termios
import time

STUB = r'''
import json, os, sys
from pathlib import Path

path = Path(os.environ["HOME"]) / "calls"
args = sys.argv[1:]
if "--version" in args:
    print("2.5.0")
elif "auth" in args:
    print('{"loggedIn":true,"subscriptionType":"max","authMethod":"claude.ai"}')
elif "--input-format" not in args and ("--print" in args or "-p" in args):
    i = len(path.read_text().splitlines()) if path.exists() else 0
    with path.open("a") as f:
        print(json.dumps([args, os.environ.get("DISABLE_AUTO_COMPACT")]), file=f)
    sid = "3f6c1a52-9d0e-4b7a-8c11-%012d" % (i // 2 + 1)
    def emit(**kwargs):
        print(json.dumps(kwargs))
    emit(type="system", subtype="init", session_id=sid)
    used = [100000, 590000, 50000, 770000][i % 4]
    text = "answer-%d" % (i + 1)
    if Path("package.json").exists():
        used = 100000
        text = "All tests passed."
        if "--resume" in args:
            Path("answer").write_text("42")
    emit(type="assistant", message=dict(id="m", model="claude-sonnet-5-5",
         content=[dict(type="text", text=text)],
         usage=dict(input_tokens=used-10, output_tokens=10)))
    emit(type="result", is_error=False, result=text, session_id=sid,
         modelUsage={"claude-sonnet-5-5": {"contextWindow": 1000000}})
'''


def until(fd, marker):
    buf = bytearray()
    deadline = time.monotonic() + 15
    while time.monotonic() < deadline:
        if not select.select([fd], [], [], 0.2)[0]:
            continue
        chunk = os.read(fd, 65536)
        if not chunk:
            break
        buf.extend(chunk)
        text = re.sub(rb"\x1b\[[\d;?<>:]*[a-zA-Z~]", b"", buf)
        if marker in text:
            return text
    raise AssertionError((marker, buf[-1000:]))


def smoke(home, binary):
    tools, cfg, repo = home / "bin", home / ".config" / "afk", home / "repo"
    for folder in (tools, cfg, repo):
        folder.mkdir(parents=True)
    (cfg / "config.toml").write_text("[session]\nrollover_summary = false\n")
    cli = tools / "claude"
    cli.write_text("#!" + sys.executable + " -I\n" + STUB)
    cli.chmod(0o700)
    for name in ("git", "sh", "uname", "dirname", "basename", "env"):
        (tools / name).symlink_to(shutil.which(name))
    env = dict(HOME=str(home), PATH=str(tools), TERM="xterm-256color", NO_COLOR="1",
               AFK_SKIP_BENCHMARK_AUTOSYNC="1", AFK_LOCAL_ENGINES="off", GIT_CONFIG_NOSYSTEM="1")
    def command(*args):
        return subprocess.check_output(args, env=env, cwd=repo, text=True, timeout=30)

    command("git", "init", "-q")
    command("git", "-c", "user.name=Test", "-c", "user.email=test@example.org",
            "commit", "-qm", "initial", "--allow-empty")
    command(binary, "config", "set", "session.checkpoints", "true")
    master, slave = pty.openpty()
    fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 45, 120, 0, 0))
    proc = subprocess.Popen([binary, "--harness", "claude"], cwd=repo, env=env,
                            stdin=slave, stdout=slave, stderr=slave, start_new_session=True)
    os.close(slave)
    try:
        until(master, b"Describe a task")
        for i in range(8):
            msg = "create parser.go" if not i else f"next step {i}"
            os.write(master, msg.encode())
            until(master, msg.encode())
            os.write(master, b"\r")
            text = until(master, f"same conversation · turn {i+2}".encode())
            assert f"answer-{i+1}".encode() in text and b"fresh session" not in text, text
            if i == 0:
                os.write(master, b"why this agent?")
                until(master, b"open /why")
                os.write(master, b"\t")
                until(master, b"Last answer from claude")
                os.write(master, b"/rate 1\r")
                until(master, b"rated r-")
                os.write(master, b"/evidence\r")
                until(master, b"Reads 0")
                os.write(master, b"/recheck\r")
                until(master, b"Draft only")
                assert len((home / "calls").read_text().splitlines()) == 1
                os.write(master, b"\x03")
                until(master, b"Follow up")
        os.write(master, b"\x04")
        proc.wait(timeout=10)
    finally:
        if proc.poll() is None:
            proc.kill()
        proc.wait()
        os.close(master)

    calls = [json.loads(line) for line in (home / "calls").read_text().splitlines()]
    assert len(calls) == 8
    for i, (args, no_auto) in enumerate(calls):
        assert no_auto == "1" and ("--resume" in args) == (i % 2 == 1), (i, args)
        if i and i % 2 == 0:
            assert "create parser" in str(args) and f"answer-{i}" in str(args)
    records = [json.loads(p.read_text()) for p in home.rglob("r-*.json") if p.parent.name == "runs"]
    assert len(records) == 8
    journal, = home.rglob("project-memory/*.json")
    assert "parser.go" not in journal.read_text()
    first = json.loads(journal.read_text())["Recent"][-1]
    if first.get("Checkout"):  # Some filesystems lack a creation time.
        report = json.loads(command(binary, "bench", "mine", "--json"))
        area, = [a for row in report["rows"] for a in row.get("areas", [])]
        assert area["name"] == "go" and area["runs"] == [first["Run"]], area
        assert area["solved"] == 1 and area["points"] == 0, area
        print("PASS specialty · composer rating, private area label, no early boost")
    previous = {r.get("previous_run") for r in records}
    end, = [r for r in records if r["id"] not in previous]
    out = subprocess.check_output([binary, "runs", "task", end["id"], "--json"], cwd=repo, env=env)
    assert [s["via"] for s in json.loads(out)["turns"]] == [
        "start", "turn", "rollover", "turn", "rollover", "turn", "rollover", "turn"]
    print("PASS composer · 8 turns, 4 sessions, 1 task, 0 extra agent starts")

    # Restart at an earlier turn. Later turns stay on their own branch
    # of history and current files stay untouched.
    selected = json.loads(out)["turns"][3]["run"]
    assert "Resume from here" in command(binary, "runs", "flight", selected)
    entries = command(binary, "resume", "--list")
    assert selected in entries and end["id"] in entries
    preview = command(binary, "resume", "--preview")
    assert end["id"] in preview and "matches" in preview
    assert "create parser" not in preview
    assert "matches" in command(binary, "resume", selected, "--preview", "--auto")
    (repo / "overnight").write_text("preserve this")
    assert "working files" in command(binary, "resume", selected, "--preview")
    for confirm in (False, True):
        master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 45, 120, 0, 0))
        proc = subprocess.Popen([binary, "resume", selected], cwd=repo, env=env,
                                stdin=slave, stdout=slave, stderr=slave, start_new_session=True)
        os.close(slave)
        try:
            until(master, b"Type yes")
            os.write(master, b"yes\r" if confirm else b"no\r")
            if confirm:
                until(master, b"type the next step")
                os.write(master, b"finish this")
                until(master, b"finish this")
                os.write(master, b"\r")
                display = until(master, "same conversation · turn 6".encode())
                assert b"answer-9" in display, display
                os.write(master, b"\x04")
            proc.wait(timeout=10)
        finally:
            if proc.poll() is None:
                proc.kill()
            proc.wait()
            os.close(master)
        calls = [json.loads(line) for line in (home / "calls").read_text().splitlines()]
        assert len(calls) == 8 + int(confirm)
    args, no_auto = calls[-1]
    assert no_auto == "1" and "--resume" not in args
    assert "create parser" in str(args) and "answer-4" in str(args)
    assert "answer-5" not in str(args) and "finish this" in str(args)
    assert (repo / "overnight").read_text() == "preserve this"
    records = [json.loads(p.read_text()) for p in home.rglob("r-*.json") if p.parent.name == "runs"]
    resumed, = [r for r in records if r.get("resumed_from") == selected]
    trace = json.loads(command(binary, "runs", "flight", resumed["id"], "--json"))
    assert trace["task_id"] == end["task_id"] and len(trace["steps"]) == 5
    assert trace["steps"][-1]["via"] == "resume"
    print("PASS restart · checkout drift, cancel, resume from turn four and preserve later history")

    # A fresh conversation. Run real npm against an offline, dependency-free
    # project. The first answer claims success without fixing anything.
    command(binary, "trust", "add", str(repo))
    for name in ("npm", "node", "readlink", "bash"):
        (tools / name).symlink_to(shutil.which(name))
    (repo / ".npmrc").write_text("offline=true\nupdate-notifier=false\n")
    (repo / "package.json").write_text(json.dumps({
        "name": "sample", "version": "1.0.0", "scripts": {"test": "node check.js"}}))
    (repo / "answer").write_text("0")
    (repo / "check.js").write_text(
        """console.log("PRIVATE_TEST_LOG");
if (require("fs").readFileSync("answer", "utf8") !== "42") process.exit(1);
""")
    master, slave = pty.openpty()
    fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 45, 120, 0, 0))
    proc = subprocess.Popen([binary, "--harness", "claude", "--mode", "edits"],
                            cwd=repo, env=env, stdin=slave, stdout=slave,
                            stderr=slave, start_new_session=True)
    os.close(slave)
    try:
        display = until(master, b"project & tests")
        assert b"Node" in display and b"ctrl+t" in display
        os.write(master, b"Fix the answer")
        until(master, b"Fix the answer")
        os.write(master, b"\x14")  # Ctrl+T
        until(master, b"scripts.test")
        os.write(master, b"r")
        until(master, b"y run now")
        os.write(master, b"y")
        result = until(master, b"failed (exit 1)")
        assert b"PRIVATE_TEST_LOG" not in result
        assert len((home / "calls").read_text().splitlines()) == 9
        os.write(master, b"\r")
        until(master, b"Check only")
        os.write(master, b"\x14")
        until(master, b"remove next check")
        os.write(master, b"x")
        until(master, b"Verification off")
        os.write(master, b"\x03")
        until(master, b"Describe a task")
        print("PASS project · discover npm, test now without an agent, arm and cancel")
        os.write(master, b"/verify fix npm\r")
        until(master, b"1 repair")
        os.write(master, b"Fix the answer\r")
        output = until(master, b"Follow up")
        assert b"After repair attempt" in output and b"passed" in output, output
        assert b"failed twice" in output and b"no completed test" in output, output
        assert b"PRIVATE_TEST_LOG" not in output
        os.write(master, b"/evidence\r")
        until(master, b"Last answer")
        os.write(master, b"/memory\r")
        until(master, b"c draft")
        os.write(master, b"n")
        until(master, b"Edit next")
        os.write(master, b"Add parser edge cases\r")
        until(master, b"c draft")
        os.write(master, b"\x1b")
        until(master, b"Follow up")
        os.write(master, b"\x04")
        proc.wait(timeout=10)
    finally:
        if proc.poll() is None:
            proc.kill()
        proc.wait()
        os.close(master)
    calls = [json.loads(line) for line in (home / "calls").read_text().splitlines()]
    assert len(calls) == 11 and "--resume" in calls[-1][0] and "PRIVATE_TEST_LOG" not in str(calls)
    assert (repo / "answer").read_text() == "42"
    records = [json.loads(p.read_text()) for p in home.rglob("r-*.json") if p.parent.name == "runs"]
    repair, = [r for r in records if r.get("evidence", {}).get("repair_attempt")]
    trace = json.loads(command(binary, "runs", "flight", repair["id"], "--json"))
    assert [s["evidence"]["check_verdict"] for s in trace["steps"]] == ["repeated", "pass"], trace
    print("PASS verify · real npm test, two failures, one repair, clean recheck")

    (repo / "answer").write_text("changed overnight")
    master, slave = pty.openpty()
    fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 45, 120, 0, 0))
    proc = subprocess.Popen([binary], cwd=repo, env=env, stdin=slave, stdout=slave,
                            stderr=slave, start_new_session=True)
    os.close(slave)
    try:
        welcome = until(master, b"Next step saved")
        assert b"Add parser edge cases" not in welcome
        assert b"ctrl+r" in welcome
        os.write(master, b"\x12")  # Ctrl+R
        recap = until(master, b"Enter edit draft")
        for marker in (b"working files", b"passed after one repair", b"2 linked turns",
                       b"Add parser edge cases"):
            assert marker in recap, (marker, recap)
        if b"Preview" not in recap:
            recap += until(master, b"Preview")
        assert b"claude" in recap and b"PRIVATE_TEST_LOG" not in recap, recap
        os.write(master, b"\r")
        until(master, b"Draft only")
        os.write(master, b"\x1b")
        until(master, b"Next step saved")
        print("PASS continue · recap, recovery, route preview, editable draft, zero sends")
        os.write(master, b"/memory\r")
        details = until(master, b"c draft")
        for marker in (b"working files", b"npm failed twice", b"npm passed",
                       b"npm failed (exit 1)", b"Add parser edge cases"):
            assert marker in details, (marker, details)
        assert b"PRIVATE_TEST_LOG" not in details
        os.write(master, b"c")
        until(master, b"Draft only")
        os.write(master, b"\x1b")
        until(master, b"Next step saved")
        os.write(master, b"\x04")
        proc.wait(timeout=10)
    finally:
        if proc.poll() is None:
            proc.kill()
        proc.wait()
        os.close(master)
    assert len((home / "calls").read_text().splitlines()) == 11
    print("PASS memory · restart, detect drift, review checks, draft and discard offline")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as directory:
        smoke(Path(directory), Path(sys.argv[1]).resolve())
