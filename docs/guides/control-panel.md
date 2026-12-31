# The control panel

The control panel is AFK's full-screen management view. The tabs run across the top with their number keys (`1 Route  2 Harnesses  3 Benchmarks  4 Skills  5 MCP  6 Usage  7 Config  8 API  9 Local`; on a terminal too narrow for all of them the gaps close and Benchmarks is shortened to Bench, and narrower still only the numbers show, with the open tab named), the open one underlined; under them a line says what the tab is for, and the bottom row shows the tab's keys and the panel's own.

Open it from the composer (plain `afk`): type `/2` through `/9` at an empty prompt, or type `/harnesses`, `/bench`, `/skills`, `/mcp`, `/usage`, `/config`, `/api` or `/local`. `1` or `esc` takes you back to the composer. `afk status` opens it on its own, on the Usage tab (`afk status --tab bench` picks another), and there `1`, `esc` or `q` quits (`tab` and `shift+tab` step over Route, so cycling through the tabs never closes it).

| Key | Does |
|---|---|
| `1`–`9`, `tab` / `shift+tab` | switch tabs (`1` is Route) |
| `↑` `↓` or `j` `k` | pick a row (on the MCP and Skills tabs `k` keeps a change a CLI made, so use `↑` there) |
| `/` | filter the tab's rows by name: type, then `↵` to keep the filter or `esc` to clear it. Each tab keeps its own filter, and `esc` clears it before it leaves the panel. |
| `ctrl+p` or `:` | the command palette: go to a tab, update every CLI or one, sign in to one, update AFK, sync benchmarks, edit `config.toml`, see [insights](insights.md), [the account safety report](safety.md) or [the assist model](assist.md). Type to narrow it, `↑` `↓` to pick, `↵` to run, `esc` to close |
| `r` | load the tab again |
| `q` | quit |

Nothing changes until you press an action key. Each action runs the matching `afk` command in the terminal, then the tab reloads.

## Harnesses

Every agent CLI AFK supports, in two groups: installed and not installed. Each installed one shows its logo, version and sign-in, with a dot for the sign-in state:

- green `signed in` (or the plan name): the CLI's own status command said so; `signed in via gh` for Copilot on the GitHub CLI's login
- half `login on disk`: a login file exists, but the CLI has no status command, so AFK can't confirm it still works (AFK never reads what's in it)
- half `no login on disk`: the CLI has no status command and no login file is where AFK looks; it may keep its login elsewhere (a keyring) or run on an API key
- half `token in env`: a variable the CLI takes a token from is set (`GH_TOKEN` for Copilot, say), which AFK can't confirm still works either
- red `signed out`, or `login expired` when a saved login is still on disk but the CLI says it can't use it (the Usage tab's plan card says the same, and the plan is offline until you sign in again)
- hollow `not reported`: the CLI's check gave no answer AFK can read ([how each CLI is checked](harnesses.md#how-each-cli-is-checked))

On a screen 96 columns or wider the selected CLI's details sit beside the list, otherwise under it: its version, how it was installed and where, its sign-in, what it can be routed to (`plan`, `gw` for the model gateway, `local` for a [local engine](local-models.md)), how much of its plan is left as the CLI reports it (`not reported` when it doesn't), the models it runs (when the CLI listed its account's models, only those run on its own sign-in: a catalog model the plan lacks isn't shown; models it reaches through the gateway or a local engine are counted under `gw` and `local`) and the command that updates it.

