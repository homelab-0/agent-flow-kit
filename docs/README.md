# AFK documentation

AFK runs the best agent CLI on your machine for the task in front of you. These pages cover what AFK does today, how to use it, and the exact formats it reads and writes.

Anything not built yet is marked **Planned**. The [roadmap](roadmap.md) specifies what comes next, feature by feature.

## Getting started

- [Install](getting-started/install.md): the install script, npm, `go install`, a release archive, or from source
- [Quick start](getting-started/quickstart.md): your first routed session in five minutes

## Guides

- [The composer and the route card](guides/route-card.md): typing a task and running it inside AFK, conversations, the route card, the keys, the Why panel, the receipt
- [AFK Pilot](guides/pilot.md) opens a floating browser companion for one reviewed text answer at a time with `afk pilot --text`, or a [voice panel for web searches](guides/pilot.md#search-by-voice-on-sway-or-hyprland) on Sway and Hyprland
- [Talk with Pilot](guides/pilot.md#talk-in-a-linux-terminal) keeps a short Linux terminal conversation with optional speech, streamed text and interruptible readback
- [Pilot voice](guides/pilot-voice.md) benchmarks speech models and transcribes a short clip on a Linux CPU without using plan quota
- [The control panel](guides/control-panel.md): the Harnesses, Benchmarks, Skills, MCP, Usage, Config and API tabs, and `afk status`
- [Skills](guides/skills.md): one copy of every skill, synced into each CLI, with drift you decide on
- [MCP servers](guides/mcp.md): one list of MCP servers, written into each CLI in its own format, with a tools/list test
- [AFK in your editor](guides/acp.md): `afk acp`, so an editor that speaks the Agent Client Protocol gets AFK's routing, streaming and conversations, with its routes in the model picker
- [AFK's state on your terminal tab](guides/terminal-status.md): idle, working, done or error shown on AFK's tab in a terminal that reads it, such as Orca
- [Which model a sub-agent should use](guides/advise.md): `afk advise` and the `pick_model` tool answer, for the CLI you are in, which of its own models a sub-agent should run on
- [AFK inside your CLI](guides/mcp-serve.md): `afk mcp serve`, so the CLI you are in can hand a task to your other plans or ask another vendor for a second opinion
- [AFK with Hermes Agent](guides/hermes.md): `afk hermes connect` lets Hermes hand tasks to your CLIs and stops it taking over their logins; `afk serve` as Hermes's model
- [Project instructions](guides/instructions.md): one `AGENTS.md` that reaches every CLI, and a warning before a CLI starts without it
- [How routing works](guides/routing.md): task kinds, scoring, the rules no route can break, your own route rules (`afk rules`), effort
- [The assist model](guides/assist.md): `afk assist`, an optional local, gateway or plan model that proposes (a shorter instruction file, as a diff) while AFK's code decides
- [Hooks, plugins and commands in each CLI](guides/extensions.md): every CLI's hooks, plugins, commands, output styles and status line, with what each hook runs, turned off and on in place
- [Best practices and usage](guides/insights.md): `afk insights` checks your CLIs' setup against AFK's best practices, with the evidence and source for each, and sums your runs by kind of task and model
- [Account safety report](guides/safety.md): `afk safety` shows, for each plan, the sessions at once, the hours with traffic, the unattended runs, the keys that can run it and where `afk serve` listens, each reading "fine", "worth a look" or "nothing to go on", with a link to the vendor's own policy page
- [A CLI's own files and settings](guides/harness-files.md): each CLI's global instructions, sub-agents and settings, shown and edited where the CLI keeps them, and adopting what your CLIs already have
- [Agent CLIs (harnesses)](guides/harnesses.md): which CLIs AFK supports, what `afk harness` shows, and installing one the way its vendor says to
- [Subscription pools](guides/pools.md): how AFK knows how much of each plan is left, and a CLI that runs on an API key in place of its plan
- [Local models](guides/local-models.md): Ollama, LM Studio, llama.cpp, vLLM, SGLang, KoboldCpp, Docker Model Runner and other engines on this machine, found and routed to
- [Model gateways](guides/gateways.md): routing to a LiteLLM-style gateway without exposing a plan login
- [Keys and secrets](guides/secrets.md): a key you paste goes to your OS keychain and config holds only `afk:<name>`; `afk secret` lists, rotates, tests and removes them
- [Permission modes](guides/permissions.md): read-only, ask, edits, auto and yolo, per CLI, and `afk trust`
- [One-shot answers (`-p`)](guides/print-mode.md): headless runs with failover
- [Worktrees](guides/worktrees.md): runs nobody is watching edit a worktree of their own, and `afk runs apply` or `discard` decides what reaches your checkout
- [Background runs](guides/background.md): `afk bg` sends a task off to run in a worktree of its own while you keep working, kept by a supervisor that outlives your terminal; `afk queue` holds tasks until a plan has room, under per-plan limits
- [Autopilot](guides/autopilot.md) verifies a bug and works within a limit of one to three agent starts
- [Racing two routes](guides/race.md): `afk race` gives the task to two vendors at once, each in a worktree, and you keep one side or neither
- [Hooks](guides/hooks.md): your own commands, run when a run ends or fails, AFK needs you, a plan reaches a limit, or a conversation moves to another CLI
- [Packs](guides/packs.md): `afk pack add <git url>` brings in someone else's route rules and leaderboards, pinned by commit and hash, shown before they are installed and before every update
- [The plan report](guides/report.md): `afk report` looks back over a month on your plans: runs, how much of each window was used by its reset, tokens, and the plans you barely touched
- [AFK as an API](guides/serve.md): `afk serve` and API keys, so a gateway can route through AFK or use one CLI's subscription, and embeddings from a local engine
- [The web UI](guides/web.md): your runs as they happen, their changes to apply or throw away, a timeline of every plan limit (Claude's Fable limit included), the month's report, route rules and settings, in a browser on this computer
- [afk host](guides/host.md): one AFK process in the background that runs queued work, reads your plans' usage near each reset, passes every run's steps on as they happen, and offers AFK's local API on a socket only you can open
- [Signing a CLI in on another machine](guides/remote-signin.md): `afk host` runs the CLI's own sign-in on a server and hands you the vendor's link and code; no login is ever copied
- [Sessions](guides/sessions.md): `afk sessions` lists every CLI session AFK started, and `afk attach` opens one again, background runs included
- [Run records and receipts](guides/runs.md): what is saved after each session
- [Scripting AFK](guides/scripting.md): `--explain --json` and `--launch-plan` for scripts and front ends

## Reference

- [Command line](reference/cli.md): every command, option and exit code
- [Configuration](reference/configuration.md): files, project settings and environment variables
- [JSON formats](reference/json.md): explain, route, launch plan, harnesses, pools and run records
- [Harness manifests](reference/harness-manifests.md): how each CLI is described, and overriding one
- [Benchmark catalog](reference/benchmark-catalog.md): the format the router scores from, and `afk bench sync`
- [Compatibility and deprecation](reference/deprecation.md): how renamed settings, fields and files keep working, and for how long

## More

- [Roadmap](roadmap.md): the spec for the features being built next
- [Security and privacy](security.md): what AFK reads, what it never stores, and the login rules
- [Development](development.md): architecture, tests and the parity fixtures
