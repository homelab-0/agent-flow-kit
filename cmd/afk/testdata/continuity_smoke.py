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
    master, slave = pty.openpty()
    fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 45, 120, 0, 0))
    proc = subprocess.Popen([binary, "--harness", "claude"], cwd=repo, env=env,
                            stdin=slave, stdout=slave, stderr=slave, start_new_session=True)
    os.close(slave)
    try:
        until(master, b"Describe a task")
        for i in range(8):
            msg = "create parser" if not i else f"next step {i}"
            os.write(master, msg.encode())
            until(master, msg.encode())
            os.write(master, b"\r")
            text = until(master, f"same conversation · turn {i+2}".encode())
            assert f"answer-{i+1}".encode() in text and b"fresh session" not in text, text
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
    previous = {r.get("previous_run") for r in records}
    end, = [r for r in records if r["id"] not in previous]
    out = subprocess.check_output([binary, "runs", "task", end["id"], "--json"], cwd=repo, env=env)
    assert [s["via"] for s in json.loads(out)["turns"]] == [
        "start", "turn", "rollover", "turn", "rollover", "turn", "rollover", "turn"]
    print("PASS composer · 8 turns, 4 sessions, 1 task, 0 extra agent starts")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as directory:
        smoke(Path(directory), Path(sys.argv[1]).resolve())
