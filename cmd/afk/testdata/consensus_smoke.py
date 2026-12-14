"""Exercise a compiled Linux AFK in an isolated checkout with two offline CLIs."""

import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

STUB = """#!/bin/sh
set -eu
case "$*" in
    *--version*) echo "2.5.0"; exit 0;;
    *"auth status"*) echo '{"loggedIn":true,"subscriptionType":"max","authMethod":"claude.ai"}'; exit 0;;
    *"login status"*) echo "Logged in using ChatGPT"; exit 0;;
    *app-server*|*--input-format*|*--help*) exit 0;;
esac
case "$0" in
    */claude)
        test -f baseline
        echo A >> "$HOME/starts"
        cat "$HOME/number" > draft
        echo '{"type":"result","is_error":false,"result":"private"}';;
    */codex)
        test "$1" = exec || exit 0
        test -f baseline && test ! -e draft || exit 1
        echo B >> "$HOME/starts"
        cat "$HOME/number" > finished
        echo '{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":"private"}}'
        echo '{"type":"turn.completed","usage":{"input_tokens":5,"output_tokens":2}}';;
esac
"""


def smoke(home, binary):
    repo = home / "repo"
    repo.mkdir()
    tools = home / "bin"
    tools.mkdir()
    # Never fall through to real CLIs or inherit plan credentials.
    for tool in ("git", "sh", "cat", "uname", "env", "dirname", "basename"):
        (tools / tool).symlink_to(shutil.which(tool))
    for name in ("claude", "codex"):
        path = tools / name
        path.write_text(STUB)
        path.chmod(0o700)
    env = dict(HOME=str(home), PATH=str(tools), GIT_CONFIG_NOSYSTEM="1",
               AFK_LOCAL_ENGINES="off", AFK_SKIP_BENCHMARK_AUTOSYNC="1")

    def run(*args, status=0):
        result = subprocess.run(args, cwd=repo, env=env, text=True, input="yes\n",
                                capture_output=True, timeout=30)
        assert result.returncode == status, result
        return result

    run("git", "init", "-q")
    (repo / "baseline").write_text("original")
    run("git", "add", "baseline")
    run("git", "-c", "user.name=Test", "-c", "user.email=test@example.org",
        "commit", "-qm", "initial")
    starts = home / "starts"

    def pilot(command, expected, status, *flags):
        starts.write_text("")
        (home / "number").write_text("1")
        result = run(binary, "autopilot", "--json", "--check", command,
                     "--harness", "claude", *flags, "fix the parser for example 7", status=status)
        assert "".join(starts.read_text().splitlines()) == expected, result
        receipt = json.loads(result.stdout)
        assert receipt["starts"] == len(expected) <= receipt["max_starts"], receipt
        assert not run("git", "status", "--porcelain").stdout
        for private in ("private", "draft", "finished", "example"):
            assert private not in result.stdout + result.stderr, result
        return receipt

    cap = ["--max-starts", "3"]
    assert pilot('echo x > "$HOME/marker"', "", 0, "--preview", *cap)["preview"]
    assert not (home / "marker").exists()
    assert pilot("true", "", 1, *cap)["reason"] == "already-passing"
    assert pilot("echo x > artifact", "", 1, *cap)["reason"] == "check-modified-files"
    run("git", "config", "core.ignoreStat", "true")
    overwrite = "printf changed > baseline; exit 1"
    assert pilot(overwrite, "", 1, *cap)["reason"] == "check-modified-files"
    assert pilot("test -f draft && " + overwrite, "A", 1, *cap)["reason"] == "check-modified-files"
    run("git", "config", "--unset", "core.ignoreStat")
    assert pilot("false", "A", 1)["reason"] == "budget-exhausted"
    assert pilot("test -f draft", "A", 0, *cap)["reason"] == "improved"
    win = pilot("test -f finished", "AB", 0, *cap)
    trace = json.loads(run(binary, "runs", "task", win["verified_run"], "--json").stdout)
    assert [t["via"] for t in trace["turns"]] == ["start", "independent"]
    retry = pilot("false", "ABA", 1, *cap)
    assert retry["reason"] == "duplicate-patch", retry
    assert retry["attempts"][-1]["action"] == "retry"
    print("PASS autopilot preview, zero starts, caps, retry, verification and history")

    def race(number, command, expected, status, *flags):
        starts.write_text("")
        (home / "number").write_text(str(number))
        result = run(binary, "race", "--consensus", "--json", "--check", command,
                     "--harness", "claude", "--harness", "codex", *flags,
                     f"fix the parser for example {number}", status=status)
        assert "".join(starts.read_text().splitlines()) == expected, result
        assert not run("git", "status", "--porcelain").stdout, result
        for private in ("claude", "codex", "private", "draft", "finished", "example"):
            assert private not in result.stdout + result.stderr, result
        return json.loads(result.stdout)

    check = "test -f finished"
    race(0, 'echo x > "$HOME/marker"', "", 0, "--preview")
    assert not (home / "marker").exists()
    assert race(0, check, "A", 1)["reason"] == "approval-required"
    assert race(0, "test -f draft", "A", 0, "--allow-second")["reason"] == "passed"
    for command, status, basis in [(check, 0, "preferred"), ("false", 1, "skip")]:
        for i in range(3):
            ballot = race(i, command, "AB", status, "--learn", "--allow-second")
            assert ballot["consensus"]["trials"] == i, ballot
            assert len(ballot["sides"]) == 2
        forecast = race(3, command, "", 0, "--preview")["still-failing"]
        assert forecast["basis"] == basis, forecast
        final = race(3, command, "AB" if status == 0 else "A", status, "--allow-second")
        assert final["consensus"] == forecast, final
        if status:
            assert final["reason"] == "consensus-skip"
        else:
            saved = run(binary, "race", "review", final["race"], "--json")
            assert json.loads(saved.stdout) == final
        print("PASS", basis, forecast)
    assert pilot("false", "A", 1, *cap)["reason"] == "consensus-skip"
    print("PASS autopilot respects consensus exclusions")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as directory:
        smoke(Path(directory), Path(sys.argv[1]).resolve())
