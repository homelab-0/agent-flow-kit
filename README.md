<div align="center">

<img src="docs/assets/esc.gif" width="312" alt="Esc, the AFK mascot: a mint keycap that shuffles over to a hammock, climbs in and dozes off">

# AFK

**Use every AI plan you pay for, from one place, without putting the accounts at risk.**

[![CI](https://github.com/homelab-0/agent-flow-kit/actions/workflows/ci.yml/badge.svg)](https://github.com/homelab-0/agent-flow-kit/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/homelab-0/agent-flow-kit)](https://github.com/homelab-0/agent-flow-kit/releases)
[![npm](https://img.shields.io/npm/v/@homelab0/afk)](https://www.npmjs.com/package/@homelab0/afk)
[![Go Report Card](https://goreportcard.com/badge/github.com/homelab-0/agent-flow-kit)](https://goreportcard.com/report/github.com/homelab-0/agent-flow-kit)
[![License](https://img.shields.io/github/license/homelab-0/agent-flow-kit)](LICENSE)

AFK finds the agent CLIs you have installed (Claude Code, Codex, OpenCode, Grok, Gemini, Copilot and more), picks the best one for the task in front of you, and starts it with the right model and effort. Each CLI runs on its own sign-in: AFK never copies, forwards or imitates a login.

[Install](#install) · [Quick start](#quick-start) · [How routing works](#how-routing-works) · [Supported CLIs](#supported-clis) · [Roadmap](#roadmap) · [Contributing](#contributing)

</div>

> [!WARNING]
> AFK is pre-release and under active development. The command-line interface and config format may change before 1.0.

<p align="center">
  <img src="docs/assets/demo.gif" width="800" alt="AFK in a terminal: Esc wakes up, the task is routed to Claude Code, the route card shows the alternatives, the session runs, and Esc returns with a receipt">
</p>

---

## Why AFK

If you pay for more than one AI coding plan, or use a mix of plans, free models and a local gateway, you're choosing between them all day: which CLI, which model, how much effort, and whether that subscription has anything left this window. AFK makes that choice for you, shows you why, and gets out of the way.

- **Compare models on your machine.** Press Space in Benchmarks to pin a model and compare scores across tasks. Preview a [five-question trial](docs/reference/benchmark-catalog.md#try-a-model-yourself) with `afk bench eval --free opencode/big-pickle`. Only `--run` sends the questions to OpenCode. `afk bench models --tested` compares completed trials.
- **See every reported model.** `afk bench models --task complex` lists scores, sources and unranked models. `afk bench models --free --local` shows remote zero-price offers and local engines. [How AFK checks prices](docs/reference/benchmark-catalog.md#free-and-local-models).
- **Routes on evidence.** It weighs each model's benchmark score for the kind of work, how much is left in each subscription pool, and cost. Quick tasks (a typo, one tool call) run at low effort on a light model, free and local ones first; reviews never go to them. A prompt that names an MCP server goes to a CLI that has it.
- **Shows its work.** A route card shows the pick, the reason, the pool headroom, and the best option from every other installed CLI before anything starts. You can take it, pick another, or change the effort.
- **A place to work from.** Type a task and AFK routes it, runs it and shows the answer, then takes the next one. `ctrl+o` opens the chosen CLI's own interface instead, with nothing wrapped around it. When it exits, AFK prints a receipt (time, exit status, pool before and after, files changed and commits) and you are back in AFK for the next prompt.
- **Your CLIs, your logins.** AFK routes to whatever you have installed and signed in, and never hands a plan login to a gateway: gateway routes run with a separate config and the gateway's own key.
- **One binary.** AFK is a single static Go binary with no runtime dependencies.

**[AFK Pilot](docs/guides/pilot.md)** brings a text companion to your desktop. Run `afk pilot --text`, paste a question and review the destination and cost before sending. AFK checks CLI sign-ins in parallel and rechecks the route when you send. **Stop** cancels an in-progress review, even if the reply is already on its way. Choose **Float** in a supported browser to keep the panel above your work or use the tab. Pilot ships inside AFK and opens only on request.

**[Search by voice with Pilot](docs/guides/pilot.md#search-by-voice-on-sway-or-hyprland)** uses a small desktop panel. Bare `afk pilot` can open it on Sway or Hyprland when Quickshell and a supported Chromium or Chrome are installed. Speech is recognized on your computer. You approve the exact words of each search before Google gets them, and page answers are short quotations. You set up a global Stop key first. The guide covers [setup](docs/guides/pilot.md#what-the-panel-needs), [limits](docs/guides/pilot.md#what-the-voice-panel-shares) and a [supervised first session](docs/guides/pilot.md#try-a-supervised-session).

On Linux, [`afk pilot voice`](docs/guides/pilot-voice.md) transcribes up to 30 seconds on your CPU with whisper.cpp and a local speech model. Compare models on your own labeled clips with `afk pilot voice bench`, then use `afk pilot voice --auto` to favor accuracy before speed. Recording requires PipeWire and a fresh code. Review the text yourself and copy only what you want to use. Voice uses no plan quota.

**[Talk with Pilot](docs/guides/pilot.md#talk-in-a-linux-terminal)** keeps a short conversation in memory on Linux. Run `afk pilot talk` and type a question. Use `/voice` for one locally transcribed turn or `/speak` to toggle readback. Answers start in local-only mode. Type `/auto` to review other benchmark-ranked routes.

On Linux Wayland, [`afk pilot writer`](docs/guides/pilot.md#try-writer-on-linux) inserts your exact words in a temporary LibreOffice Writer window without a model or plan quota. To draft a note, run `afk pilot writer --compose` and type `auto` to review AFK’s pick, cost and exact prompt before one send. A plan uses subscription allowance. An explicit Ollama tag keeps drafting and planning local. Approve the edit and Print Preview separately. The document closes without saving. This experiment requires a working Stop shortcut and additional desktop software.

## Install

With the install script, on Linux and macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/homelab-0/agent-flow-kit/master/install.sh | sh
```

It downloads the release archive for your machine into `~/.local/bin`, and installs it only when its SHA-256 matches the release's checksums file. When [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) is installed it also verifies that file's signature, and stops if that fails. See [install](docs/getting-started/install.md#with-the-install-script) for its settings.

With npm (Node 18 or newer):

```sh
npm install -g @homelab0/afk   # installs the `afk` command
npx @homelab0/afk              # or run it without installing
```

The npm package carries a prebuilt binary for Linux, macOS and Windows (x64 and arm64). npm picks the one for your machine; nothing is downloaded by an install script. The release publishes `@homelab0/afk` only once every platform package downloads, and `afk update` checks the same before it installs. Release candidates are under the `next` tag (`@homelab0/afk@next`).

With Go 1.26 or newer:

```sh
go install github.com/homelab-0/agent-flow-kit/cmd/afk@latest
```

Or download an archive from [GitHub releases](https://github.com/homelab-0/agent-flow-kit/releases). Before publishing to npm, the release workflow downloads all six archives and verifies their SHA-256 checksums and the cosign signature. It then checks a clean npm install on Linux x64 against the build. See [install](docs/getting-started/install.md) for how to verify them and for building from source.

`afk version` shows which build you have, and `afk update` moves it to the newest release the way it was installed (the install script, npm, bun, pnpm, mise, `go install`, or Homebrew once its tap exists), after showing what it will do. If mise's supply-chain check turns afk away as too new, it explains that and offers to approve afk alone ([details](docs/getting-started/install.md#updating)). `afk harness update <name>` does the same for an agent CLI. AFK needs no `bash`, `jq` or `yq`: everything runs in the one binary.

## Quick start

See which agent CLIs AFK found:

```console
$ afk harness
Agent CLIs · 12 of 13 supported CLIs installed

  CLI       VERSION   SIGN-IN        INSTALLED WITH  EFFORT      UPDATE WITH
  claude    2.1.332   authenticated  mise            low..max    mise upgrade
  codex     0.172.0   authenticated  mise            low..ultra  mise upgrade
  opencode  2.4.2     authenticated  mise            low..high   mise upgrade
  ...
```

Open `afk` in a project and type a request like “Explain this project and show me where to start.” Press **Enter** to let AFK pick an agent and run the task. For ideas, press **?** at an empty prompt. Pick an example with ↑ or ↓ and press Enter to edit it. Only the next Enter sends it.

Try typing **why this agent?** after an answer. **Tab** shows how AFK chose the agent without sending another request. **Enter** sends the question to the agent. Look for the same hint with **show tests**, **where was I?** or **how much context is left?** Try **start over** and Tab to preview the command, then Esc to keep chatting.

With Claude Code or Codex, just type a follow-up like “Which test should I read first?” Use `/context` to check reported usage and see whether AFK can carry the conversation into a fresh session. Use `/new` to change the subject. Type `/` to browse commands. You can search by action, too. Type `/read only` and press Enter to see `/mode read-only` in the prompt. Press Enter again to apply it.

Long local conversations can continue in a fresh session on the same engine and model. Free and subscription gateway routes also support [session handoff](docs/guides/route-card.md#starting-afresh-when-the-session-fills). AFK checks the original endpoint again before sending any history. If the route is unavailable, the draft stays with you.

Here's a coding task in the [interactive prompt](docs/guides/route-card.md).

```text
$ afk
› add a --since flag to afk report
▸ claude · sonnet · medium · ran here                    run r-51c2
  Read cmd/afk/report.go
  edit cmd/afk/report.go

Added --since to afk report.

  ✓ claude exited 0 · 38s · pool 62% → 61% · 1 file changed

  ↳ claude / sonnet · medium · same conversation · turn 2 · 5% of 1M
› now add a test for it
```

If you ask about a file, look for a read or shell step above the answer. A receipt saying **no tools reported** means AFK saw no tool or file activity in that turn. If a read, edit or passing test claim lacks matching activity, AFK explains what to double-check. Type `/evidence` for the last answer or `/recheck` to draft a follow-up. You decide whether to send it. [How evidence works](docs/guides/route-card.md#checking-an-answer).

**Press Ctrl+T to find tests without losing your draft.** AFK looks for Go, Node, Python and Rust conventions in your Git project. In a [trusted folder](docs/guides/permissions.md), press **r** then **y** to test the current files in a copy without starting an agent. Or press **Enter** in the project panel to check the next answer. Press **?** at an empty prompt for editable examples. [Explore a project](docs/guides/route-card.md#explore-a-project).

**Returning to a project?** Press **Ctrl+R** at an empty prompt for a [recap and editable next step](docs/guides/route-card.md#continue-work). See what changed, which checks ran, and which agent AFK would use. Press **Enter** to edit or **t** to find tests. No agent starts until you send a task.

Open [`/memory`](docs/guides/route-card.md#project-memory) to review recent checks and your model ratings. Press **n** to save a next step or **d** to record a decision. Next time, press **c** to turn the notes into an editable draft. AFK waits for you to send it.

**Which agent works best here?** Use `/rate` after a chat turn. After three distinct rated tasks for the same CLI, model and task class, [AFK can use your checkout history](docs/guides/routing.md#checkout-ratings) to break close calls. When that changes the pick, the route explanation names the agent that would otherwise have led. Run `afk bench mine` to see the counts.

**Try two similar tasks.** Run `afk --explain --task coding "fix parser.go"` and then try `"fix parser.py"`. Once you’ve rated enough work in each area, [AFK can pick different agents](docs/guides/routing.md#task-areas) for the two requests. It shows which agent would have led without the area ratings. Neither preview starts an agent.

For a specific suite, use `/verify go`, `/verify python`, `/verify npm` or `/verify rust`. To allow one optional repair, use `/mode edits` and `/verify fix go`. [What runs and when](docs/guides/route-card.md#run-an-independent-check).

`/new` starts a fresh conversation, `/route` routes the next task again, `/switch <cli>` carries the conversation on with another CLI from a handoff note (when a plan runs out, say), and `/harness`, `/model` and `/effort` pin a choice. `/open` reopens the last run's session in the CLI's own screen, and `/sessions` lists every session AFK started ([`afk sessions`, `afk attach`](docs/guides/sessions.md)). The line above the input shows how full the session's context window is, from the CLI's own figures (`/context` says where they came from), and AFK turns Claude Code's auto-compaction off for every session it starts or reopens (`session.no_compact`). At 70% of a reported window, or sooner if another turn like the last could fill it, AFK quietly carries the conversation into a fresh native session. Keep typing or inspect the handoff with `/context` (`session.rollover_at`, `/rollover`). And `/second` has a CLI from another vendor review the last answer and its changes, read-only. See [the composer and conversations](docs/guides/route-card.md).

Give the task on the command line and AFK shows the route card first. `↵` opens the pick in its own screen:

```sh
afk "make the settings page responsive"
```

Ask what it would pick, without starting anything:

```sh
afk --explain "refactor the parser"
afk --explain --json "fix a flaky test"   # machine-readable
```

Get one answer and exit. If the CLI fails to start or hits a sign-in, quota or rate limit, the next best CLI answers:

```sh
afk -p "what does internal/router/select.go do?"
afk -p --task review "review the last commit"
```

### The route card

<p align="center">
  <img src="docs/assets/route-card.png" width="720" alt="The route card: claude picked with effort high, the reason, pool headroom, and the best route from every other installed CLI, gateway and local model">
</p>

| Key | Does |
|---|---|
| `↵` | start the selected route |
| `↑` `↓` / `j` `k` | pick another row (on the MCP and Skills tabs `k` keeps a change instead, so use `↑` there) |
| `tab` | change the effort, within what that CLI supports |
| `e` | edit the prompt and route again |
| `y` `y` | yolo: the CLI acts without asking for permission (press twice; only in a [trusted](docs/guides/permissions.md#yolo-stays-deliberate) git repository) |
| `?` | why this route: benchmark, pool, cost and effort |
| `esc` | cancel; nothing is started |

`-y` / `--yes` skips the card and starts the router's pick. When the session ends, Esc comes back with a receipt:

<p align="center">
  <img src="docs/assets/receipt.png" width="720" alt="The receipt after a session: exit status, time, pool before and after, files changed, and a one-key rating">
</p>

After a session you can rate the pick (`1` solved, `2` partly, `3` wrong pick). Runs are saved to `~/.local/state/afk/runs/`.

### The control panel

AFK is also where you manage your agent CLIs. In AFK, use `/2` through `/9` from the prompt, or run `afk status` (`tab` cycles through the tabs; `esc` or `q` closes it): Harnesses, Benchmarks, Skills, MCP, Usage, Config and API. Settings are changed on the Config tab, so you don't have to edit a file by hand. The pictures below are from the design. What each tab does today is in [the control panel](docs/guides/control-panel.md).

<table>
  <tr>
    <td width="50%"><img src="docs/assets/tab-harnesses.png" alt="Harnesses tab: every installed CLI with version, sign-in, routes, skills, MCP and updates"><br><sub><b>Harnesses.</b> Every CLI on the machine, its sign-in, updates, and new ones to adopt.</sub></td>
    <td width="50%"><img src="docs/assets/tab-benchmarks.png" alt="Benchmarks tab: models ranked by score for a task class, with the effective score after headroom and cost"><br><sub><b>Benchmarks.</b> What the scores say per task class, and what AFK picks today.</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/assets/tab-skills.png" alt="Skills tab: one set of skills synced into every harness, with drift detection"><br><sub><b>Skills.</b> One source of skills, synced into each harness's own format.</sub></td>
    <td width="50%"><img src="docs/assets/tab-mcp.png" alt="MCP tab: MCP servers and gateways written into every harness's config"><br><sub><b>MCP.</b> MCP servers and gateways, written into every harness's config.</sub></td>
  </tr>
</table>

### Did the agent actually fix it?

After a background run, compare the same trusted check on the original commit and the proposed patch. AFK runs both twice in fresh folders, reverses the order on the second pair and reports inconsistent results. This uses no model calls.

```sh
afk runs diff r-1c04
afk runs prove r-1c04 --check "go test ./parser -run TestEscapes"
```

Add `--learn` to let repeatable improvements and regressions guide future routing in this checkout. AFK waits for three distinct patches per CLI, model and task class. Inspect the evidence with `afk bench mine --json` or [remove a vote](docs/guides/routing.md#learn-from-a-verified-fix).

A check that already passed gets its own verdict. Add `--apply` to bring in a repeatable fail-to-pass change only if your checkout is clean and still at the original commit. The check runs with your user privileges. [See the limits and all verdicts](docs/guides/worktrees.md#compare-a-check-before-and-after).

### Give a fix a start budget

```sh
afk autopilot --max-starts 2 --check "go test ./parser -run TestEscapes" "Fix escaped delimiters"
```

AFK verifies the bug twice on the last commit before spending a start. If the check already passes, it starts no agent. It can try an independent solution or retry once within your budget, stops on a verified fix and leaves the patch for review. The default is one start. Add `--preview` to see a possible path without running the check or any agents. Press **P** on the Usage tab for guided setup. [Autopilot decisions and limits](docs/guides/autopilot.md).

**Resume from here.** Type `/checkpoint` after a turn, close AFK and run `afk resume` in the same Git folder tomorrow. Press **C** on a saved turn in Usage → Runs to try another direction. AFK checks for file changes and waits for your next instruction. [Saving checkpoints and choosing a new agent](docs/guides/resume.md).

**Flight Recorder** shows why AFK spent each start. Select a task in Usage → Runs and press **F**, or use `afk runs flight <run>`. See verification, remaining starts, patch differences and what a smaller budget would have changed. Replay uses the saved results and starts no agents. [Reading a flight](docs/guides/autopilot.md#flight-recorder).

### Start with one agent

```sh
afk race --adaptive --check "go test ./parser -run TestEscapes" "Fix escaped delimiters"
```

AFK tests the first patch and its base twice each. If the patch fails both times and the results are stable, AFK offers a challenger on another subscription. Type `yes` to start it. Passing patches, missing patches and uncertain checks stop after one agent. [Adaptive races and automation](docs/guides/race.md#adaptive-races).

### Judge the patches before you see the names

```sh
afk race --blind --check "go test ./parser -run TestEscapes" "Fix escaped delimiters"
```

Two CLIs work from the same commit on separate plans. AFK randomizes A and B, tests each patch against the original twice, and shows the verdicts. Type `d a` or `d b` to inspect a diff, or use **Inspect patch** in the web Inbox. Choose a patch or neither to reveal the agents. [Blind review and its limits](docs/guides/race.md#blind-patch-review).

### Is a second agent worth a plan start?

```sh
afk race --consensus --preview --check "go test ./parser" "Fix escaped delimiters"
afk race --consensus --learn --check "go test ./parser" "Fix escaped delimiters"
```

Preview shows what AFK would do if the first patch still failed or broke a passing test. It launches no agents or checks. On a real run, a repeatable failure can trigger an offer to use a different plan. AFK prefers challengers that passed when the first agent failed and can skip a second start after repeated misses. [Consensus rules and limits](docs/guides/race.md#consensus-routing).

### See where two agents disagree

```sh
afk race inbox
```

Reopen pending blind and adaptive pairs from the terminal, or press **i** on the Usage tab. Press **c** to count identical and different file changes without showing names. Press **d** to see how A's finished patch differs from B's. Review uses the saved worktrees and starts no agents. [Race inbox and comparison](docs/guides/race.md#race-inbox).

### Pick up where another CLI stopped

When a background job leaves a partial fix, inspect it with `afk runs diff <run>`, then press **R** in Runs or use `afk runs recover <run>`. Pick a CLI and give it a fresh instruction. AFK queues a copy of the patch on that CLI's own plan and keeps the original for comparison. Use `afk runs task <new-run>` to trace the handoff and `afk runs prove` to check the combined result. [How recovery works](docs/guides/background.md#recover-a-patch).

## Usage

```
afk [options] [prompt]                  the composer, or the route card for a prompt
afk -p [options] prompt                 one answer, then exit
afk --explain [options] [prompt]        the choice and the alternatives
afk status [--tab <tab>]                the control panel
afk harness [--all] [--json]            the agent CLIs on this machine
afk harness scan                        ask every CLI again for its plan and models
afk harness add|update|remove|login|doctor <name>
afk pools [--line|--waybar|check|clear] how much of each plan is left
afk rules [add|set|remove|test]         rules routing can't break
afk advise --cli <cli> task             which of that CLI's own models a sub-agent should use
afk harness files|settings              each CLI's own instructions, sub-agents and settings, in place
afk harness adopt                       take on the MCP servers, skills and files your CLIs already have
afk harness extensions [on|off]         each CLI's hooks, plugins and commands, switched in place
afk instructions [sync|link|adopt]      one set of project instructions
afk skills [status|sync|diff|remove]    one copy of every skill, in every CLI
afk mcp [status|sync|test|add|remove]   one list of MCP servers, in every CLI
afk mcp serve                           AFK as an MCP server: your other plans, from inside a CLI
afk hermes [connect]                    Hermes Agent: hand tasks to your CLIs, leave their logins alone
afk acp                                 AFK as an agent for an editor that speaks ACP (Zed and others)
afk keys [add|set|rotate|revoke]        AFK's own API keys
afk serve [--listen host:port]          AFK as a model API for gateways
afk pilot inspect                      inspect one Linux window locally, read-only
afk pilot stop-test                    test a global Stop shortcut on Linux, with confirmation
afk pilot writer                       insert and preview exact text without a model (Linux Wayland)
afk pilot writer --compose             review one AFK draft request (auto) or choose a local Ollama tag
afk pilot                              open the voice panel on Sway or Hyprland, or the text companion elsewhere
afk pilot --text                       open the text companion in your browser
afk pilot --print                      print the text companion's one-time local link
afk pilot stop                         end a voice panel session, for a global shortcut you set up (Linux)
afk pilot talk                         keep a conversation in the terminal, with optional local speech (Linux)
afk pilot voice [bench|scores]         transcribe a short recording, or compare local speech models (Linux)
afk host [start|stop|restart|status|install|uninstall]  AFK in the background: queued runs, usage readings, the local API, sign-ins from another machine
afk web [open|status|signout]           the web UI: runs, their changes, every plan limit, settings
afk gateway models                      what each gateway model is and costs, and whether routing can pick it
afk local hw [--json]                   this machine's GPUs and their memory, CPU, memory and disk, for local models
afk local gpu [--once] [--json]         how busy each GPU is now and whose programs hold it
afk local idle [--json]                 the local models runs hold, the ones AFK lets go after local.idle, and the servers it stopped: AFK's, other engines', or others'
afk local models [--json] [model]       which models can run here: what your engines hold, Hugging Face repos, and catalogs you turn on
afk local sources [on|off|add|rm|refresh|token] where those lists come from: Hugging Face, this machine, LM Studio's picks, the Local AI registry, your own catalogs
afk local search <words|owner/repo>     GGUF models on Hugging Face; for a repo, how each quantization fits here
afk local engines [--json]              Ollama, llama.cpp, LM Studio, Strata, KoboldCpp, Lemonade and MLX here: installed, running, the build for this GPU, their models
afk local engine add|update|remove|start|stop <engine>   install an engine its vendor's way, or run its server on 127.0.0.1
afk local engine url add <address>      an engine of your own on this machine, by its address
afk local pull|load|rm <model>          download a model into Ollama, llama.cpp or LM Studio, and check how it fits in Ollama and llama.cpp
afk local pulled [--json]               the models each engine has, AFK's checks of them, and recipe weights AFK pulled
afk local run|stop <recipe>             run a catalog recipe in its pinned container (docker or podman), server on 127.0.0.1
afk local ps [--json]                   the containers AFK started and their state
afk local run <recipe> --native         run a vLLM recipe without a container, on the vLLM release its image carries
afk local vllm [rm <version>]           the vLLM environments AFK installed for native runs
afk local bench <model|recipe>          time how fast a model reads and writes here; kept as measured on this PC
afk state [move]                        where AFK keeps its state, and moving it on purpose
afk worktrees                           runs whose changes wait in a worktree
afk runs prove <run> --check "command"  compare the same check before and after a patch
afk runs recover <run>                  continue a background patch in another worktree
afk runs flight <run> [--json | --diff]  inspect a timeline, replay budgets or compare patches
afk runs task <run> [--json]            trace saved turns across switches, rollovers and recovery
afk runs follow|events <run>            what a run does, step by step, live or after
afk runs diff|apply|discard <run>       look at, bring in or remove those changes
afk race [--blind] [--check cmd] prompt compare two vendors and choose a patch
afk autopilot --check cmd prompt        verify a fix within --max-starts 1..3
afk race --adaptive --check cmd prompt  offer a challenger if checks fail twice
afk race --consensus --check cmd prompt use paired history or add --preview
afk race inbox [--json]                 review pending blind races
afk race compare <race> [--diff|--json] compare the two finished patches
afk bg prompt                           send a task to the background, in its own worktree
afk queue add [--when reset] prompt     hold a task until a plan has room
afk config get|set|edit|path|migrate    your settings
afk trust add|list|remove [dir]         where yolo may run
afk bench models [--free] [--local]    inspect models, prices and task coverage
afk bench eval --local MODEL          preview a coding trial, add --run to start
afk bench sync [--json]                 refresh the benchmark catalog
afk bench mine [--json]                 how each CLI and model did on your own runs
afk report [--month YYYY-MM]            a month on your plans: runs, windows used, tokens
afk insights [checks|usage]             your setup against best practices, and runs by kind of task and model
afk safety [--days n]                   how each plan is being used: sessions at once, hours with traffic, keys
afk assist [shorten <file>]             the optional assist model: where its text goes, a shorter instruction file as a diff
afk hooks [add|remove|test]             your own commands when a run ends, fails or needs you
afk secret [ls|set|rm|doctor ...]       AFK's own secret store: your keychain, or its encrypted vault
afk resume [run] [--auto] [--preview]   continue from a private checkpoint in this Git folder
afk sessions / afk attach <session>     the CLI sessions AFK started, and opening one again
afk logos                               how this terminal draws AFK's logos: the CLIs', the local engines' and the model families'
afk pack add|list|show|update|remove    someone else's route rules and leaderboards, from git
afk update [--check] [-y]               update afk itself
afk version
```

| Option | Meaning |
|---|---|
| `-p`, `--print` | one-shot answer; the prompt comes from the arguments or stdin |
| `--task <kind>` | `coding` (default), `quick`, `complex`, `review`, `architecture`, `webdev`, `research`, `security`; guessed from the prompt when not given |
| `--prefer <mode>` | `balanced` (default), `cheap` (free and local first), `best` (strongest model for the kind) |
| `--harness <cli>` | use only this CLI |
| `--model <id>` | use this model |
| `--effort <level>` | `low`, `medium`, `high`, or higher where the CLI supports it |
| `--explain`, `--dry-run` | show the decision and the best route per CLI; start nothing |
| `--json` | machine-readable output for `--explain` and `-p` |
| `--mode <mode>` | the permission mode: `read-only`, `ask` (default), `edits`, `auto` or `yolo`, translated into each CLI's own flags ([permission modes](docs/guides/permissions.md)) |
| `--yolo` | the same as `--mode yolo`; only in a trusted git repository (`afk trust add <dir>`) |
| `--pass <arg>` | pass one argument through to the CLI unchanged (repeatable) |
| `-y`, `--yes` | skip the route card |
| `--` | everything after it is the prompt. A prompt that starts with a command's name (`afk -- harness is slow`) needs it. So does a prompt of one word, which otherwise gets "not an afk command" (`afk deploy`); `-p` sends one too; `afk hooks add <event>`, and `afk pack add` with a url, a path or a flag, are always the command, so a mistake in one is reported as an error rather than sent to a CLI, and a short line that looks like a mistyped `secret`, `local` or `gateway` command (`afk secret list`) names the command it looks like instead of starting a run ([details](docs/reference/cli.md)) |

The full reference is in the [command line reference](docs/reference/cli.md); everything else is in the [documentation](docs/README.md).

## How routing works

For each installed CLI, AFK considers every model that CLI can run (when the CLI lists the models your account has, only those; a model the plan lacks is never offered, by routing or anywhere in the control panel) and scores it on:

1. **Fit for the task.** Public benchmark results for that kind of work (coding, review, architecture, and so on).
2. **Pool headroom.** How much is left in that subscription's window, as each plan's own CLI reported it: Codex's rate limits, Claude Code's own usage read (a `get_usage` control request, no turn), and Antigravity's own usage figures. On a business, team or enterprise seat that means the monthly cap the workspace sets (Codex's monthly credit limit, Claude's usage credits) when the CLI reports one; Copilot's monthly allowance shows on its Usage card with the opt-in lookup, but Copilot is no routing pool ([company plans](docs/guides/pools.md#business-team-and-enterprise-plans)). A limit a plan puts on some models alone, such as Claude's weekly Fable limit, is tracked apart from the plan: when it is nearly spent AFK routes around that model only ([limits on some models alone](docs/guides/pools.md#limits-on-some-models-alone)). A plan nothing has reported shows `usage unknown` and counts neither for nor against a route; AFK never estimates usage and never sends a prompt to read it. It asks a provider with a CLI's saved login only if you turn that on for that CLI (off by default). A pool that just hit a quota or sign-in error is marked down for a while.
3. **Cost.** Subscription, free, local or metered. `--prefer cheap` favours free and local models; `--prefer best` ignores cost. Pay-per-token routes are off unless you turn them on (`route.allow_metered`). That includes a CLI that runs on an API key in place of its plan, such as Claude Code with `ANTHROPIC_API_KEY` set: AFK says so wherever the CLI is shown and doesn't route to it unasked ([a CLI on an API key](docs/guides/pools.md#a-cli-on-an-api-key)). A spent plan's extra usage (Codex's credits, Claude's extra usage) is billed beyond the plan too: with `route.allow_metered` on it is a last resort, used only when no other route is left ([extra usage](docs/guides/pools.md#extra-usage)).

Effort starts from the task kind and goes up for harder work, within what the CLI supports. Two rules are fixed: a review never goes to a free or local model, and a plan login is never sent through a gateway.

You can add rules of your own, and routing never breaks one. When your rules leave no route, AFK tells you which rule did it and starts nothing.

```sh
afk rules add "security work goes to Claude" --task security --use claude
afk rules add "client code stays on paid plans" --repo "~/work/acme/**" --never free,local,gateway
```

See [route rules](docs/guides/routing.md#route-rules).

Press `?` on the route card to see the working:

<p align="center">
  <img src="docs/assets/why.png" width="720" alt="The Why panel: task class, benchmark score and when it was measured, pool factor, cost class, effort change and its reason, and the effective score">
</p>

## Supported CLIs

| CLI | Command | Discovery | Routing |
|---|---|:---:|:---:|
| Claude Code | `claude` | ✓ | ✓ |
| Codex CLI | `codex` | ✓ | ✓ |
| OpenCode | `opencode` | ✓ | ✓ |
| Grok CLI | `grok` | ✓ | ✓ |
| Antigravity CLI | `agy` | ✓ | ✓ |
| Gemini CLI | `gemini` | ✓ | planned |
| GitHub Copilot CLI | `copilot` | ✓ | planned |
| Cursor Agent | `cursor-agent` | ✓ | planned |
| Kiro CLI | `kiro-cli` | ✓ | planned |
| Qwen Code | `qwen` | ✓ | planned |
| Kimi Code | `kimi` | ✓ | planned |
| Pi | `pi` | ✓ | ✓ |
| Devin CLI | `devin` | ✓ | planned |

Discovery reports each CLI's version, how it was installed (mise, npm, bun, pnpm, Homebrew, uv, pipx, cargo or self-managed), the command that updates it, its effort levels, and whether it is signed in. For sign-in AFK asks the CLI's own status command where it has one (`claude auth status`, `codex login status`, `kiro-cli whoami`, `cursor-agent status`, `devin auth status` and others; see [how each CLI is checked](docs/guides/harnesses.md#how-each-cli-is-checked)). It reads the exit code, or for a CLI that exits 0 either way, only the field or words that give the answer. Copilot, which has no status command, falls back to the GitHub CLI's login, so AFK asks `gh auth status` and shows `signed in via gh`. For a CLI without one it looks at whether a login file exists and is larger than 4 bytes (an empty `{}` counts as none), and says `login on disk` or `no login on disk`. It never opens a credential file. Where AFK can't tell, it says `unknown`. A mise shim counts only when mise has really downloaded the tool behind it, and AFK never runs a shim to check that or to read its version, so a "lazy" CLI a system mise config declares isn't installed by looking at it. The sign-in status command does run through the shim of an installed CLI, with mise told to stay offline and not install anything ([details](docs/guides/harnesses.md#mise-shims)).

Where a CLI reports them, AFK also reads the plan it is on and the models that plan can use. A CLI that listed its models is routed only to those, whatever the benchmark catalog says. AFK keeps each answer for five minutes; `afk harness scan` asks every installed CLI again and prints what each said, and `discovery.auto = false` stops AFK asking by itself.

A CLI that isn't installed can be installed from AFK, the way its vendor says to. `afk harness add <name>` takes the first of the vendor's ways your machine can run (its install script, npm, Homebrew or WinGet), shows the command and asks before anything runs. A vendor's install script is downloaded and kept for you to read first, and is never piped into a shell. `--method` picks another way, and `i` on the Harnesses tab does the same. See [how a CLI is installed](docs/guides/harnesses.md#how-a-cli-is-installed).

Each CLI is described by one manifest in [`internal/harness/manifests/`](internal/harness/manifests/), and a file of your own can override a field when a CLI's release changes a flag. See [adding support for a CLI](docs/guides/harnesses.md#adding-support-for-a-cli).

### One set of project instructions

Not every CLI reads the same instructions file. A project with only a `CLAUDE.md` gives Codex nothing, and a `CLAUDE.md` you wrote hides `AGENTS.md` from Claude Code. `afk instructions` shows which file each installed CLI reads in your project, AFK warns before it routes a task to a CLI that would start without your rules, and three commands fix it without touching a file you wrote unless you say yes. See [project instructions](docs/guides/instructions.md).

## Configuration

Your settings live in `~/.config/afk/config.toml`, managed with `afk config get|set|edit|path|migrate` (`afk config set route.prefer cheap`). Secrets in it are references (`key = "afk:gateway.litellm"`), never values. `afk config migrate` copies an older `~/.config/afk/router.json` into it. A project's `.afk/config.json` can set only its own routing preferences, never a gateway or a key. Precedence and every key are in the [configuration reference](docs/reference/configuration.md). These environment variables still apply, and win over the file:

| Setting | Purpose |
|---|---|
| `AFK_GATEWAY_URL` | address of a LiteLLM (or other Anthropic-compatible) gateway; `AFK_LITELLM_BASE_URL` is its older name, read until the release after next |
| `AFK_GATEWAY_KEY` / `AFK_GATEWAY_KEY_ENV` | the gateway key, or the name of the variable that holds it |
| `AFK_HARNESS_BIN_DIR` | look for CLIs only in this directory |
| `AFK_SKIP_BENCHMARK_AUTOSYNC=1` | don't refresh the benchmark catalog in the background |
| `NO_COLOR`, `AFK_MOTION=off` | no colour; no animation |

A gateway route launches `claude` with `ANTHROPIC_BASE_URL` pointed at the gateway and a separate config directory, so your Claude plan login is never loaded. AFK never prints the gateway key. Routing picks a gateway model only when AFK knows what model it is and what it costs: LiteLLM's `/model/info`, OpenRouter's prices and a vLLM server's weights say so, and for any other gateway you set it on the Config tab or with `afk gateway set`. Its scores are the catalog's for that model, or what the leaderboards measured for it by name; a model nothing scores is shown as unrated ([details](docs/guides/gateways.md#what-afk-knows-about-each-gateway-model)).

To add a gateway from the Config tab, type or paste its address on the **Add a gateway** row (`https://litellm.example:4000`), then paste its key into the key row that opens next. AFK keeps the key in your OS keychain (GNOME Keyring, KWallet, the macOS Keychain or the Windows Credential Manager), or in its own encrypted vault on a server with no keychain (`afk secret vault init`), and `config.toml` holds only `afk:gateway.<name>`, so no key sits in a `.env` file. A key that already lives in 1Password (`op://`), HashiCorp Vault or OpenBao (`vault://`), a keychain item (`keychain:`), a command (`cmd:`), a variable (`env:`) or a file (`file:`) can be referenced instead. AFK sends it with the gateway's model list and gives it to gateway launches, so a gateway that wants a key, such as LiteLLM, routes. `afk secret` lists, rotates, tests and removes stored keys, `afk secret import` moves keys you kept in `.env` variables or files into the keychain, and `afk secret doctor` checks them all. See [gateways](docs/guides/gateways.md) and [keys and secrets](docs/guides/secrets.md).

## Documentation

Route logos show as real images in kitty, Ghostty, iTerm2, WezTerm, Warp, VS Code (with `terminal.integrated.enableImages` on), JetBrains IDEs and terminals that draw Sixel (foot, Windows Terminal, Konsole and others), and as brand-coloured tags in terminals that draw no images. A gateway AFK can't name shows the logo of the model's family (Qwen, DeepSeek, Llama, Gemma, Mistral and others) with a dot that marks it as a gateway, and the lists of local models in the Local tab and the web UI show the family's logo beside each model. `afk logos` shows what your terminal gets ([details](docs/guides/route-card.md#logos)).

The [docs](docs/README.md) cover installing, the route card, how routing works, harnesses, pools, gateways, permissions, scripting, configuration, the JSON formats and security. Running AFK in a terminal that shows each agent's state, such as Orca, is covered in [AFK's state on your terminal tab](docs/guides/terminal-status.md). The [web UI](docs/guides/web.md) shows the same runs, plans and settings in a browser on this computer.

## Roadmap

AFK is becoming a standalone tool. Work is tracked in pull requests against `master`. What comes next, feature by feature, is specified in the [roadmap](docs/roadmap.md).

- [x] Route card, launch and receipts in Go
- [x] Harness discovery in Go (`afk harness`)
- [x] Routing engine in Go: route selection, pool usage and launch plans
- [x] `-p` one-shot answers with failover, and the benchmark sync (`afk bench sync`), in Go: no bash, `jq` or `yq`
- [x] Remove the legacy bash engine and scripts (the last version is tagged `legacy-bash-final`)
- [x] `afk config`: one config file, managed from the CLI
- [x] Harness manifests and permission modes: five modes mapped per CLI, `afk trust` for yolo
- [x] `afk harness login/add/update/remove/doctor`, with installs recorded in `afk.lock` (each takes `--help`)
- [x] `afk harness add` installs a CLI the way its vendor says to (install script, npm, Homebrew or WinGet), for people who don't use npm or mise
- [ ] One-shot runs (`-p`) in `auto` in their own git worktree
- [ ] AI gateways: LiteLLM, OpenRouter and any OpenAI- or Anthropic-compatible endpoint, with keys held as references (env var, OS keychain, 1Password)
- [x] MCP servers and skills: define them once in AFK and sync them into every installed CLI's own config
- [x] Packaging: GoReleaser builds with signed checksums, npm with native binaries
- [x] `afk update`
- [x] Install script that checks the release's checksums and signature, and `afk update` for it
- [ ] Homebrew tap, AUR package, Scoop bucket
- [ ] Routing for every discovered CLI
- [x] API keys and `afk serve`: router keys that let any LLM gateway route through AFK, keys scoped to one harness, which never run a model named for another CLI (keys scoped to a provider across CLIs are still to come), and embeddings passed on to a local engine
- [x] A CLI that runs on an API key in place of its plan counts as pay-per-token: shown as such everywhere, and not routed to or served unless `route.allow_metered` is on
- [x] Extra usage (credits beyond a plan) counts as pay-per-token: a spent plan's extra usage is a last-resort route with `route.allow_metered` on
- [x] A conversation on a gateway model has that model's cost checked again every turn: one that turned pay-per-token since it began doesn't carry on there unless `route.allow_metered` is on
- [ ] Work sources: issue trackers and webhooks (GitHub Issues, Linear, Jira and others) that hand tasks to AFK through one runs API
- [ ] Telemetry: OpenTelemetry traces of routing and runs for Langfuse, LangSmith or any OTLP collector
- [ ] Workflows (`afk flow`): multi-stage runs with gates and reviews, defined in config
- [x] Limit forecasts and alerts: every plan on one line for your status bar (`afk pools --line`, `--waybar`), and an alert before a plan runs out
- [x] Route rules: say where work may go in your own words (`afk rules`), per kind of task or per repository, and routing never breaks one
- [x] One set of project instructions: AFK knows which file each CLI reads (`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`), warns before a CLI starts without your project's rules, and fixes it (`afk instructions`)
- [x] The control panel: Harnesses, Benchmarks, Skills, MCP, Usage, Config and API tabs (`afk status`), with settings changed on the Config tab
- [x] The Usage tab has a plan card for every installed, signed-in CLI, with per-model limits (Claude's weekly Fable limit) and a plain "not reported" where a CLI gives nothing
- [x] Business, team and enterprise plans: a seat's monthly credit or spend cap (Codex, Claude Code) shows on the Usage tab and counts in routing, Copilot's monthly allowance (opt-in lookup) shows on its Usage card, and what a company plan doesn't report is said, with the reason
- [x] Local engines on this machine (Ollama, LM Studio, llama.cpp, vLLM and others), found and routed to
- [x] Conversations inside AFK: a follow-up carries on the same CLI session, with the steps shown as they happen (Claude Code and Codex)
- [x] Switching CLIs mid-conversation (`/switch`), from a handoff note AFK writes itself and shows you first
- [x] Worktrees: a served call that edits a git checkout works on its own branch, and `afk runs apply` or `discard` decides what reaches your working copy
- [x] Context awareness: each conversation's context window, from the CLI's own figures (Claude Code's stream, Codex's session file), and Claude Code's auto-compaction turned off for every session AFK starts
- [x] Long-lived sessions: a fresh session at a threshold you set (`session.rollover_at`, the Config tab), with the context carried over in a note and the outgoing session's summary (`/rollover` any time)
- [x] Every session AFK started listed and opened again, background runs included (`afk sessions`, `afk attach`, `/sessions` and `/open #` in AFK)
- [ ] The rest of real sessions: approvals answered in AFK
- [x] Races: `afk race` gives a task to two vendors at once, each in its own worktree, with an optional check command, and you keep one side or neither
- [x] Second opinion: `/second` has a CLI from another vendor review the last answer and its changes, read-only
- [x] Your own leaderboard: `afk bench mine` and the Your runs view, from your ratings, races, checks, exit status and route-card picks
- [x] A monthly plan report: `afk report`, from a history of the usage readings each CLI reported
- [x] Hooks: your own commands on run, limit and conversation events (`afk hooks`, the Config tab)
- [x] Packs: someone else's route rules and leaderboards from a git repository, pinned in `afk.lock` and shown before each install and update (`afk pack`, the Config tab)
- [x] `afk mcp serve`: a CLI you are in, or an agent such as Hermes, can route a task, run it on your other plans, read their usage or get a second opinion from another vendor
- [x] Sign a CLI in on another machine: `afk host` runs Claude Code's, Codex's, Grok's or Copilot's own sign-in on a server and hands you the vendor's link and code, with no login copied ([guide](docs/guides/remote-signin.md))
- [x] The same sign-in from the web UI (Setup → CLIs and tools), the TUI (`L` on the Harnesses tab) and `afk harness login --remote`
- [x] Sub-agent models: `afk advise` and the `pick_model` tool tell the CLI you are in which of its own models a sub-agent should use, from the benchmarks and that plan's usage; `afk serve` answers the same at `POST /v1/afk/advise`
- [x] Each CLI's own files where it keeps them: global instructions, sub-agents and declared settings (`afk harness files`, `afk harness settings`, `f` on the Harnesses tab), with changes made outside AFK shown
- [x] Adopt an existing setup: `afk harness adopt` lists the MCP servers, skills and files your CLIs already have and takes them on after one yes
- [x] Each CLI's hooks, plugins, commands, output styles and status line, with the command each hook runs, turned off and on in place (`afk harness extensions`, `f` on the Harnesses tab); Codex's own hooks and plugins listed with their on/off state, checked on an install
- [ ] Hooks and plugins from packs, and one hook written for several CLIs
- [x] Best practices and usage insights: `afk insights` checks instruction sizes, project instructions, sub-agent models, skill descriptions, MCP servers, loosened permissions, quick work at high effort and billed runs, each with its evidence and source, and sums runs by kind of task and model
- [ ] Best practices from packs, fixes AFK applies and then measures, and insights from CLIs used outside AFK (opt-in per CLI)
- [x] An optional assist model (`afk assist`): a fast and a reasoning slot, each off, a local engine, a gateway (its key from any secret reference; a metered one behind its own switch and a monthly token cap) or, for jobs you start, a CLI on its plan. It advises and AFK's code decides; first job: a shorter instruction file, shown as a diff
- [x] AFK's own secret store: a key pasted into a key row or given to `afk secret set` goes to your OS keychain, and config holds only `afk:<name>`; `afk secret` lists, rotates, tests and removes them
- [x] `afk secret import` and `afk secret doctor`; benchmark source keys and MCP tokens take any reference, and an MCP token kept in a store reaches only the CLIs AFK starts
- [x] An encrypted vault for machines with no keychain (`afk secret vault init`): each value sealed with XChaCha20-Poly1305, its key sealed by systemd-creds or a passphrase (`afk secret unlock`), and `secrets.backend` to pick
- [x] `vault://` references for HashiCorp Vault and OpenBao (token, AppRole or Kubernetes sign-in), and 1Password service accounts and Connect for `op://`
- [x] Keys a headless run prints back are hidden in its output; `afk keys add --keep` keeps a copy of an `afk serve` key so `afk keys show --reveal` can print it again
- [ ] More of the secret store: writing a key to Vault or 1Password with `afk secret set --in`, Bitwarden Secrets Manager and Infisical
- [ ] More assist jobs: merging two instruction files, choosing between skill copies, a second opinion on the kind of task and on why a run failed
- [ ] Copy a sub-agent or a section of instructions from one CLI to another, translated for it
- [ ] Sub-agent models set for you: a hook in each CLI that supports one fills in the model AFK advises when none was given
- [x] `afk acp`: AFK as an agent in any editor that speaks the Agent Client Protocol, with its routing, streaming and conversations
- [x] `afk acp` lists AFK's routes in the editor's model picker (AFK picks, a kind of task, or a CLI and the models it reports), and reports each turn's token usage
- [x] AFK's state on its terminal tab: idle, working, done or error, reported with OSC 7501 to a terminal that shows it, such as Orca (`terminal.status`). CLIs AFK runs headless don't get the tab's pane identity, so their hooks can't report into AFK's tab
- [ ] AFK as an agent in Orca's Chat view, through `afk acp`, once Orca lets you add your own ACP agent
- [ ] Packs with skills, MCP servers and CLI manifests
- [x] Tool calling in `afk serve`: a caller's own tools offered to Claude Code, and its calls returned in the caller's format
- [x] [Direct inference for agents](docs/guides/serve.md#direct-inference-for-agents). Give Hermes or another agent an `afk/agent` key for streaming tool calls through a pinned free gateway. Delegate whole tasks to the CLIs separately over MCP.
- [ ] Tool calling through Codex, JSON answers and `/v1/responses` in `afk serve`
- [x] Background runs: `afk bg` runs a task in its own worktree on a supervisor that outlives the terminal; `afk queue` holds tasks under per-plan limits (`limits.plan.*`). In a race or background run in `edits`, a CLI that has no `edits` mode but has `auto` (Codex) works in `auto` inside the run's worktree instead of a read-only sandbox. A repository's own stricter `permissions.default` caps the default mode of races and background runs, as it does any mode you didn't pass with `--mode`
- [x] [Shared plan limits](docs/guides/background.md#shared-plan-limits). Opt into shared concurrency and hourly start caps for headless AFK runs using one local state directory.
- [ ] The run queue and per-plan limits for unattended runs, and the Runs view in the TUI
- [ ] Local models managed by AFK: which models fit this machine, and installing engines and models. In so far: `afk local hw` and the Local tab read the GPUs and their memory, how busy each is, CPU, memory, disk and container support, every figure from the machine, including GPUs that share the machine's memory (Apple silicon with macOS's free memory, AMD integrated GPUs) and AMD and Intel cards on Windows; `afk local models`, the Local tab's Models view and the web UI's Setup → Local models list the models your engines hold, GGUF repos from Hugging Face, LM Studio's staff picks (on once LM Studio is installed) and, for the catalogs you turn on (the Local AI registry's or your own), the recipes that fit, each checked against the machine; `afk local sources` and the Sources view choose where the lists come from and store an optional Hugging Face token in AFK's secret store; `afk local engines`, the Local tab's Engines view and Setup → Engines install, update, start and stop Ollama and llama.cpp the vendor's way, with the llama.cpp build chosen for the GPU; `afk local pull` downloads a model into Ollama or llama.cpp, or a recipe's weights into the Hugging Face cache (sha256-checked), and loads it once to measure whether it fits on the GPU at 64K context. `afk local run` runs a recipe in its pinned container, and `afk local bench` times a model here so its speed shows as measured on this PC. `afk local search` finds GGUF models on Hugging Face and works out each quantization's fit from the model's own header. `afk local engine add lmstudio` and `afk local pull --engine lmstudio` install LM Studio and download models with `lms get`, and `afk local bench` times LM Studio models too. `afk local gpu` and Setup → This machine show how busy each GPU is and whose programs hold it (AFK's servers, engines someone else started, or other programs such as a game or the desktop), AFK times the model loads it makes for load checks and benches, and routing tells warm models (in memory now) from cold ones, steering a quick task away from a cold load; the route card says which it is and how long the load took here. A run holds its local model, and once the last run on it ends AFK lets it go after `local.idle` (10 minutes): Ollama unloads it through its keep_alive, llama.cpp and LM Studio are asked to unload it, and a server AFK started is stopped and started again when a route picks its model; AFK only lets go of models it loaded and servers it started (`afk local idle` lists them). Before routing to a local model AFK reads the GPUs: when other programs (a game, a render) keep one more than 30% busy, local work goes elsewhere unless nothing else can take it, and a cold model that may not fit in the memory they leave is passed over for another route and used only as the last local choice, before a plan's extra usage; the route card says why (`local.busy_gate`). With `local.vllm_sleep` on, an idle vLLM server AFK started is put to sleep (weights to system memory) and woken in seconds for the next run, instead of stopped
- [x] An account safety report: `afk safety` shows, for each plan, the most sessions at once, the hours with traffic, the unattended runs, the keys that can run it and whether `afk serve` can be reached from other machines. Each line reads "fine" or "worth a look" against AFK's own lines, never "safe", or "nothing to go on" where AFK can't tell, and each plan links its vendor's policy page

## Project layout

```
cmd/afk/            the afk binary
internal/cli/       command-line parsing
internal/harness/   agent CLI manifests, discovery, sign-in and install methods
internal/tui/       composer, route card, control panel, receipts (Bubble Tea)
internal/router/    route selection, benchmark catalog, pool probes, route rules
internal/core/      the Go engine: explain, launch plans, pools, -p, conversations
internal/oneshot/   -p: reading the answer, failover
internal/session/   one event stream from each CLI's output: text, steps, file changes
internal/serve/     afk serve: chat requests to a headless CLI run and back
internal/apikey/    AFK's own API keys (hashes only) and their rate limits
internal/bench/     the benchmark sync
internal/config/    config.toml, afk.lock, project settings, afk config
internal/engine/    route, explain, launch-plan and pool types
internal/launch/    foreground launch of the chosen CLI
internal/runrec/    run records
internal/alerts/    limit alerts and the status line
internal/safety/    the account safety report: how each plan was used, against AFK's own lines
internal/instructions/  which instruction files reach which CLI
internal/skills/    one copy of every skill, synced into each CLI
internal/mcp/       one list of MCP servers, written into each CLI's config
internal/selfupdate/    fetch and check a release for an afk the install script installed
internal/failsig/   telling a sign-in, quota or model failure from a CLI's output
internal/statefile/ the lock and atomic write for the small state files
internal/gitstat/   files changed and commits for receipts
internal/hw/        this machine: GPUs and their memory, CPU, memory, disk, container support
internal/host/      afk host: the local API, its socket, the event stream and the audit log
internal/signin/    running a CLI's own sign-in for someone on another machine: its link, code and end
internal/web/       the web UI's listener: one-time links, sessions, CSRF and origin checks
internal/webui/     the web UI's built pages, embedded in the binary
web/                the web UI's source (React and TypeScript), built into internal/webui/dist
docs/               reference docs
```

## Development

On Linux, [`afk pilot inspect`](docs/guides/pilot.md#inspect-a-linux-window) lists accessible windows and counts supported controls in one window you choose. [`afk pilot stop-test`](docs/guides/pilot.md#test-a-global-stop-shortcut) asks before testing a shortcut in a temporary desktop session. Neither command calls a model or controls your apps.

Pilot's [desktop controller](docs/development.md#pilot-desktop-controller) has a dedicated Writer adapter and a separate [GTK lab](docs/development.md#try-the-local-planner). Neither the text companion nor the voice panel can control your apps.

```sh
go vet ./...
go test ./...
CGO_ENABLED=0 go build -o /tmp/afk ./cmd/afk
```

Tests run offline and never start a real agent CLI.

The web UI's build is committed, so building afk needs no Node. After changing anything under `web/`, rebuild it (Node 22):

```sh
cd web && npm ci && npm run build
```

CI checks that the committed build matches the sources.

## Contributing

Issues and pull requests are welcome; [CONTRIBUTING.md](CONTRIBUTING.md) has the details. In short:

- keep each change to one concern, with tests, and update the docs with it;
- run `go vet ./...` and `go test ./...`;
- never commit secrets, and never make a test depend on a real login or network call.

For anything larger than a bug fix, open an issue first so we can agree on the approach. Report a security problem privately, as [SECURITY.md](SECURITY.md) describes. Renamed settings and fields keep working for a while; the [deprecation policy](docs/reference/deprecation.md) says how long.

## License

AFK is licensed under the [Apache License 2.0](LICENSE).
