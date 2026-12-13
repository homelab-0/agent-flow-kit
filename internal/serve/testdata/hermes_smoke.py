"""Optional Linux protocol check. See docs/development.md."""

import http.server
import json
import os
import pathlib
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request

# The test launches real HTTP listeners and an agent. Require a private PID
# and network namespace with only loopback, and an isolated temporary home.
if (
    not __debug__
    or {name for _, name in socket.if_nameindex()} != {"lo"}
    or os.getpid() != 1
):
    sys.exit("Run under unshare as described in docs/development.md")
cli, hermes, agentgateway = [
    str(pathlib.Path(x).resolve(strict=True)) for x in sys.argv[1:]
]


class Model(http.server.BaseHTTPRequestHandler):
    turns = 0

    def log_message(self, *args):
        pass

    def do_POST(self):
        data = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        assert self.path == "/v1/chat/completions"
        assert data.get("stream")
        assert data["model"] == "local-instruct"
        tools = [x["function"]["name"] for x in data.get("tools", [])]

        if "read_file" in tools:
            n = Model.turns
            Model.turns += 1
            if n:
                assert any(
                    m["role"] == "tool"
                    and m.get("tool_call_id") == "call_" + str(n - 1)
                    and "afk-file-ok" in str(m)
                    for m in data["messages"]
                )
        else:
            raise AssertionError("Hermes did not offer read_file")
        message = {"role": "assistant", "content": "afk-final-ok"}
        if n < 4:
            message = {
                "role": "assistant",
                "content": None,
                "tool_calls": [
                    {
                        "id": "call_" + str(n),
                        "type": "function",
                        "function": {
                            "name": "read_file",
                            "arguments": json.dumps(
                                {"path": str(root / f"sample{n}.txt")}
                            ),
                        },
                    }
                ],
            }
        finish = "tool_calls" if n < 4 else "stop"
        result = {
            "id": f"chatcmpl-{n}",
            "created": int(time.time()),
            "model": data["model"],
            "object": "chat.completion",
            "choices": [{"index": 0, "message": message, "finish_reason": finish}],
            "usage": {
                "prompt_tokens": 128,
                "completion_tokens": 15,
                "total_tokens": 143,
            },
        }
        stream = data.get("stream")
        if stream:
            if "tool_calls" in message:
                message["tool_calls"][0]["index"] = 0
            result["object"] = "chat.completion.chunk"
            result["choices"] = [{"index": 0, "delta": message, "finish_reason": None}]
            body = "data: " + json.dumps(result) + "\n\n"
            result["choices"] = [{"index": 0, "delta": {}, "finish_reason": finish}]
            body += "data: " + json.dumps(result) + "\n\ndata: [DONE]\n\n"
        else:
            body = json.dumps(result)
        self.send_response(200)
        self.send_header(
            "Content-Type", "text/event-stream" if stream else "application/json"
        )
        self.end_headers()
        self.wfile.write(body.encode())


with (
    tempfile.TemporaryDirectory() as tmp,
    http.server.ThreadingHTTPServer(("127.0.0.1", 17643), Model) as gw,
):
    root = pathlib.Path(tmp)
    for i in range(4):
        (root / f"sample{i}.txt").write_text(f"afk-file-ok {i}")
    threading.Thread(target=gw.serve_forever, daemon=True).start()
    env = {
        "HOME": tmp,
        "UV_OFFLINE": "1",
        "PATH": "/usr/bin:/bin",
        "HERMES_HOME": tmp + "/.hermes",
        "AFK_SKIP_BENCHMARK_AUTOSYNC": "1",
        "LANG": "C.UTF-8",
    }
    (root / ".config/afk").mkdir(parents=True)
    (root / ".config/afk/config.toml").write_text("""version=1
[gateway.gpu]
url="http://127.0.0.1:17642"
formats=["openai-chat"]
cost="free"
[serve]
listen="127.0.0.1:17641"
agent_gateway="gpu"
agent_model="local-instruct"
""")
    (root / "ag.yaml").write_text("""config:
  adminAddr: 127.0.0.1:17644
  readinessAddr: 127.0.0.1:17645
  statsAddr: 127.0.0.1:17646
llm:
  port: 17642
  models:
  - name: local-instruct
    provider: openAI
    params:
      model: local-instruct
      apiKey: fake
      baseUrl: http://127.0.0.1:17643/v1
""")

    k = (
        subprocess.check_output(
            [cli, "keys", "add", "hermes", "--agent"],
            env=env,
            cwd=tmp,
            stderr=subprocess.PIPE,
        )
        .decode()
        .strip()
    )
    (root / ".hermes").mkdir(exist_ok=True)
    (root / ".hermes/config.yaml").write_text(f"""auth:
  adopt_external_logins: false
model:
  context_length: 65536
  provider: afk
  default: afk/agent
providers:
  afk:
    base_url: http://127.0.0.1:17641/v1
    api_mode: chat_completions
    api_key: {k}
""")
    ps = []
    try:
        for cmd in [[agentgateway, "-f", "ag.yaml"], [cli, "serve"]]:
            with (root / cmd[1]).open("wb") as log:
                ps.append(
                    subprocess.Popen(
                        cmd, cwd=tmp, env=env, stdout=log, stderr=subprocess.STDOUT
                    )
                )
        time.sleep(1)
        if all(p.poll() is None for p in ps):
            p = subprocess.run(
                [
                    hermes,
                    "chat",
                    "--cli",
                    "-Q",
                    "--oneshot",
                    "-t",
                    "file",
                    "--max-turns",
                    "7",
                    "-q",
                    "Read four samples then finish",
                ],
                cwd=tmp,
                env=env,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                timeout=60,
                check=False,
            )
            if p.returncode != 0:
                print(p.stdout.decode(errors="replace").replace(k, "***")[-1200:])
            assert (
                p.returncode == 0 and b"afk-final-ok" in p.stdout and Model.turns == 5
            )
            ps[0].terminate()
            ps[0].wait(timeout=5)
            req = urllib.request.Request(
                "http://127.0.0.1:17641/v1/chat/completions",
                json.dumps(
                    {
                        "model": "afk/agent",
                        "messages": [{"role": "user", "content": "offline check"}],
                    }
                ).encode(),
                {"Authorization": "Bearer " + k, "Content-Type": "application/json"},
            )
            try:
                urllib.request.urlopen(req, timeout=5)
            except urllib.error.HTTPError as err:
                assert err.code == 502
            else:
                raise AssertionError("expected failure with gateway stopped")
            print(
                "Hermes completed four tool calls in five streamed requests. Offline gateway returned 502."
            )
        else:
            raise ValueError("startup")
    finally:
        for p in ps:
            p.terminate()
            p.wait(timeout=5)
        if sys.exc_info()[0]:
            for name in ["-f", "serve"]:
                print((root / name).read_text().replace(k, "***")[-780:])
