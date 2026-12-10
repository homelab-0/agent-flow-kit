# AFK inside your CLI: `afk mcp serve`

`afk mcp serve` is an MCP server. Add it to the CLI you work in, and that CLI's model can hand a task to your other plans: ask Codex from inside Claude Code, or have Claude check a plan Codex wrote. Each run uses that CLI's own sign-in, the same way AFK always runs it.

Add it to one CLI:

```sh
claude mcp add afk -- afk mcp serve
codex mcp add afk -- afk mcp serve
```

In [Hermes Agent](https://github.com/NousResearch/hermes-agent), add it under `mcp_servers` in `~/.hermes/config.yaml`:

```yaml
mcp_servers:
  afk:
    command: afk
    args: [mcp, serve]
```

Hermes connects as `hermes-agent`. It isn't a CLI AFK routes to, so a run can't go back to it, and it runs many makers' models, so its `second_opinion` calls name `not_vendor` (below) and its `pick_model` calls name `cli`.

Or add it to every CLI AFK manages, through [AFK's own list](mcp.md):

```sh
afk mcp add afk -- afk mcp serve
afk mcp sync
```

In the MCP tab, press `a` and type `afk afk mcp serve`, then `s` to sync.

## Its tools

| Tool | What it does |
|---|---|
| `route` | which CLI and model AFK would pick for a task, and why, without running anything |
| `pick_model` | which of the asking CLI's own models a sub-agent should run on, and the name to give it, without running anything (see [afk advise](advise.md)) |
| `run` | runs a task on the route AFK picks and returns the answer, with the route and the run's id. `cli` (and `model`) pin it to one CLI |
| `run_result` | the answer of a run started with `wait: false`: still going (and on which CLI), or its answer. `wait_s` waits up to 240 seconds for it to end |
| `usage` | each plan's usage and what is left, as each CLI reports it, the same as `afk pools`. Anything a CLI doesn't report shows as unknown |
| `second_opinion` | a model from another vendor reviews an answer, plan or change, read-only, and returns its review |

A task that may take longer than your client waits for a tool call (Hermes waits 300 seconds by default) can start with `wait: false`. `run` then answers at once with an id such as `mcp-3f9a01c2`, and `run_result` with that id says whether the run is still going or gives its answer. The run holds one of the server's `--concurrent` places until it ends. The server keeps these runs in memory and keeps the answers of the last 50 that ended. When the server stops (your client closes it, or it gets a signal) it stops the runs still going and waits up to a minute for each CLI to put its work away. With `--concurrent 0` nothing caps how many run at once apart from the per-minute and per-day limits.

The model in your CLI sees only what it passes to the tool, so `run` and `second_opinion` say to give the whole task. The CLI that runs it starts fresh in the folder and knows nothing of your conversation.

`run` and `second_opinion` aren't marked read-only to your CLI, even in `read-only` mode: each one starts a CLI and spends a plan, so your CLI may ask before it calls them.

## It never asks itself

- A task never goes back to the CLI that asked, as long as AFK knows which CLI that is. AFK reads the CLI's name when it connects (Claude Code says `claude-code`, Codex says `codex-mcp-client`). The name wins over `--from`, so one registration synced into every CLI still knows each one. `--from <cli>` is for a CLI whose name AFK doesn't know. Without it, `run` and `route` say they may route back to that CLI, and `second_opinion` refuses, because AFK can't be sure the review goes to another vendor.
- `second_opinion` goes to a CLI whose model comes from another maker. From Claude Code, Codex or Grok may review, but Claude may not. The reviewer has to be on its own plan and able to run read-only. A CLI or agent that runs several makers' models (OpenCode, pi, Cursor, Copilot, Hermes) passes `not_vendor`: who made the model that wrote the answer (`anthropic`, `openai`, `google`, `xai`, `moonshot`, `alibaba`), or that model's name when it is a Claude, GPT, Gemini, Grok, Kimi or Qwen model. Without it AFK can't tell whose model is asking, and refuses. A CLI that runs one maker's models may pass it too, when the answer came from someone else: Codex asking about Grok's answer with `not_vendor: xai` gets neither OpenAI nor xAI.
- An `afk mcp serve` inside a run another `afk mcp serve` started refuses `run` and `second_opinion`, so CLIs can't hand a task back and forth through it. Each CLI a run starts is told so in its environment. Codex keeps most variables from its MCP servers, so AFK also looks at the processes above it: if one of them is `afk mcp serve`, it refuses. This guard is for `afk mcp serve` only. A run in `edits`, `auto` or `yolo` can still start a CLI from its shell, as any command can.
- A call that came through [`afk serve`](serve.md) is refused by every tool, found the same two ways. Whoever called `afk serve` isn't you, and through `afk mcp serve` they could reach your plans whatever `serve.plan_runs` says.
- AFK reads the processes above it from `/proc` on Linux and with `ps` on macOS. When it can't read them, `run` and `second_opinion` refuse rather than risk it; `route` and `usage` still answer, since they run nothing. Windows gives a process's name but not its command line, so there, inside any `afk` (its own TUI included), `run` and `second_opinion` refuse as well.
- A CLI that starts its MCP servers from a background service, or in a sandbox with processes of its own, hides the processes above, and then only the environment can tell. Don't register `afk mcp serve` in such a CLI on a machine that runs `afk serve` for others.

## Limits, set where you register it

Like an [API key](serve.md), the server has its limits on its command line:

```sh
claude mcp add afk -- afk mcp serve --mode read-only --per-minute 5
```

| Flag | |
|---|---|
| `--mode <mode>` | what a run may do: `read-only` (default), `edits`, `auto` or `yolo` ([permission modes](permissions.md)). `answer` gives runs no folder: the CLI runs in an empty folder with its tools, MCP servers and skills off, as an `afk serve` key with no folder does |
| `--dir <folder>` | where runs work. By default this is the folder the CLI started the server in, which is usually your project. A server started at the root of the disk (Claude Desktop does that) won't start without `--dir` or `--mode answer` |
| `--from <cli>` | the CLI that asks, when its MCP client name doesn't say |
| `--per-minute N`, `--per-day N`, `--concurrent N` | how many runs it lets through. The defaults are an AFK key's: 10 a minute, 500 a day and 2 at once. 0 turns that limit off |

`second_opinion` always runs read-only, or in answer mode when the server has no folder. In `edits`, `auto` and `yolo`, a run in a git checkout works in a [worktree](worktrees.md) of its own while `serve.worktrees` is on, and its reply says which branch holds the changes.

Runs use your CLIs' own sign-ins: it is you, asking from one of your CLIs on this machine, so `serve.plan_runs` doesn't apply. AFK's other routing settings still do, such as route rules, `route.allow_metered` and the trust list for `yolo`. Runs are recorded like `afk -p` runs, with where `mcp` ([afk runs](runs.md)).

The server speaks MCP 2025-06-18 and 2024-11-05 over stdio, one JSON-RPC message per line. It doesn't take batches. A call your CLI cancels stops its run and gets no answer.

The limits count per server. Each CLI session starts its own `afk mcp serve`, so two sessions open at once get the limits twice over. The per-day count starts from the runs recorded in the last 24 hours, so it holds across restarts. A call that never reaches a CLI, such as one naming a CLI it doesn't know or a model that CLI doesn't list, uses none of them.
