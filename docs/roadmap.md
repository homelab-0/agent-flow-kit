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
| 1 | [Limit forecasts and alerts](#limit-forecasts-and-alerts), [route rules](#route-rules), [one set of project instructions](#one-set-of-project-instructions), [install paths](#install-paths) | in progress |
| 2 | [Real sessions](#real-sessions), [the conversation that survives a limit](#the-conversation-that-survives-a-limit) | planned |
| 3 | [Worktrees](#worktrees), [second opinion and race](#second-opinion-and-race), [your own leaderboard](#your-own-leaderboard), [plan report](#plan-report) | planned |
| 4 | [Hooks](#hooks), [packs](#packs), [AFK inside other tools](#afk-inside-other-tools) | planned |
| 5 | [`afk serve` for agent clients](#afk-serve-for-agent-clients), [background runs](#background-runs), [account safety report](#account-safety-report) | planned |

Also planned, from the earlier list: routing for every discovered CLI (arrives with [real sessions](#real-sessions) and [packs](#packs)), work sources (issue trackers and webhooks), OpenTelemetry traces, and `afk flow`.

---

## Limit forecasts and alerts

**What you see.** Your limits wherever you already look, and a warning before a plan runs out instead of after.

```console
$ afk pools --line
claude 38% left · codex 71% left ↻9h · agy 55% left · grok ?
```

- `afk pools --line` prints one line for tmux, Starship or any status bar. A plan that will run out before its window resets is marked `!`; one that resets soon is marked `↻` with the time left; an unknown one shows `?`.
- `afk pools --waybar` prints the JSON a Waybar custom module reads: `text`, `tooltip` (the full `afk pools` report), `class` (`ok`, `warning`, `critical`, `unknown`) and `percentage`.
- An alert is raised once per window when a plan crosses a threshold you set, when it is projected to run out before its reset, or when it is about to reset with a lot unused.
- Alerts show as a line in the TUI. With `alerts.desktop` on they are also sent as desktop notifications.

**How it works.** The figures are the ones `afk pools` already has: each CLI's own report, reused for five minutes. Nothing new is asked of a vendor and no prompt is sent. `afk pools check` works out the alerts once and exits, so a timer or a status bar that already calls AFK every minute is all the scheduling it needs; `--line` and `--waybar` do the same check on each call. Which alerts have fired for which window is kept in `~/.local/state/afk/alerts.json`, so each fires once.

Desktop notifications use what the system has: `notify-send` on Linux and `osascript` on macOS. Where neither exists AFK says so once and keeps the TUI line.

**Settings.**

| Key | Default | Meaning |
|---|---|---|
| `alerts.at` | `[80, 95]` | percent of a window used at which to alert; an empty list turns these off |
| `alerts.pace` | `true` | alert when a window is projected to run out before it resets |
| `alerts.unused` | `25` | alert when a window resets within `alerts.unused_within` with at least this percent projected unused; `0` turns it off |
| `alerts.unused_within` | `"6h"` | how close to the reset the unused alert may fire |
| `alerts.desktop` | `false` | also send alerts as desktop notifications |

**Done when.** A status bar can show every plan from one command; each alert fires once per window in tests with a fixed clock; a projection never appears for a window that has no measured reading; the Config tab has the five rows.

## Route rules

**What you see.** Rules in your own words that the router can't break, shown by name on the route card when they apply.

```toml
[[route.rule]]
name = "security work goes to Claude"
task = ["security"]
use = ["claude"]

[[route.rule]]
name = "client code stays on paid plans"
repo = "~/work/acme/**"
never = ["free", "local", "gateway"]
```

**How it works.** A rule has a condition and an effect.

- Conditions: `task` (task kinds) and `repo` (a path pattern matched against the git root). A rule with no condition always applies.
- Effects: `use` (only these CLIs may take it), `never` (these may not). Both take CLI names, pool ids, or the classes `free`, `local`, `gateway` and `plan`.
- Rules narrow the candidates before scoring. They never add a route the router would not have had.
- When rules leave nothing, AFK reports no route and names the rule. It never ignores a rule to find one.
- A project's `.afk/config.json` may add rules, and they can only narrow further. This is how a repository says where its code may not go.
- `--explain` and the Why panel name each rule that applied and what it removed.

**Commands.** `afk rules` lists them, `afk rules add`, `afk rules remove <name>`, and `afk rules test "<prompt>"` shows what each rule does to a task. The Config tab has the same list with a form.

**Done when.** Every rule shows in `--explain --json`; a project rule can't widen routing; the no-route message names the rule; rules can be added, changed and removed without leaving the TUI.

## One set of project instructions

**What you see.** A project's rules reach whichever CLI takes the task. The route card warns when the chosen CLI would start without them.

**How it works.** `AGENTS.md` at the repository root is the source. Each CLI's manifest says which instruction files that CLI reads, with the version it was checked on. For a CLI that doesn't read `AGENTS.md`, AFK writes its file as a short pointer to `AGENTS.md` where the CLI supports including another file, and as a marked copy where it doesn't.

- AFK never overwrites a file it didn't write. A hand-written `CLAUDE.md` is shown as different, and you choose: keep both, or make it the source.
- Generated files carry a header saying AFK wrote them and from what. They are listed in `.git/info/exclude` unless you ask to commit them.
- Where a manifest doesn't say what a CLI reads, AFK says `unknown` and warns about nothing.

**Commands.** `afk instructions status`, `afk instructions sync`, `afk instructions adopt <file>`.

**Done when.** The status shows, for each installed CLI, the file it reads and whether it matches; no hand-written file is ever changed without a yes; the route card warning appears only for a CLI whose manifest is checked.

## Install paths

An install script that verifies the release checksum, a Homebrew tap, an AUR package and a Scoop bucket, alongside npm and `go install`. `afk update` learns each one. The README opens with the promise at the top of this page, and its recordings are made from the shipped binary.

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

**Open points.** Which interface each CLI offers on current versions, and whether permission requests come through it, must be checked against the real CLIs before each native driver is written.

## The conversation that survives a limit

**What you see.** When a plan hits its limit mid-conversation, AFK offers to carry on with another plan. You can also move a conversation yourself with `/switch <cli>`.

**How it works.** AFK writes a handoff note from what it already has: your prompts, the answers it showed you, the files changed since the conversation began and the diff. No model is asked to write it, so it works when the plan is already out. The note is shown before it is sent and you can edit it. The next CLI starts a new conversation from the note in the same folder.

- The note lives in `~/.local/state/afk/handoff/` and is linked from the run record.
- AFK reads nothing from a CLI's own transcript files; the note is built only from what passed through AFK.
- `route.failover` decides where a conversation may go, as it does for one-shot runs.
- With `/switch --summary` the outgoing CLI is asked for a summary first. That costs a turn, so it is never the default.

**Done when.** A conversation that starts on one CLI and is switched continues on another with the files and decisions intact, in tests with stub CLIs; the note is always shown first; a limit error in turn three offers the switch instead of ending the conversation.

---

## Worktrees

Runs that edit files without you watching get their own git worktree and branch (`afk/<run>`), under `~/.local/state/afk/worktrees/`. `afk worktrees` lists them, `afk runs apply <run>` brings a run's changes into your working copy, and `afk runs discard <run>` removes them. A worktree keeps changes out of your working copy. It is not a sandbox, and the docs say so wherever it is mentioned.

## Second opinion and race

**What you see.**

- `/second` sends the last answer, and the diff if files changed, to a CLI from a different vendor for review, read-only. The review appears under the answer.
- `afk race "<prompt>"` runs the task on two routes from different vendors, each in its own worktree, and shows both: time, exit status, files changed, the diff, and the result of your check command if you gave one (`--check "go test ./..."`). You keep one, or neither.
- AFK suggests a race when the top two scores are close and pacing shows a window about to reset with quota unused.

**How it works.** Both are ordinary runs under the usual limits: at most one session per plan at a time. Which answer you kept is recorded as a head-to-head result and feeds [your own leaderboard](#your-own-leaderboard).

**Done when.** A race leaves your working copy untouched until you choose; the kept side applies cleanly or says why not; `/second` never routes to the vendor that wrote the answer.

## Your own leaderboard

**What you see.** A "Your runs" view on the Benchmarks tab, and `afk bench mine`: for each kind of task, how each CLI and model did on your own work.

**How it works.** Run records gain the task kind, a hash of the prompt (the prompt itself only if `runs.keep_prompts` is on), and the signals that need no keypress: you picked a different row than the router, you ran the same prompt again on another route, which side of a race you kept, the exit status, and your check command's result. Ratings stay the strongest signal.

- A cell with fewer than five runs says `too few runs`. AFK doesn't turn three runs into a percentage.
- `route.learn` uses all the signals, each weighted and listed in the Why panel.
- A public index built from results people choose to share comes later. It will carry counts only: task kind, CLI, model and outcome.

**Done when.** The view matches the run records exactly; each signal has a test; turning `route.learn` off stops all of them moving scores.

## Plan report

`afk report` for a month: runs and time per plan, how much of each finished window was used at its last reading, the plan you barely touched, and token counts where the CLI reported them. A price comparison appears only for models whose list price is in the catalog and whose tokens were reported, and is labelled as list price. A window with no reading near its reset shows `unknown`, never a guess. This needs a small history of usage readings, kept in `~/.local/state/afk/usage-history.ndjson`.

---

## Hooks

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

## AFK inside other tools

- **`afk mcp serve`** makes AFK an MCP server over stdio, so a CLI you are already in can use your other plans. Tools: `route` (what AFK would pick and why), `run` (run a task on a route and return the answer, read-only unless you allowed more), `usage` (your pools) and `second_opinion`. A run started this way never routes back to the CLI that asked, and nested calls are refused.
- **`afk acp`** makes AFK an agent for any editor or app that speaks the Agent Client Protocol. The editor gets AFK's routing, streaming and permission requests through [real sessions](#real-sessions); AFK needs no editor plugin of its own.

Both are limited like an [API key](guides/serve.md): rate limits and the permission mode are set where you register them.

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

## Background runs

**What you see.** Send a task to the background and keep working. A list shows what is running, what is done and what needs you.

- `ctrl+b` in the composer, or `afk bg "<prompt>"`, starts a run in its own worktree.
- `afk queue add "<prompt>"` holds a task until a plan has room; `--when reset` waits for a window that is about to reset with quota unused.
- The Runs view lists each run as running, done, failed or needs you. From there: read the answer, see the diff, apply or discard it, or reply to continue that conversation.
- A run that needs a permission you haven't given waits as "needs you". It never guesses.
- Done, failed and needs-you raise [alerts](#limit-forecasts-and-alerts) and [hooks](#hooks).

**How it works.** One small supervisor process owns the runs and writes each run's events to a file the TUI reads, so closing AFK doesn't stop them. Everything you run unattended goes through one set of limits per plan: `limits.plan.concurrent` (default 1), `limits.plan.per_hour` (default 30) and `limits.plan.reserve` (default 30 percent of a window left untouched). They can be changed or switched off, like every default.

**Done when.** Two queued tasks on one plan run one after the other; a queue stops at the reserve and says so; closing and reopening AFK shows the same list; a needs-you run resumes when answered.

## Account safety report

`afk safety` shows, for each plan, the patterns vendors are known to look at: the most sessions at once, the hours with traffic, how much ran unattended, and whether a key or a network address exposes the plan to anything but you. Each line links the vendor's own policy page. Lines read "fine" or "worth a look", never "safe": no vendor publishes its thresholds, so AFK can't know them.
