# AFK in your editor: `afk acp`

`afk acp` is an agent for any editor that speaks the [Agent Client Protocol](https://agentclientprotocol.com) (ACP), such as Zed. The editor starts it, opens a session in your project, and sends it your prompts. AFK routes each prompt the way it routes a task anywhere else, and runs it on the CLI and model it picks, on that CLI's own sign-in. AFK needs no editor plugin of its own.

Register it as a custom agent, with the command `afk acp`. In Zed, that goes under `agent_servers` in your settings:

```json
"agent_servers": {
  "AFK": { "type": "custom", "command": "afk", "args": ["acp"] }
}
```

## What you see

- AFK says which CLI and model it picked before the answer starts, as the agent's thinking.
- The answer appears as it is written, for a CLI whose output AFK can read as it comes (Claude Code, Codex). Other CLIs give their answer when they finish.
- The tools the CLI calls and the files it changes show as tool calls, each with its state. A changed file links to its place in the folder.
- A follow-up carries on the same conversation with the same CLI, as it does in AFK ([conversations](route-card.md#conversations)), while `session.follow` is on. A turn that fails leaves the conversation as it was. A new thread in the editor starts a new conversation, the way `/new` does in AFK.
- Stopping a turn from the editor stops the CLI. The turn ends as cancelled, and the conversation can go on.
- A turn that fails shows the error the CLI gave. Once a turn has shown an answer, a tool call or a file change, it isn't moved to another route when its CLI fails: the next CLI would start from changes you were shown as someone else's.

A prompt can take text, files you link (passed to the CLI by their path, as `@/path/to/file`) and files the editor embeds (passed with their text). Images and audio aren't taken yet.

## Modes

Each session has a mode, and the editor shows it: `read-only`, `edits`, `auto` and `yolo` are AFK's [permission modes](permissions.md). Sessions start in the mode `afk acp` was registered with, and can be moved from the editor to any mode up to it:

```sh
afk acp                 # starts in edits; read-only or edits
afk acp --mode auto     # starts in auto; read-only, edits or auto
afk acp --mode read-only
```

`edits` is the default, since you are watching the changes in your editor as they happen. `yolo` still needs the folder on AFK's trust list. The CLI asks no questions of its own: each runs headless in a mode it can honour without asking, as it does in AFK. Permission requests answered in the editor come with AFK's native drivers ([real sessions](../roadmap.md#real-sessions)).

## Limits

Like [`afk mcp serve`](mcp-serve.md), it has its limits on its command line:

| Flag | |
|---|---|
| `--mode <mode>` | the mode sessions start in, and the most they can be moved to |
| `--per-minute N`, `--per-day N`, `--concurrent N` | how many turns it lets through. The defaults are an AFK key's: 10 a minute, 500 a day and 2 at once. 0 turns that limit off |

Turns use your CLIs' own sign-ins, so `serve.plan_runs` doesn't apply. AFK's other routing settings still do, such as route rules and `route.allow_metered`. Turns are recorded like `afk -p` runs, with where `acp` ([afk runs](runs.md)). They fire the `run.start`, `run.end` and `run.failed` [hooks](hooks.md), but not `needs.you`: the editor shows you the failure itself. A turn may run for up to two hours.

Turns run in the session's folder itself, not in a worktree, since the editor shows that folder. A session at the root of the disk is refused.

## Safety

`afk acp` runs nothing for a call that came through [`afk serve`](serve.md), or from inside a run `afk mcp serve` started, found the same way `afk mcp serve` finds them. When it can't read the processes above it, it runs nothing rather than risk it.

## Protocol

`afk acp` speaks ACP version 1 over stdio, one JSON-RPC message per line, and answers a client asking for a newer version with version 1. It offers `initialize`, `authenticate` (there is nothing to sign in to: each CLI has its own sign-in), `session/new`, `session/set_mode`, `session/prompt` and `session/cancel`. It doesn't load old sessions (`loadSession` is off), connect the MCP servers an editor passes, or take batches.
