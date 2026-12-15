"""Exercise the iTerm2 protocol across a real Enter turn in a Linux PTY.
The terminal replies and the CLI are stand-ins. No pixel rendering is assumed.
"""

import fcntl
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

sys.dont_write_bytecode = True
from continuity_smoke import STUB


def smoke(home, binary):
    tools = home / "bin"
    tools.mkdir()
    for name in ("git", "sh", "uname", "dirname", "basename", "env"):
        (tools / name).symlink_to(shutil.which(name))
    if shutil.which("node"):
        (tools / "node").symlink_to(shutil.which("node"))
    cli = tools / "claude"
    # Hold the answer until the running screen has had time to draw.
    wait = """import time
    while not (path.parent / "finish").exists():
        time.sleep(0.05)
    """
    cli.write_text("#!" + sys.executable + " -I\n" + STUB.replace("sid = ", wait + "sid = "))
    cli.chmod(0o700)
    env = dict(HOME=str(home), PATH=str(tools), TERM="xterm-256color",
               TERM_PROGRAM="iTerm.app", COLORTERM="truecolor", GIT_CONFIG_NOSYSTEM="1",
               AFK_SKIP_BENCHMARK_AUTOSYNC="1", AFK_LOCAL_ENGINES="off")
    master, slave = pty.openpty()
    fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 40, 100, 0, 0))
    proc = subprocess.Popen([binary], cwd=home, env=env, stdin=slave, stdout=slave,
                            stderr=slave, start_new_session=True)
    os.close(slave)
    buf = bytearray()
    replies = {b"\x1b[c": b"\x1b[?1;2c", b"\x1b]11;?": b"\x1b]11;rgb:1111/1111/1111\x07",
               b"\x1b[6n": b"\x1b[5;1R"}
    image = b"\x1b]1337;File=inline=1;"

    def until(*markers):
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            if not select.select([master], [], [], 0.2)[0]:
                continue
            old = len(buf)
            buf.extend(os.read(master, 65536))
            for query, answer in replies.items():
                for _ in range(buf.count(query, max(0, old - len(query) + 1))):
                    os.write(master, answer)
            plain = re.sub(rb"\x1b\[[\d;?<>:]*[a-zA-Z~]", b"", buf)
            if all(m in plain for m in markers):
                return
        raise AssertionError((markers, buf[-500:]))

    try:
        until(b"Describe a task", image)
        os.write(master, b"?")
        until(b"Try a prompt")
        buf.clear()
        os.write(master, b"\r")
        until(b"Explain this project")
        assert not (home / "calls").exists(), "picking an example ran it"
        replies[b"\x1b[6n"] = b"\x1b[17;1R"
        os.write(master, b"\r")
        until(b"Waiting for a response")
        (home / "finish").touch()
        until(b"answer-1", b"same conversation", b"/context")
        # Wait for the new composer's delayed paint, even if we reached
        # the follow-up marker in the same read.
        receipt, prompt = buf.rsplit(b"answer-1", 1)
        assert b"\x1b7\x1b[2D" + image in receipt, "no image in transcript"
        # Raw output sent ahead of the text frame is erased by its redraw.
        before, after = prompt.split(b"same conversation", 1)
        assert b"\x1b[6n" in before, "missing new cursor probe"
        if image not in after:
            buf[:] = after
            until(image)
        os.write(master, b"\x04")
        assert proc.wait(timeout=8) == 0
        assert len((home / "calls").read_text().splitlines()) == 1
        print("PASS iTerm2 protocol, editable example, live Esc, receipt and follow-up")
    finally:
        (home / "finish").touch()
        if proc.poll() is None:
            proc.kill()
        proc.wait()
        os.close(master)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as folder:
        smoke(Path(folder), str(Path(sys.argv[1]).resolve()))
