# Roadmap

This page is the plan for what AFK builds next, written as a spec: what you will see, how it works, the settings, and how we know each piece is done. Everything here is **planned**. The guides describe only what has shipped; when a feature below ships, its guide replaces its section here.

AFK's promise is one sentence: use every AI plan you pay for, from one place, without putting the accounts at risk. Each feature is measured against that.

## Rules every feature follows

These hold for everything below. A design that breaks one is wrong, however useful it looks.

1. **The vendor's own CLI does the work.** AFK starts each CLI on its own sign-in. It never copies, forwards or imitates a login. The one exception is the [vendor usage lookup](guides/pools.md#the-vendor-usage-lookup), which is off until you turn it on.
2. **No number is made up.** A usage figure comes from the plan's own CLI or reads `unknown`. A projection is always labelled as one ("at this rate") and is only drawn from a measured window.
3. **Warn, don't govern.** AFK tells you what tends to get accounts flagged and ships careful defaults. Every default can be changed or switched off.
4. **Everything is set from the TUI.** Each new setting gets a row on the Config tab and a key for `afk config`. Nobody should need to edit a file by hand.
5. **Subscriptions are enough.** Nothing here needs a pay-per-token key.
6. **No lock-in to a gateway or a framework.** Gateways, trackers and observability tools are integrations.
7. **One module per CLI.** What differs between CLIs lives in that CLI's manifest and module, so a CLI release changes one place.

## Order

Small, visible pieces first. Then the working loop, because two later features wait on it.

