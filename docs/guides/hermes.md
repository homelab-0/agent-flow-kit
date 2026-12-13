# AFK with Hermes Agent

[Hermes Agent](https://github.com/NousResearch/hermes-agent) is a self-hosted agent that stays running, talks to you in Telegram, Discord, Slack and other apps, keeps a memory and runs scheduled jobs. AFK works with it in two ways:

- **Hermes hands tasks to your CLIs.** With `afk mcp serve` registered in Hermes, Hermes's model can give a whole task to Claude Code, Codex or another CLI AFK picks. That CLI runs with its own tools, on its own sign-in, and Hermes gets the answer.
- **AFK answers Hermes's model calls.** A Hermes provider pointed at [`afk serve`](serve.md) reaches your local models and gateways through AFK, and your plans only when you allow it.

## Connect Hermes to AFK

```sh
afk hermes            # is Hermes here, does it have AFK, does it take over your CLIs' logins
afk hermes connect    # shows the changes, asks, then makes them with Hermes's own commands
```

`afk hermes connect` makes at most two changes, with Hermes's own commands, after showing them and asking:

| Command | Why |
|---|---|
| `hermes mcp add afk --command <afk> --args mcp serve --dir <folder>` | adds [`afk mcp serve`](mcp-serve.md) to Hermes. `--dir` (default: the folder you are in) is where runs work, and `--mode` what they may do there (`read-only` by default, or `edits`, `auto`, `yolo`, or `answer` for no folder at all) |
| `hermes config set auth.adopt_external_logins false` | stops Hermes taking over Claude Code's and Codex's saved logins (below). `--keep-logins` leaves the setting alone |

`-y` goes ahead without asking, and is needed outside a terminal. A step that is already done is left out. If Hermes already has an `afk` server, it keeps its `--dir` and `--mode` (to change them, `hermes mcp remove afk` and connect again), and one Hermes has switched off is switched back on. Last, `connect` checks with `hermes mcp test afk` that Hermes reaches AFK. Both commands work on the Hermes home that `HERMES_HOME` (or the active Hermes profile) points to, which `afk hermes` names when `HERMES_HOME` is set. If Hermes's gateway is running, restart it (`hermes gateway restart`) so it picks up the change.

Hermes connects to the server as `hermes-agent`. It isn't a CLI AFK routes to, so a run never goes back to it. It runs models from many makers, so its `second_opinion` calls pass `not_vendor`, and its `pick_model` calls pass `cli`. Hermes waits 300 seconds for a tool call by default; for a longer task its model can start `run` with `wait: false` and read the answer with `run_result`. A run started that way lives as long as the `afk mcp serve` that Hermes started: in a chat that is the chat, and with Hermes's gateway (which `hermes chat --oneshot` also starts in the background) it is the gateway, so a later one-shot can still ask for the answer.

## Your CLIs' logins

By default Hermes reads Claude Code's `~/.claude/.credentials.json` and Codex's `~/.codex/auth.json` when it has no login of its own for Anthropic or OpenAI, and refreshes them itself. Those refresh tokens work once: whichever program refreshes first leaves the other with a dead copy, so the CLI that AFK runs stops working ([Hermes's own note on this](https://hermes-agent.nousresearch.com/docs/user-guide/security)). `afk hermes` says when Hermes does this, and `afk hermes connect` turns it off.

Hermes can also sign in to Anthropic, OpenAI and xAI itself and call their services with those logins. Those are vendor plans used outside the vendor's own CLI. Anthropic does not allow third-party apps to use Claude plan logins, and Hermes's Anthropic sign-in is billed as extra usage, per token. AFK doesn't set any of these up. With Hermes's tasks going through AFK, each plan is used only by its own CLI.

## AFK as Hermes's model

### Direct model for the Hermes loop

Set up [direct inference](serve.md#direct-inference-for-agents) first. Give each instance its own agent key. On a PC with AFK's secret store available, use:

```sh
afk keys add hermes-pc --agent --keep
hermes config set providers.afk '{base_url: "http://127.0.0.1:8484/v1", api_mode: chat_completions, key_cmd: "afk keys show hermes-pc --reveal"}'
afk serve start
```

Select `afk/agent` in Hermes. Verify the real model context, streaming function calls and tool results before relying on it. Route auxiliary inference through the same provider or disable it, including any fallback to paid endpoints. In Kubernetes use a private authenticated connection and an AFK agent key available to that instance. Keep the separate MCP registration for delegated tasks. Neither registering MCP nor issuing a provider key changes the other path.

### CLI-backed provider

Make a router key for Hermes and keep a copy, so Hermes can read it from AFK each time instead of keeping it in a file (on a server with no keychain, make AFK's vault first with `afk secret vault init`, or no copy can be kept; if `afk keys add` says so, make the vault and run `afk keys rotate hermes --keep`):

```sh
afk keys add hermes --keep
hermes config set providers.afk '{base_url: "http://127.0.0.1:8484/v1", api_mode: chat_completions, key_cmd: "afk keys show hermes --reveal"}'
afk serve start       # or turn on host.serve and run afk host
```

Then pick `afk/auto` (or `afk/<task>`) from the `afk` provider in `hermes model`.

Hermes runs `afk keys show hermes --reveal` with no terminal. If your AFK vault is sealed with a passphrase, that works only while an `afk secret unlock` lasts (8 hours by default, `--ttl` to change it), so unlock before starting Hermes. A vault sealed with systemd-creds or held in the system keychain needs nothing. See [secrets](secrets.md).

What to expect:

- While `serve.plan_runs` is off, the default, these calls go only to local engines, gateways and free pools. That suits Hermes's side jobs (titles, summaries, compression) and a local model as its main model.
- With `serve.plan_runs` on, a call can reach your plans. Each step of Hermes's agent loop is then a fresh CLI run with the whole conversation sent again, and only Claude Code takes Hermes's tools today. For real work, Hermes handing the whole task over through `afk mcp serve` uses a plan far better.
- Hermes refuses a main model with less than 64K tokens of context. Many local models default to less (Ollama's `qwen3:8b` has 40,960), so raise the model's context first, for example `model.ollama_num_ctx` and `model.context_length` set to 65536 in Hermes.
- Images are refused, so point Hermes's vision jobs at a local vision model or another provider.

## Keep your plans to yourself

Hermes answers anyone you let talk to it in a chat app. If a plan answers those messages, through either way above, other people are using your subscription, which is the most common reason vendors close accounts. Keep Hermes's allowed users to yourself while it can reach your plans, and keep AFK's limits on (10 runs a minute, 500 a day and 2 at once by default, set on the `afk mcp serve` line and on the key). `afk safety` shows how each plan is being used.