A CLI that isn't installed shows how its vendor installs it on this machine, and `i` installs it: AFK shows the command (and a vendor's install script, to read) and asks before anything runs ([how a CLI is installed](harnesses.md#how-a-cli-is-installed)). Where no way of the vendor's works here, the row offers none.

`D` runs a discovery now (`afk harness scan`): AFK looks for every CLI again and asks each for its sign-in, plan, models and usage. The line above the list says whether auto discovery is on, and `A` turns it on or off (the `discovery.auto` setting, also on the Config tab). With it on, AFK asks a CLI again when its last answer is five minutes old; with it off, the last answer stays until the next `D`.

`u` updates the selected CLI (`afk harness update`), `U` updates every installed CLI that has something newer (`afk harness update --all`), `l` signs in (`afk harness login`; for a CLI with no sign-in command AFK can run, such as Pi, it says how to sign in instead, and pressing ctrl+c in a sign-in just cancels it; the command palette offers a sign-in only for CLIs that have one), `L` signs the selected CLI in through `afk host` (`afk harness login --remote`: you get the vendor's link and code, to open on any computer; [signing in on another machine](remote-signin.md)), `d` runs `afk harness doctor`, `f` opens the CLI's own files, settings and extensions ([a CLI's own files and settings](harness-files.md#on-the-harnesses-tab), [hooks, plugins and commands](extensions.md#on-the-harnesses-tab)), and `o` adopts the MCP servers, skills and files your CLIs already have ([adopting](harness-files.md#adopting-what-your-clis-already-have)). A command started from a tab that fails is named in the message, with its exit status.

## Benchmarks

Which models score best for each kind of task, where the scores come from, and why AFK picks what it picks, and how each did on your own runs. It has four views; `[` and `]` switch between them, and `←` `→` switch the kind of task.

- **Leaderboard** lists models per harness, with their cost, score, evidence and your ratings. Unranked rows appear after scored ones. Use `/` to search a full model ID or filter by `cost:free` or `cost:local`. Scroll to a model to see its source, any price notice and which tasks have measurements. Press `f` for free, `L` for local, `m` for measured or `t` for tested. Press the same key again to clear the filter. Use `p` to include learned adjustments. Press Space to pin a model, move to another row to see the difference, and switch tasks to keep the pinned model as a reference. Space clears the pin. Press `b` on a free or local model to review a five-question [trial](../reference/benchmark-catalog.md#try-a-model-yourself). Type `RUN` and press Enter to send the questions or Esc to cancel. [Read about coverage and free models](../reference/benchmark-catalog.md#inspect-coverage).
- **Sources**: where the scores come from: LMArena's boards, models.dev (context windows and OpenCode prices), your runs (ratings and the other signals), AFK's built-in estimates, SWE-bench Verified, Aider Polyglot, Artificial Analysis and any leaderboard you added (`·yours`), with what each measures, its weight and which tasks use it. The box shows the last sync (and how many of AFK's models the board matched), the setting behind it and its weight. `space` turns a source on or off, `w` sets its weight (`2`, or `0.5 review` for one task), `a` adds a leaderboard of your own (`my-evals https://example.com/board.json complex,review`), `t` reads one now and shows what it matched, and `x` twice removes one you added. See [blending several sources](../reference/benchmark-catalog.md#blending-several-sources).
- **Why AFK picks**: the best route on each CLI for the task, ranked by effective score, with the benchmark score and the adjustment. The box breaks the selected route's score down part by part: each source in a blended benchmark score with its weight, then plan headroom, pacing, each signal from [your runs](routing.md#your-runs), and the other rules the router applies.
- **Your runs**: what your own run records say about each CLI and model on the task, most runs first: the runs counted, your ratings and races kept as a share (`too few runs` under 5), and what they add to the score (`off` with `route.learn` off). A terminal 110 columns wide also shows the check and exit status columns. The box above the table lists every signal of the selected row, one line each, with its share, its points (or how many runs it still needs) and what was counted. `afk bench mine` prints the same rows for every task.

`s` refreshes the catalog (`afk bench sync`).

## Usage

What is left on each plan, gateways and local models, and what ran. It has three views; `[` and `]` switch between them.

- **Plans**: a card for every installed CLI. Claude, ChatGPT (Codex), Grok and Google (Antigravity) come first and always have a card (a signed-out one says so on it), then every other CLI (Devin, Copilot, Cursor, ...). Each card shows the week and the 5-hour window as the CLI reported them, as bars with the % left and when the window resets. A window the CLI hasn't reported says `unknown`, since AFK never estimates. A plan whose CLI listed its limits without a 5-hour one says `no limit on this plan`. A CLI that reports nothing about its usage still gets a card, with its plan name when the CLI gives one (Devin, Cursor) and a line saying where its usage can be seen instead (Copilot shows it only inside `copilot`, with `/usage`). A company plan's monthly cap (Codex's `Monthly credit limit`, Claude's `Usage credits`, Copilot's `Premium requests` or `AI credits`) gets a line of its own under the windows, with the amount used and when it resets; see [business, team and enterprise plans](pools.md#business-team-and-enterprise-plans). Under the plan's own windows are the limits it puts on some models alone, such as Claude's weekly Fable limit, shown only when the plan has one; when such a limit is nearly spent the card says AFK routes around that model until it resets. When Antigravity splits the plan into more than one group of models, each group gets a line of its own; a single group is the plan's own figure and isn't repeated. Then come the pace (where the window is heading at the rate so far, and whether AFK leans toward the plan because quota would go unused; that part is left out when `route.pacing` is off), extra usage and free limit resets when reported, the sign-in, and how many runs used it today. `←` `→` pick a plan, and the view scrolls to keep the chosen card in view, title first (on the last row of cards it also brings the notes under them into view, as far as fits). Plans a failed run set aside are listed under the cards with why and for how long, and `c` clears those marks. One of those other CLIs whose own status command says it is signed out is named under the cards instead of getting one; a CLI with no login on disk keeps its card, since its login may be in the system's keyring.
- **Gateways & local models**: the model gateway (up or down, its models, the engine behind it from config) and every local inference engine found (Ollama, llama.cpp, vLLM and the rest), with its state, GPU and models. An engine without the Anthropic Messages API is listed as `no API · needs a gateway`.
- **Run history**: the last 50 sessions from the [run records](runs.md): when each started, the CLI, model and effort, where it ran, how long it took, how it ended and your rating. The selected run's box adds how much of the plan it used (before and after) and what it changed (files and commits). For a run whose changes wait in a [worktree](worktrees.md), it shows the branch, and `d` shows the diff, `a` applies the changes to your checkout and removes the worktree, and `x` twice discards them.

The tab was called Runs before; `/runs` and `afk status --tab runs` still open it.

## Config

The settings in effect and the path of `config.toml`, in groups (Routing, Route rules, Pilot, Conversations, Context, Project instructions, Alerts, Background runs, Hooks, Packs, Permissions, Gateways, Local models, Agent CLIs, Benchmarks) with plain names. Switches show as `● on` or `○ off`, and the selected setting's key, what it does and its values are shown beside the list (under it on a terminal narrower than 96 columns). Change a setting right here: select its row and press `↵`.

| Setting | `↵` does |
|---|---|
| `route.prefer`, `route.failover`, `permissions.default` | steps to the next value (`←` steps back) and saves it |
| `route.learn`, `route.pacing`, `route.prefer_free`, `route.allow_metered`, `route.allow_free_reviewers`, `bench.autosync` | switches it on or off and saves it |
| `alerts.pace`, `alerts.desktop` | switches it on or off and saves it |
| `alerts.at`, `alerts.unused`, `alerts.unused_within` | opens an input with the current value (`80, 95`, `25`, `6h`); `↵` saves, `esc` cancels. `off` turns the first two off. See [limit alerts](pools.md#limit-alerts) |
| `route.rule.<name>.*`, `route rule (add)` | see [route rules](#route-rules) below |
| `instructions.warn`, `instructions.commit` and the rows under them | see [project instructions](#project-instructions) below |
| `gateway.<name>.*`, `gateway (add)` | see [gateways](#gateways) below |
| `trust.repos` | opens an input with the current folders, separated by commas; `↵` saves, `esc` cancels. A new folder gets the checks `afk trust add` makes (it must exist, hold a git repository, and not be your home directory or a folder above it), and a folder inside a repository saves the repository's root |
| `assist.fast`, `assist.reasoning` | steps through `off`, `local`, `gateway:<name>` for each gateway and (reasoning only) `plan:<cli>` for each CLI with an answer mode, and saves it. A row under each says where its text goes. See [the assist model](assist.md) |
| `assist.fast_model`, `assist.reasoning_model`, `assist.monthly_tokens` | opens an input with the current value; `↵` saves, `esc` cancels |
| `assist.allow_metered` | switches it on or off; on shows the warning first |
| `host.service` | on installs [`afk host`](host.md) as a user service and starts it, after saying what it does; off removes the service and stops it. The row shows whether it runs |
| `host.serve` | switches it on or off; on says what it does first |
| `host.usage_every` | opens an input with the current value (`10m`); `off` turns the readings off |

AFK writes `config.toml` itself (creating it the first time) and keeps the file's comments and order, exactly as `afk config set` does. A value the file can't take is refused and nothing is written. The row then shows the setting in effect; when an `AFK_*` variable or the project's `.afk/config.json` still decides it, the save says so.

### Route rules

Each of your [route rules](routing.md#route-rules) has its rows here: the rule's name with what it does, and under it **for tasks**, **in folder**, **use only** and **never use**. The `route rule (add)` row makes a new one:

1. On `route rule (add)` press `↵` and type a name, for example `client code stays on paid plans`. The rule is saved and does nothing yet.
2. On **never use** (or **use only**) press `↵` and type who, separated by commas: CLIs, pool ids, or `plan`, `free`, `local`, `gateway`, `metered`.
3. To limit the rule, fill in **for tasks** (`security, review`) or **in folder** (`~/work/acme/**`). Saving an empty value takes that part out.

`↵` on the rule's name renames it, and `x` on any of its rows removes the rule (press it twice). A rule the project adds in its `.afk/config.json` shows as one dim row: it is the project's to change. So does a rule a [pack](packs.md) brings, with the pack's name; remove the pack to drop it.

### Pilot

**Stop Pilot** and **Talk to Pilot** (Linux) are the keys that work from anywhere while Pilot runs: one stops it, the other turns the microphone on and off. AFK changes no file of your desktop for them. To set one:

1. Select its row and press `↵`. While no key is set, AFK suggests one, and `↵` takes it.
2. Or press the keys you want, such as Super+Shift+Escape. AFK shows them. `↵` saves them, other keys replace them, and `esc` by itself cancels.
3. If your keys don't show up, your desktop uses them itself or your terminal can't report them. Type the name instead: `super+shift+escape`, then `↵`. [How keys are written](../reference/configuration.md#pilot). A key that only some keyboard layouts have, such as Ü or a Cyrillic letter, is refused, because your desktop might not react to it.

AFK doesn't save a key that every program needs, one that it knows your desktop uses, or the same key for both. When it can't tell whether your desktop uses a key, it says so and saves it. `x` twice on the row clears the key.

**Voice** (Linux) says whether you can talk to Pilot: `ready`, `ready, doesn't read aloud` or `needs setup`. `↵` shows what is missing and offers to get it. AFK downloads the speech model or runs an install command [only here, and only after your yes](pilot-voice.md#set-it-up-from-afk).

**Start Pilot** runs `afk pilot drive`, whose first screen asks before anything happens. The rows below it are Pilot's other tools: a chat in the terminal, speech to text, the browser companion, and tests for Linux desktops. You only see what works on your system.

### Project instructions

This group is about the project AFK is running in. See [project instructions](instructions.md) for what the states mean.

- **Warn before a CLI starts without them** and **Let AFK's files be committed** are switches (`instructions.warn`, `instructions.commit`).
- **This project** shows whether the repository has an `AGENTS.md`.
- One dim row per installed CLI says what it reads here. A row that starts with `!` is a CLI that would start without the project's instructions.
- A row appears for each fix that applies: **Write what is missing** (`afk instructions sync`), **Keep `<file>` too** (`link`) and **Make `<file>` the source** (`adopt`). `↵` shows every file that will be written and asks; `↵` again does it, `esc` cancels. The question is drawn at the top of the tab, above the rows, so all of it is on screen when you answer. When the window is too small for that, too short or too narrow, AFK says so in its place and ignores `↵` until all of the question fits. The same goes for a frame that shows something else where the question was, such as a load error. **Make `<file>` the source** is only offered when it wouldn't replace an `AGENTS.md` that says something else, and it also writes the files **Write what is missing** would write, all named in the question. A yes writes what the question named, or nothing: when the project's files changed since the question was asked, also when the tab loaded again while it was on screen, AFK says so and changes nothing. A fix is not offered for a file that is a link.

### Packs

Each installed [pack](packs.md) has a row with what it brings, the branch or tag it follows and its commit. `↵` on it fetches the newest commit; when something changed, an **update** row appears, and `↵` there shows what the update adds, changes and removes and asks. `x` twice removes the pack. On `pack (add)` type the pack's git url, and a branch or tag after it if you want one: AFK fetches it, and an **install** row appears. `↵` there shows everything the pack brings and asks; nothing is installed before that yes, and a yes installs exactly the commit the question named.

### Gateways

Each `[gateway.<name>]` in `config.toml` has its rows here, and the `gateway (add)` row makes a new one:

1. On `gateway (add)` press `↵` and type or paste the address: `https://gw.example:4000`. A name first is optional (`work https://gw.example:4000`); without one the gateway is named after its host.
2. The gateway is saved and `gateway.<name>.key` opens next. Paste the key: the input shows dots, AFK stores the key in your OS keychain, and the row becomes `afk:gateway.<name>` ([keys and secrets](secrets.md)). Or type where the key already is (`op://vault/item/field`, `keychain:NAME`, `cmd:...`, `env:NAME`), which shows as typed; press esc if the gateway needs none. The key is never written to `config.toml` or shown again, and a key the keychain refused leaves the input empty. A key or reference typed after the address on the add row is saved the same way, and the add row draws a key after the address as dots too. AFK refuses a key on the add row when it already has one stored under that gateway's name. Removing a gateway keeps its stored key when another setting still points at it.
3. `gateway.work.default` picks the gateway AFK routes to when there are several. `kind`, `engine` and `host` are labels for the route card.

`x` on any of a gateway's rows removes that gateway from the file (press it twice), and deletes the key AFK stored for it. The `gateway` row above them is the one in effect, which can also come from `AFK_LITELLM_BASE_URL`.

`local.engines` switches between `auto` (AFK looks at the usual ports on this machine) and `off`. The `harness.<name>.vendor_usage` rows (Claude, Copilot and Grok) are switches too: turning one on shows what it does and what it risks, and takes one more `↵` (see [the vendor usage lookup](pools.md#the-vendor-usage-lookup)).

Rows shown dim (the gateway in effect) have no form here yet. `e` opens `config.toml` in your editor for those (`afk config edit`). Warnings from the file show at the bottom.

## Skills

Every central skill in every CLI, with drift shown per CLI. See [Skills](skills.md#the-skills-tab).

## MCP

Every server in `mcp.toml` in every CLI, with its tools and health from the last test, and the servers you added to a CLI yourself, ready to import with `i`. See [MCP servers](mcp.md#the-mcp-tab).

## API

AFK's own API keys and the server that answers them, for a gateway or an app that calls AFK ([AFK as an API](serve.md)). Everything `afk keys` and `afk serve` do can be done here.

The top two lines are the server (running and where, or stopped and where it will listen; a server running somewhere other than `serve.listen`, because it was started with `--listen` or the setting changed since, says so and where the next start will listen) and whether your CLIs' own sign-ins may answer calls. Under them is one row per key: what it reaches, its three limits, how many of its calls ran in the last 24 hours (from the run records), and what a call may do. The selected key's address and the model name to ask for are shown below the list.

| Key | Does |
|---|---|
| `n` | a new key: type its name, then pick what it reaches. "Any" is a router key; a CLI's name is a key for that CLI only, which shows the vendor-terms note and asks before it is made |
| `↵` | the key's settings: requests a minute, requests a day, runs at once, the models a harness key may name, the folder its calls may work in, and what they may do there |
| `R` | rotate: a new secret, and the old one stops at once |
| `v` | revoke: the key stops working and its record stays |
| `x` | delete the key, and the copy of its secret if AFK kept one |
| `S` | show the copy of the secret AFK kept (a key kept with `k` or `afk keys add --keep`) |
| `K` | delete that copy; the key still works |
| `s` | start the server in the background, or stop it |
| `p` | let your CLIs' own sign-ins answer calls, or stop them (`serve.plan_runs`). Turning it on shows the warning first |
| `a` | the address the server listens on (`serve.listen`) |

A new or rotated key is shown once, on a screen of its own that stays until you press `↵`. `c` copies it where the terminal allows that. AFK keeps a hash of the key, so it can't be shown again, unless you press `k` there: that keeps a copy in AFK's [secret store](secrets.md) (your OS keychain, or AFK's vault), which `S` shows later. Rotating a kept key updates the copy.

Rotate, revoke, delete, stopping the server and the `yolo` mode each ask before they act. A limit takes a count, or `0` for no limit. A folder of `none` puts the key back to answering only.

## Local

This machine, for running models on it: the same as [`afk local hw`](local-models.md#this-machines-hardware). The GPUs come first, each with its memory, how much of it is free, whether it counts for local models, and how busy it was when read (`afk local gpu` lists who is using it); then the CPU, memory, free disk where engines keep models, and whether containers can be given the GPU. `↑` `↓` picks a row and the panel under the list shows it in full, with where each figure was read from. `r` reads the machine again; the keys line at the bottom gives the time of the last read. Nothing on this view is estimated: a figure no source gave says unknown.

`]` opens the Models view: [which models fit](local-models.md#which-models-fit) this machine, as `afk local models` shows them. The models your engines hold come first (the selected one opens with its fit check, the load time AFK measured and its speed), then GGUF repos from Hugging Face (`↵` on one checks how its quantizations fit), then each catalog that is on. Under a catalog, each GPU lists its recipes, best first: a dot and the status (fits, fits?, GPU busy, needs setup, doesn't fit), the model (`★` for the registry's picks), context, speed, and what the claim rests on (tested, older run, reported, estimate), the engine and whether agent CLIs can use it. The selected recipe opens under its row: its basis, every check against this machine first, then its engine, weights, context and where the speed figure comes from. `u` reads the sources that are on again (Hugging Face's list, and each catalog); the view never downloads anything on its own. `b` times the selected recipe with [`afk local bench`](local-models.md#how-fast-it-runs-here), in the terminal, when `afk local run` has it running; after that its speed is the one measured on this PC. `s` searches Hugging Face for GGUF models: type words, or a repo (`owner/name`), and `↵`; `↵` on a repo it found shows each quantization, how it fits this machine and the `afk local pull` command for it, as [`afk local search`](local-models.md#any-gguf-model-on-hugging-face) does. `esc` goes back to the words, then to the recipes. `[` goes back to This machine.

`]` again opens the Engines view: every engine AFK knows, as [`afk local engines`](local-models.md#engines) shows them. Each row has a dot and running, stopped or not installed, with the version and how it was installed; the selected engine opens under its row with its program, the build for this GPU, its service, server, API, models, where it keeps them, and AFK's checks of its models ([`afk local load`](local-models.md#models), measured on this PC). `i` installs it, `u` updates it, `x` removes it (one AFK installed), `s` starts or stops its server and `S` turns AFK's user service for it on or off. Each runs `afk local engine` in the terminal, which shows what it will do and asks first; a step that needs root asks for your password through sudo there. `s` never starts or stops a system service: it says the command instead. Strata and KoboldCpp are started by you, so `s` on them says the command to start one, and it leaves a server you started running: stop Strata with `strata launch --stop`, and KoboldCpp where you started it. `a` adds the address of an engine of your own, from any row. `b` times one of a running engine's models with [`afk local bench`](local-models.md#how-fast-it-runs-here) (it lists them and asks which), and on a container AFK started, its model. The engine's detail shows the speed of each of its own models, measured on this PC; a container's result shows under Models instead.

`]` once more opens the Sources view: [where the Models view's lists come from](local-models.md#sources). Each row is a source with a dot, on or off, and when it was last read; the selected one opens with what it lists, where it reads from and the setting behind it. `↵` or space turns it on or off, `a` adds a catalog of your own (an id, then an `https` address or a file), `x` twice removes one of yours (the first press asks, the second removes it), `t` stores your Hugging Face token in AFK's secret store and `T` forgets it, and `u` reads the sources again.