| Step | Features | State |
|---|---|---|
| 1 | [Install paths](#install-paths) | in progress |
| 2 | [Real sessions](#real-sessions), [the conversation that survives a limit](#the-conversation-that-survives-a-limit), [long-lived sessions](#long-lived-sessions) | in progress |
| 3 | [Worktrees](#worktrees), [second opinion and race](#second-opinion-and-race), [your own leaderboard](#your-own-leaderboard), [plan report](#plan-report) | shipped, with the follow-ups each section names |
| 4 | [Hooks](#hooks), [packs](#packs), [AFK inside other tools](#afk-inside-other-tools) | in progress: hooks shipped; packs shipped with route rules and leaderboards |
| 5 | [`afk serve` for agent clients](#afk-serve-for-agent-clients), [background runs](#background-runs) | in progress: tool calling through Claude Code shipped; `afk bg` and `afk queue` shipped |

Shipped from this list so far: limit forecasts and alerts, now described in [subscription pools](guides/pools.md#in-your-status-bar), route rules, now in [how routing works](guides/routing.md#route-rules), one set of [project instructions](guides/instructions.md), and the [account safety report](guides/safety.md).

Also planned, from the earlier list: routing for every discovered CLI (arrives with [real sessions](#real-sessions) and [packs](#packs)), work sources (issue trackers and webhooks), OpenTelemetry traces, and `afk flow`.

---

## Install paths

A Homebrew tap, an AUR package and a Scoop bucket, alongside the install script, npm and `go install`. Each is published by the release workflow from the same archives and checksums, and `afk update` already knows a Homebrew or Scoop install when it sees one. The README's recordings are made again from the shipped binary, on a machine with signed-in CLIs.

Shipped from this section: the [install script](getting-started/install.md#with-the-install-script), which checks the release's checksums and cosign signature, and `afk update` for it.

---

## Real sessions

**What you see.** A conversation in AFK: a follow-up remembers what came before, the answer appears as it is written, tool calls and file changes are shown as they happen, and when the CLI wants to do something that needs your say, AFK asks you.

```text
› add a --since flag to afk report
▸ codex · gpt-6.1-sol · medium                              run r-51c2

  reading cmd/afk/report.go …
  edit cmd/afk/report.go  +14 −2            allow? [y] once  [a] always  [n] no

› now add a test for it
▸ codex · same conversation · turn 2
```

**How it works.** Each CLI gets a session driver in its module. A driver starts the CLI, sends a turn, and reports what happens as one stream of events: text, tool call, file change, permission request, usage reading, turn finished, error. The TUI, `afk serve` and background runs all read that one stream.

| Driver | For | How it talks to the CLI |
|---|---|---|
| resume | any CLI with a resume flag | one headless run per turn, continued with the CLI's own session id; text streams where the manifest has a stream format. This ships first. |
| native | Claude Code, Codex | the CLI's own long-lived interface (Claude Code's stream-json input and output, Codex's app server), which also carries permission requests |
| ACP | CLIs that speak the Agent Client Protocol | one driver for all of them, which is also how the CLIs AFK can't route to yet become routable |

- The first turn is routed as today. Follow-ups stay on that route. `/new` starts a fresh conversation, `/route` routes the next turn again, and `/switch` moves the conversation to another plan (next section).
- A permission request is answered in AFK under your [permission mode](guides/permissions.md). A driver that can't carry requests runs as today: in a mode the CLI can honour without asking, and it says so.
- `/open` still hands you the CLI's own screen on the same conversation.
- Each driver records the CLI version it was checked on. A newer CLI falls back to the resume driver until the driver is checked again, and the Harnesses tab says so.

**Settings.** `session.follow` (default `true`: a follow-up continues the conversation), `session.driver.<cli>` (`auto`, `native`, `acp`, `resume`).

**Done when.** A three-turn conversation works on Claude Code and Codex with the third turn using what the first established; text streams; an edit can be approved or refused in AFK; stopping a turn leaves the conversation usable; all of it runs in tests against recorded CLI output, and has been checked once against each real CLI.

**So far.** The resume driver is in for Claude Code and Codex: follow-ups, the steps and the answer shown as they happen, `/new`, `/route` and `session.follow`, described in [conversations](guides/route-card.md#conversations). It runs in tests against stub CLIs that print each CLI's documented output. Not yet: the native and ACP drivers, permission requests answered in AFK, `session.driver.<cli>`, and the check against each real CLI.

**Open points.** Which interface each CLI offers on current versions, and whether permission requests come through it, must be checked against the real CLIs before each native driver is written.

## The conversation that survives a limit

Shipped: `/switch` with a handoff note, described in [moving a conversation to another CLI](guides/route-card.md#moving-a-conversation-to-another-cli). Not yet: AFK asking, on a limit, whether to switch there and then (today, with `route.failover = "any"`, it names the CLIs `/switch` can take the conversation to, and the prompt goes back in the input), and a check with real CLIs. Notes are kept in `~/.local/state/afk/handoff/`, beside the run records, not in `~/.local/state` as first planned.

---

## Long-lived sessions

A session AFK manages should never be compacted by its CLI. AFK keeps each CLI session under a threshold you set, and starts a fresh one with the context carried over when it's reached. Every session AFK starts can be listed and opened from AFK.

**Shipped (step 1).** The context meter and no compaction, described in [context and compaction](guides/route-card.md#context-and-compaction): each conversation's context window from the CLI's own figures (Claude Code's stream; Codex's own session file, which is the only place Codex reports them), `/context`, a run record's `context` and `dir`, a word under the answer when a CLI compacted anyway, and Claude Code's `DISABLE_AUTO_COMPACT=1` on every session AFK starts or reopens (`session.no_compact`, on the Config tab).

**Shipped (step 2).** Rollover, described in [starting afresh when the session fills](guides/route-card.md#starting-afresh-when-the-session-fills): `session.rollover` (`auto`, `ask`, `off`), `session.rollover_at` (70% of the reported window by default), `session.rollover_tokens` and `session.rollover_summary` on the Config tab; the summary, the note and the fresh session on the same CLI, model and effort; a full session rolled over at once with the refused task sent again; `/rollover`; `link` and `rolled_from` in run records. Not yet: per-CLI thresholds, rollover for gateway and local conversations, and raising Codex's own compaction limit for each launch (Codex compacts at its own limit, which its default puts above 70%; whether it caps a higher value is unchecked).

**Shipped (step 3).** [Sessions](guides/sessions.md): `afk sessions` and `afk attach`, `/sessions` and `/open #`, every session AFK started (turns here, background runs, race sides) opened in its CLI's own screen from the folder it ran in, and a background run waited for until it ends. Run records of background runs and race sides now keep `dir`. Following a run step by step shipped next: [`afk runs follow`](guides/runs.md#following-a-run) reads each run's events file, which runs in AFK, background runs and race sides write. Not yet: sessions opened from the route card (AFK doesn't learn their id), and a full Sessions view with keys.

**Next.**

1. **Follow-ups for more CLIs.** Grok, OpenCode (with `--standalone`, where its compaction can be turned off for one launch), Antigravity and Pi, each resume flag checked on an install first, so the meter and rollover cover them.
2. **With `afk host`** ([shipped](guides/host.md): the host passes every run's events on). Live attach, `context`, `compacted` and `rollover` run events, and rollover for background runs.

What each CLI can't do: Grok has no switch for one launch (only a global threshold in its own config, which AFK leaves alone unless you opt in), and the context figure in its session files doesn't match what it sends. Antigravity has no documented setting. Neither OpenCode nor Antigravity reports a window size.

---

## Worktrees

Shipped for served calls, described in [worktrees](guides/worktrees.md). A call through a key whose folder is in a git checkout, and whose mode edits, works on `afk/<run>` under `~/.local/state/afk/worktrees/`. `afk worktrees` lists the runs with changes waiting, and `afk runs diff`, `apply` and `discard` act on them, as do `d`, `a` and `x` on the Usage tab's run history. `serve.worktrees` switches it off. [Races](guides/race.md) use them too. Not yet: background runs, which will use the same worktrees when they ship.

## Second opinion and race

[Adaptive races](guides/race.md#adaptive-races) start one agent and offer a blind challenger when a patch repeatedly fails verification.

[Consensus routing](guides/race.md#consensus-routing) uses paired checks to prefer challengers that previously passed when the starter failed. Preview both failure scenarios with `afk race --consensus --preview --check cmd prompt`.

`afk race` has shipped, described in [racing two routes](guides/race.md): two vendors at once in worktrees of their own, `--check`, keep one side or neither (now or with `afk race keep`), and the choice saved in both run records. `/second` has shipped too, described in [a second opinion](guides/route-card.md#a-second-opinion): the last answer and the changes since its task go to another vendor's CLI, read-only, and the review is printed under the answer. The [terminal inbox](guides/race.md#race-inbox) compares finished patches and handles blind decisions. Automatic race suggestions are still planned.

**What you see.**

- `/second` sends the last answer, and the diff if files changed, to a CLI from a different vendor for review, read-only. The review appears under the answer.
- `afk race "<prompt>"` runs the task on two routes from different vendors, each in its own worktree, and shows both: time, exit status, files changed, the diff, and the result of your check command if you gave one (`--check "go test ./..."`). You keep one, or neither.
- AFK suggests a race when the top two scores are close and pacing shows a window about to reset with quota unused.

**How it works.** Both are ordinary runs under the usual limits: at most one session per plan at a time. Which answer you kept is recorded as a head-to-head result and feeds [your own leaderboard](#your-own-leaderboard).

**Done when.** A race leaves your working copy untouched until you choose; the kept side applies cleanly or says why not; `/second` never routes to the vendor that wrote the answer.

## Your own leaderboard

Shipped, described in [your runs](guides/routing.md#your-runs): `afk bench mine` and the Benchmarks tab's Your runs view show, per kind of task, how each CLI and model did on your own runs. Run records now keep a hash of the task, whether you launched AFK's pick from the route card or picked another row, and routing reads every signal (ratings, races kept, the race check, the exit status, card picks, the same task sent again elsewhere), each listed in the Why panel. Not yet: `runs.keep_prompts` (records keep only the hash), and the public index.

**What you see.** A "Your runs" view on the Benchmarks tab, and `afk bench mine`: for each kind of task, how each CLI and model did on your own work.

**How it works.** Run records gain the task kind, a hash of the prompt (the prompt itself only if `runs.keep_prompts` is on), and the signals that need no keypress: you picked a different row than the router, you ran the same prompt again on another route, which side of a race you kept, the exit status, and your check command's result. Ratings stay the strongest signal.

- A cell with fewer than five runs says `too few runs`. AFK doesn't turn three runs into a percentage.
- `route.learn` uses all the signals, each weighted and listed in the Why panel.
- A public index built from results people choose to share comes later. It will carry counts only: task kind, CLI, model and outcome.

**Done when.** The view matches the run records exactly; each signal has a test; turning `route.learn` off stops all of them moving scores.

## Plan report

Shipped, described in [the plan report](guides/report.md): `afk report` for a month, with runs and time per plan, each finished window's use at its last reading near the reset (`unknown` otherwise), the plans barely touched, and token counts, from `~/.local/state/afk/usage-history.ndjson`. Not yet: token counts for runs other than served calls, and the price comparison, which waits on list prices in the catalog.

`afk report` for a month: runs and time per plan, how much of each finished window was used at its last reading, the plan you barely touched, and token counts where the CLI reported them. A price comparison appears only for models whose list price is in the catalog and whose tokens were reported, and is labelled as list price. A window with no reading near its reset shows `unknown`, never a guess. This needs a small history of usage readings, kept in `~/.local/state/afk/usage-history.ndjson`.

---

## Hooks

Shipped, described in [hooks](guides/hooks.md): `[[hook]]` in config.toml, the seven events below, the event as JSON on stdin and placeholders in the arguments, `afk hooks` (list, add, remove, test), and the Hooks group in the Config tab. Output goes to `~/.local/state/afk/hooks.log`. Not yet: the needs-you of background runs, which arrives with them.

**What you see.** Your own command runs when something happens in AFK.

```toml
[[hook]]
on = "run.end"
run = ["notify-send", "AFK", "{cli} finished in {duration}"]
```

Events: `route.chosen`, `run.start`, `run.end`, `run.failed`, `needs.you`, `limit.alert`, `conversation.switch`. The event is passed as JSON on stdin, and a few fields can be placed in the arguments. A hook is an argument list, never a shell string. It has ten seconds, its failure never fails a run, and its output goes to AFK's log. Hooks come only from your own config: a project file or a pack can't define one.

## Packs

**What you see.** `afk pack add <git url>` brings in someone else's setup: CLI manifests, benchmark sources, route rules, skills and MCP server definitions.

**How it works.** A pack is a git repository with an `afk-pack.toml` and folders of the same files AFK already reads. A pack holds data, not programs.

- It is pinned in `afk.lock` by commit and content hash. `afk pack update` shows what changed before applying it.
- Anything in a pack that names a command AFK would run (a manifest's CLI and its arguments, an MCP server's start command) is listed when you add it, and nothing is used until you accept. A manifest's commands must start with the CLI it describes.
- Your own files always win over a pack's.
- For this to cover new CLIs, a manifest must say everything about launching a CLI and reading its answer. Moving the last of that out of AFK's code is part of this work, and it is what makes the remaining discovered CLIs routable.

**Commands.** `afk pack add|list|show|update|remove`, and a Packs view in the TUI.

**Shipped so far.** Packs with route rules (`rules.toml`) and leaderboards (`bench.toml`, https only, never a key or a local file), pinned by commit and content hash, shown before install and before each update, and in the Config tab's Packs group. See [Packs](guides/packs.md). CLI manifests, skills and MCP server definitions in packs are next.

## AFK inside other tools

- **`afk mcp serve`** makes AFK an MCP server over stdio, so a CLI you are already in can use your other plans. Tools: `route` (what AFK would pick and why), `run` (run a task on a route and return the answer, read-only unless you allowed more), `usage` (your pools) and `second_opinion`. A run started this way never routes back to the CLI that asked, and nested calls are refused.
- **`afk acp`** makes AFK an agent for any editor or app that speaks the Agent Client Protocol. The editor gets AFK's routing, streaming and permission requests through [real sessions](#real-sessions); AFK needs no editor plugin of its own.

Both are limited like an [API key](guides/serve.md): rate limits and the permission mode are set where you register them.

**Shipped so far.** `afk mcp serve`, with all four tools, its limits on its command line, runs that never go back to the CLI that asked (when AFK knows that CLI by the name it gives, or by `--from`), and no handing work on from inside its own runs or a call through `afk serve`. See [AFK inside your CLI](guides/mcp-serve.md). `afk acp`, as an ACP version 1 agent: routed turns in the session's folder, the answer and tool calls streamed, follow-ups on the same conversation, cancel, modes up to its `--mode`, and its limits on its command line. See [AFK in your editor](guides/acp.md). Not yet: permission requests answered in the editor (they come with the native drivers), loading old sessions, and the MCP servers an editor passes.

---

## `afk serve` for agent clients

**What you see.** Tools that expect a normal model endpoint can use `afk serve`: tool calling, JSON answers, the Responses format and multi-turn conversations.

**How it works.**

- **Tool calling.** The caller's tools are offered to the CLI through a small MCP server that AFK runs for that request, with the CLI's own tools switched off. When the model calls one, AFK ends the turn and returns the call to the caller in the format it asked in. The caller's tool result continues the same CLI conversation.
- **JSON answers.** `response_format` is honoured where the CLI can enforce a schema. Elsewhere AFK checks the answer against the schema and returns an error if it doesn't fit; it never repairs an answer silently.
- **`/v1/responses`**, without stored responses.
- Each CLI's manifest gains a `completion` block: the flags that switch its own tools off, how it is given the MCP server, and the version this was checked on. A CLI without one answers text only and refuses tool requests with a clear error.
- `serve.plan_runs` stays off by default, with the same warning.

**Done when.** An OpenAI client and an Anthropic client can each run a two-step tool call through Claude Code and Codex in tests with recorded output; a CLI without a `completion` block returns 400 for a tool request; the conformance checks in `afk keys test` cover all of it.

**Shipped so far.** Tool calling, through Claude Code: the caller's tools are offered through `afk mcp tools`, a call comes back as OpenAI `tool_calls` or Anthropic `tool_use`, whole or streamed, and a CLI without a `completion` block gets 400. See [Tool calling](guides/serve.md#tool-calling). Not yet: a `completion` block for Codex, JSON answers, `/v1/responses`, and the conformance checks in `afk keys test`.

## Background runs

**What you see.** Send a task to the background and keep working. A list shows what is running, what is done and what needs you.

- `ctrl+b` in the composer, or `afk bg "<prompt>"`, starts a run in its own worktree.
- `afk queue add "<prompt>"` holds a task until a plan has room; `--when reset` waits for a window that is about to reset with quota unused.
- The Runs view lists each run as running, done, failed or needs you. From there: read the answer, see the diff, apply or discard it, or reply to continue that conversation.
- A run that needs a permission you haven't given waits as "needs you". It never guesses.
- Done, failed and needs-you raise [alerts](guides/pools.md#limit-alerts) and [hooks](#hooks).

**How it works.** One small supervisor process owns the runs and writes each run's events to a file the TUI reads, so closing AFK doesn't stop them. Everything you run unattended goes through one set of limits per plan: `limits.plan.concurrent` (default 1), `limits.plan.per_hour` (default 30) and `limits.plan.reserve` (default 30 percent of a window left untouched). They can be changed or switched off, like every default.

**Done when.** Two queued tasks on one plan run one after the other; a queue stops at the reserve and says so; closing and reopening AFK shows the same list; a needs-you run resumes when answered.

**Shipped so far.** `afk bg "<prompt>"`, with `list`, `show`, `stop` and `remove`: each run in a worktree of its own, kept by a supervisor that is started on demand, outlives the terminal and ends when idle. Runs are recorded with `where: "bg"` and fire `run.start` and `run.end`. `afk queue add`, with `--when reset`, and the `limits.plan.*` settings, on the Config tab too: a plan with no room is left out of a run's route, and a run with nowhere left to go waits and says why. See [Background runs](guides/background.md). Not yet: the Runs view and `ctrl+b`, needs-you runs, and alerts for done and failed runs.

## The secret store, continued

`afk secret` and `afk:` references keep a key in the OS keychain today, or in AFK's encrypted vault on a machine with none ([keys and secrets](guides/secrets.md)). Still to come, in this order:

- Writing a key to HashiCorp Vault or 1Password with `afk secret set <name> --in ...` (reading them works today: `vault://` and `op://` with a service account or Connect). Bitwarden Secrets Manager and Infisical after that.
