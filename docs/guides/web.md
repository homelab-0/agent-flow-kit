# The web UI

AFK has a web UI that [`afk host`](host.md) serves on this computer. It shows your runs as they happen, the changes they made (which you can apply or throw away), how much of every limit your plans have used, and your settings. It works in a phone-sized window too.

It is off until you turn it on, and it only listens on this computer.

```
afk web open          sign this computer's browser in and open the web UI
afk web open --print  print the one-time link instead of opening a browser
afk web status        is it on, where, and what a browser may do there
afk web signout       sign every browser out
```

## Turning it on

In the TUI: **Config → Web UI → Serve the web UI**, then **Open the web UI** on the same tab. Or from a shell:

```sh
afk config set web.enabled true
afk host install      # or afk host start, if you don't want it at login
afk web open
```

`afk web open` starts `afk host` when it isn't running, asks it for a one-time link and opens your browser on it. The link works once, only on this computer, and runs out after 2 minutes. The browser then stays signed in for 30 days. `afk web open` hands the link to the browser through a page only you can read, so the link never shows in the list of running processes.

## What's in it

| Page | What |
|---|---|
| **Inbox** | what needs you: runs whose changes wait, races to pick a side of, plans set aside after a failed run. Below that, what happened since you last looked |
| **Runs** | the run going on, with its steps as they happen, the queue, and every run kept, with filters. A run's page has its changes as a diff, its steps, its final message, the route AFK took (and the one it passed over), the plan it used and the tokens its CLI reported |
| **Plans → Timeline** | one line per limit, exactly as each CLI reports it: the plan's 5-hour and weekly windows and limits on some models alone, such as Claude's weekly Fable limit. A drop is a reset, and a dashed mark shows where the next one falls. A dot on the "now" line is the figure the CLI reports now. Readings come whenever AFK reads usage: every 10 minutes while `afk host` runs, otherwise only around runs. A few minutes of readings, too short to see at the range shown, is drawn as a narrow mark as high as the most it read. A stretch with no reading is striped, and a CLI that reports no usage shows "unknown": the web UI never draws a figure no CLI gave |
| **Plans → Month report** | the month day by day: how much of each limit was used at each day's last reading, and what was left at each reset. The same figures as [`afk report`](report.md) |
| **Plans → Route rules** | your [route rules](routing.md#route-rules), to add, change and remove, and the project's and packs' rules to read. **Test a task** shows what the rules do to a task without starting it |
| **Setup → CLIs and tools** | each CLI: sign-in, models, version and usage, and, with `web.control = "manage+start-runs"`, **Sign in** for a CLI [afk host can sign in](remote-signin.md) (the vendor's link and code, to open on any computer). The MCP servers and skills AFK syncs into each one, what drifted, and the buttons to sync, keep a CLI's edit, restore AFK's copy, or switch one off for a CLI |
| **Setup → Keys and serve** | whether `afk serve` answers, your API keys (with **Revoke**) and the served calls AFK has records of |
| **Setup → Settings** | the everyday settings, grouped as on the TUI's Config tab, with a search |
| **Setup → This machine** | the GPUs and their memory and how busy each is, the CPU, memory, free disk and container support, as [`afk local hw`](local-models.md#this-machines-hardware) reads them, and who is using each GPU now, as [`afk local gpu`](local-models.md#who-is-using-the-gpu) reads it |
| **Setup → Engines** | the engines AFK knows: Ollama, llama.cpp, LM Studio, Strata, KoboldCpp, Lemonade and MLX (LM Studio's server runs in its own app or daemon: Stop works only for one AFK started), as [`afk local engines`](local-models.md#engines) shows them. **Start** (with `web.control = "manage+start-runs"`) and **Stop** (Manage level) run a server AFK runs on `127.0.0.1`; installing, updating, removing and the user service show the `afk local engine` command to run in a terminal, since they can need root or a script read first; for an engine AFK didn't install, the vendor's or the system's own command. Strata and KoboldCpp show their own start command instead of **Start**, since their start asks which model to run. **Engines of your own** lists the addresses added with `afk local engine url add`. A server started here keeps running after `afk host` stops. A running engine shows AFK's checks of its models, their speeds from [`afk local bench`](local-models.md#how-fast-it-runs-here), and the `afk local pull`, `afk local load` (not for LM Studio) and `afk local bench` commands; one AFK started says "started by AFK". A container AFK started shows the `afk local bench` command for it |
| **Setup → Local models** | [which models fit](local-models.md#which-models-fit) this machine, as `afk local models` shows them: the models your engines hold, GGUF repos trending on Hugging Face, LM Studio's picks, and the recipes of each catalog that is on (select one for every check). **Sources** has a switch for each [source](local-models.md#sources) (Manage level) and says where the Hugging Face token comes from. **Read sources again** reads Hugging Face's list and LM Studio's, and downloads the catalogs that are on (Manage level). **Search Hugging Face** (Manage level) finds GGUF models; **Check fit** on a repo shows each quantization and how it fits, as [`afk local search`](local-models.md#any-gguf-model-on-hugging-face) does |

Ctrl+K searches pages, runs and settings. `g` then `i`, `r`, `p` or `s` goes to a page. In the Inbox, `j` and `k` move, `a` applies the changes of the run you picked (by click, `j` or `k`), `d` throws them away, and `1` to `3` rate a run.

## What a browser may do

`web.control` sets it:

| Level | What |
|---|---|
| `look` | shows everything, changes nothing |
| `manage` (default) | also applies or throws away a run's changes, stops runs, rates them, picks a race's side, clears marks on plans, changes everyday settings and route rules, syncs MCP servers and skills, and revokes API keys |
| `manage+start-runs` | also starts background runs, read-only or in edits mode, in a checkout your runs have used in the last month (a background run there counts, even one that changed nothing). Without a mode picked, a run takes the checkout's own default, as `afk bg` does without `--mode` |

Some things stay in the TUI or the terminal at every level, because they cost money, widen what can reach AFK, or run code on this computer:

- the web UI's own settings (`web.*`), `route.allow_metered`, `assist.allow_metered`, `host.serve` and `host.service`
- keys, secrets, gateways, local models, hooks, packs, permissions and trust
- settings that ask before they turn on
- making or rotating an API key (its secret is shown once, so it never passes through a browser)
- adding an MCP server, changing its command, or switching a server or skill back on
- installing, updating or signing in to a CLI, except the **Sign in** button on Setup → CLIs and tools: at `manage+start-runs` it has [afk host run a CLI's own sign-in](remote-signin.md) and shows the vendor's link and code, for the CLIs that support it
- auto and yolo runs

The host reads `web.control` again every few seconds, so lowering it takes effect at once.

## How it's kept to you

- It listens on a loopback address only (`web.listen`, `127.0.0.1:8485` by default). An address that isn't on this computer is refused.
- A browser gets in only with a one-time link from `afk web open` or the TUI, which only you can ask the host for, over its socket. A link works once and runs out after 2 minutes. It is 256 random bits, so links that don't work lock nothing, and nothing else on the computer can keep you from signing in.
- The session cookie is `HttpOnly` and `SameSite=Strict`. The host keeps only a hash of each session, in `~/.local/state/afk/web-sessions.json`.
- Every change carries a token only the page has, and must come from the page's own origin. The host checks the `Host` header, so a DNS rebinding page can't reach it, and the page runs under a strict content security policy. A request another page starts gets nothing, not even a read, since some reads start a CLI. Each signed-in browser has its own rate limit.
- The settings page shows that a hook or a `cmd:` key is set, never the command. A sync from the browser is refused while it would switch a server or skill on, since that runs its code.
- The session cookie goes to every port on 127.0.0.1, as all cookies do. Another server you run there sees it when your browser visits it, so don't run one you don't trust while signed in.
- The routes only the socket offers (making a sign-in link, signing everyone out) aren't on the web listener at all.
- Every change made in a browser is written to `audit.ndjson`, with `web` as who made it.

`afk web signout` signs every browser out, whether or not the host runs. Turning `web.enabled` off makes the host refuse every request within a few seconds, without a restart, and closes the live streams pages already had open.

## Settings

| Key | Default | |
|---|---|---|
| `web.enabled` | `false` | `afk host` serves the web UI |
| `web.listen` | `127.0.0.1:8485` | where: an address on this computer only. Applies when the host next starts |
| `web.control` | `manage` | `look`, `manage` or `manage+start-runs` |

See [`[web]`](../reference/configuration.md#web).

## The API it uses

The web UI uses the [host's API](host.md#the-api) through its own listener, at the `web.control` level, plus these:

| Method and path | What |
|---|---|
| `GET /v1/afk/status` | the plans as the TUI's Usage tab shows them, and each CLI's plan pool |
| `GET /v1/afk/harnesses` | the CLIs, as the TUI's CLIs tab shows them |
| `GET /v1/afk/machine` | this machine's hardware, read when asked: `afk local hw --json`'s record under `view` |
| `GET /v1/afk/local/gpu` | how busy each GPU is and whose programs hold it, one read kept for five seconds: `afk local gpu --once --json`'s record under `view` |
| `GET /v1/afk/local/engines` | the engines here, read when asked: `view.engines`, each in words (`name`, `display`, `installed`, `running`, `installed_text`, `program`, `build`, `service`, `server`, `api`, `models`, `store`, `next`, `notes`, `can_stop`, `system_service`, `user_service`, `user_service_on`), and `view.runs`, the containers AFK started (`afk local ps --json`'s records, with `status`) |
| `POST /v1/afk/local/engines/{name}/start`, `.../stop` | start or stop an engine's server, as `afk local engine start` and `stop`: start needs `manage+start-runs` (it runs a program), stop the manage level; a system service is refused with the command to run |
| `POST /v1/afk/local/runs/{name}/stop` | stop and remove a container AFK started, as `afk local stop` (manage level). Starting one pulls an image, so it stays in a terminal (`afk local run <recipe>`) |
| `GET /v1/afk/local/models` | what the sources that are on list for this machine: `view` has `sources` (as `afk local models --json`) and `huggingface_token` (where the token comes from, in words), or `error`. It downloads nothing: Hugging Face's list and the catalogs are the kept ones |
| `GET /v1/afk/local/search?q=` | GGUF repos on Hugging Face for words, or with `q` a repo (`owner/name`) its quantizations and how each fits here (`ctx`, `rev` optional): `view` is as `afk local search --json`. It reads Hugging Face with the host's token and changes nothing here, but it can download a few hundred MB, so it takes the manage level. A gated or private repo answers 403 (so does a missing one read without a token, as Hugging Face tells the two apart only for an account that is signed in), a repo or revision Hugging Face doesn't have 404, and so does a repo with no GGUF files; 502 is kept for Hugging Face failing |
| `POST /v1/afk/local/catalog/update` | read the sources that are on again: Hugging Face's list and each catalog (Manage level) |
| `POST /v1/afk/local/sources/{id}/on`, `.../off` | turn a source on or off, as `afk local sources on` and `off` (Manage level) |
| `GET /v1/afk/skills`, `GET /v1/afk/mcp` | the skills and MCP servers and where each is synced. MCP servers come without their addresses, commands or variables |
| `POST /v1/afk/skills/<op>`, `POST /v1/afk/mcp/<op>` | `sync`, or `keep`, `restore` and `disable` with `{"name", "cli"}` |
| `GET /v1/afk/keys` | the API keys and `afk serve`, never a secret |
| `POST /v1/afk/keys/<name>/revoke` | revoke a key |
| `GET /v1/afk/config` | the settings, each with whether the web UI may change it and why not |
| `POST /v1/afk/config/<key>` | `{"value": ...}`: change a setting the web UI may change |
| `GET /v1/afk/rules`, `POST /v1/afk/rules`, `DELETE /v1/afk/rules/<name>` | your route rules: list, add (`{"name"}`) and remove. A rule's fields are the settings `route.rule.<name>.task`, `.repo`, `.use` and `.never` |
| `POST /v1/afk/rules/test` | `{"prompt", "task"}`: what the rules do to a task, as `afk rules test` says it, for the folder the host runs in |
| `GET /v1/afk/report?month=YYYY-MM` | the month as `afk report --json` gives it, with the usage readings it was built from |
| `GET /v1/afk/runs/<run>/diff` | a run's changes as a patch |
| `POST /v1/afk/runs/<run>/apply`, `.../discard`, `.../rate` | bring a run's changes in, throw them away, rate the run |
| `POST /v1/afk/races/<race>/keep` | `{"side": "a" \| "b" \| "none"}` |
| `POST /v1/afk/plans/clear-marks` | clear the marks failed runs left on plans |
| `GET /v1/afk/repos`, `POST /v1/afk/runs` | the checkouts your runs used, and start a run (`manage+start-runs` only) |
