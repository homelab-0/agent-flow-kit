# Configuration

AFK works with no configuration: it finds your CLIs, reads their pools and routes. Your settings live in one file, `~/.config/afk/config.toml`, which you can edit by hand or with [`afk config`](#afk-config).

## Where things are

| File | What |
|---|---|
| `~/.config/afk/config.toml` | your settings (`$XDG_CONFIG_HOME/afk/config.toml` when `XDG_CONFIG_HOME` is set; `AFK_CONFIG` names another file) |
| `~/.config/afk/afk.lock` | what AFK installed (see [afk.lock](#afklock)); beside `config.toml` |
| `~/.local/state/afk/` | where runtime state is moving (`$XDG_STATE_HOME/afk`); today's caches stay where they are, under `~/.config/afk/` (below) |
| `~/.config/afk/skills/`, `~/.config/afk/mcp.toml` | your [skills](../guides/skills.md) and [MCP servers](../guides/mcp.md), synced into each CLI |
| `<project>/.afk/config.json` | the few [routing preferences a project may set](#what-a-project-can-set) |
| `~/.config/afk/router.json` | the older settings file, read only while `config.toml` doesn't exist (see [migrating](#migrating-from-routerjson)) |

`afk config path` prints them.

## Precedence

For each setting, the first of these that sets it wins:

1. a command-line flag (`--prefer`, `--harness`, `--model`, …)
2. the environment (the `AFK_*` variables [below](#environment-variables))
3. the project's `.afk/config.json`, for the keys a project may set
4. `config.toml` (or, while it doesn't exist, `router.json`)
5. the defaults

| Setting | Flag | Environment | Project | config.toml | Default |
|---|---|---|---|---|---|
| preference | `--prefer` | | `route.prefer` | `route.prefer` | `balanced` |
| one-shot failover | | `AFK_ROUTER_FAILOVER` | never | `route.failover` | `any` |
| learn from your ratings | | `AFK_ROUTER_LEARN` | never | `route.learn` | `true` |
| plan pacing | | `AFK_ROUTER_PACING` | never | `route.pacing` | `true` |
| free first for low-risk work | `--prefer cheap` | `AFK_ROUTER_PREFER_FREE` | `route.prefer_free`, `router.prefer_free_for_low_risk` | `route.prefer_free` | `false` |
| pay-per-token routes | | `AFK_ROUTER_ALLOW_METERED_API` | never | `route.allow_metered` | `false` |
| free reviewers | | `AFK_ROUTER_ALLOW_FREE_REVIEWERS` | never | `route.allow_free_reviewers` | `false` |
| security models | | `AFK_SECURITY_MODELS` | never | `route.security_models` | none |
| gateway | | `AFK_GATEWAY_URL` (or the older `AFK_LITELLM_BASE_URL`) | never | `[gateway.<name>]` | none |
| gateway key | | `AFK_GATEWAY_KEY_ENV` names the variable | never | the `key` of the gateway whose `url` the route uses; a route to an address you didn't configure gets no key | `$AFK_GATEWAY_KEY` |
| daily catalog refresh | | `AFK_SKIP_BENCHMARK_AUTOSYNC=1` | never | `bench.autosync` | on |

The `router.prefer_free_for_low_risk` key in a project file is the older form of `route.prefer_free` and still works; the other `router.*` keys are ignored (below).

## config.toml

```toml
version = 1

[route]
prefer = "balanced"        # balanced | cheap | best
prefer_free = false        # free and local models first for low-risk work
allow_metered = false      # allow pay-per-token routes
allow_free_reviewers = false
security_models = ["mythos"]

[trust]
repos = ["/home/me/src/work-project"]

[gateway.work]
kind = "litellm"
url = "https://llm.example.com"
key = "env:LITELLM_KEY"    # a reference, never the key itself
default = true

[harness.grok]
enabled = false            # keep this CLI out of routing

[discovery]
auto = true                # ask each CLI again by itself every few minutes

[alerts]
at = [80, 95]              # percent of a window used at which to alert
desktop = true             # also send alerts as desktop notifications

[limits.plan]
concurrent = 1             # background runs on one plan at once
per_hour = 30              # background runs started on one plan in an hour
reserve = 30               # percent of each window background runs leave for you

[bench]
autosync = true

[bench.sources]
lmarena = { enabled = true }
modelsdev = { enabled = true }
swebench = { enabled = true }

[bench.weights.coding_review]
swebench = 2               # SWE-bench counts twice for reviews

[bench.custom.my-evals]    # a leaderboard of your own
url = "https://example.com/board.json"
tasks = ["coding_complex", "coding_review"]
```

`version = 1` is the schema version. A file without it is read as version 1, with a warning; a newer version is refused. A key AFK doesn't know is ignored with a warning naming its line. A value of the wrong type or outside its allowed values stops AFK with an error naming the file, the line and the key, for example `config.toml:4: route.prefer: "fast" is not one of balanced, cheap, best`.

### `[route]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `prefer` | string | `balanced` | `balanced`, `cheap` (free and local first) or `best` (strongest model for the kind); `--prefer` wins |
| `zero_spend` | bool | `false` | restrict model routing to local engines and [verified free OpenCode offers](benchmark-catalog.md#free-and-local-models), including pins and retries. User setting only. |
| `prefer_free` | bool | `false` | prefer free and local models for low-risk work |
| `allow_metered` | bool | `false` | allow pay-per-token routes: API models, a CLI that [runs on an API key](../guides/pools.md#a-cli-on-an-api-key) in place of its plan, and a spent plan's [extra usage](../guides/pools.md#extra-usage) as a last resort |
| `allow_free_reviewers` | bool | `false` | let free and local models take reviews |
| `failover` | string | `any` | where a failed [one-shot run](../guides/print-mode.md#failover) may go next: `any` (the next best route), `same-pool` (another model on the same CLI and plan) or `none` (report the failure). A project file can't set it |
| `learn` | bool | `true` | let your [ratings](../guides/routing.md#your-ratings) and the other [signals from your runs](../guides/routing.md#your-runs) move route scores. A project file can't set it |
| `pacing` | bool | `true` | let [plan pacing](../guides/routing.md#plan-pacing) move route scores toward quota about to reset unused and away from a plan that will run out first. A project file can't set it |
| `security_models` | list | none | specialist security models you are entitled to (`mythos`, `daybreak-blue`, or `all`) |

### `[[route.rule]]`

A [route rule](../guides/routing.md#route-rules) narrows where work may go. Each `[[route.rule]]` block is one rule, and there can be up to 50. `afk rules` and the Config tab write these for you.

```toml
[[route.rule]]
name = "client code stays on paid plans"
repo = "~/work/acme/**"
never = ["free", "local", "gateway"]
```

| Key | Type | Meaning |
|---|---|---|
| `name` | string | how the rule is shown, changed and removed. One short line; no two rules share a name |
| `task` | list | the kinds of task it is for (`coding`, `quick`, `complex`, `review`, `architecture`, `webdev`, `research`, `security`). None means every kind |
| `repo` | string | a path pattern for the git repository the task runs in: an absolute path or one under `~`, with `*`, `?`, `[ab]` and `**`. For a bracket in a folder's name write `\\[` in TOML; on Windows, where a backslash separates folders, write `?` in its place (it matches any one character, so a little more than the bracket). `afk rules add` and `afk rules set` refuse a pattern that can't be read. One that is already in the file is loaded with a warning and its unreadable part is matched as it is written, so the rule still holds in the folder it names until you repair it. None means anywhere. See [how it matches](../guides/routing.md#route-rules) |
| `use` | list | only these may take the task: CLIs, pool ids, or `plan`, `free`, `local`, `gateway`, `metered` |
| `never` | list | these may not |

A rule with neither `use` nor `never` is valid and does nothing. `afk rules` and the Config tab change `[[route.rule]]` blocks in place. A rule written as an inline list (`rule = [{ ... }]` under `[route]`) is read like any other, but AFK can't edit it; change it with `afk config edit`.

### `[trust]`

| Key | Type | Meaning |
|---|---|---|
| `repos` | list | where [yolo](../guides/permissions.md#yolo-stays-deliberate) may run: git repositories, or folders whose git repositories all count, each an absolute path or one starting with `~`; managed with `afk trust add\|list\|remove`. A project's file can't set a gateway whether or not it is listed |

### `[gateway.<name>]`

A model gateway; see [gateways](../guides/gateways.md). The one with `default = true` (or the only one) is used. Setting `default = true` on one gateway, from the Config tab or with `afk config set gateway.<name>.default true`, takes it from the gateway that had it.

| Key | Type | Meaning |
|---|---|---|
| `url` | string | required; `http` or `https`, with no user info in it |
| `key` | string | a [secret reference](#secrets) to the gateway key, any kind. It is sent with the gateway's model list and given to a gateway launch as `ANTHROPIC_AUTH_TOKEN` (an `env:` key is copied from its variable, any other is read when the CLI starts). It is sent only to this gateway's own `url`: a route whose gateway address no gateway here declares is refused rather than given another gateway's key |
| `kind` | string | `litellm`, `openrouter`, `portkey`, `agentgateway`, `envoy`, `kong`, `cloudflare`, `vercel`, `openai`, `anthropic`, `ollama`, `lmstudio`, `vllm`, `llamacpp` or `localai` (validated; not used for routing yet; `agentgateway` shows its logo on the route card) |
| `formats` | list | `openai-chat`, `openai-responses`, `anthropic-messages` (validated; [assist](../guides/assist.md) refuses a gateway whose list leaves out `openai-chat`; not used for routing yet) |
| `cost` | string | `metered` or `free`. [Assist](../guides/assist.md) counts a gateway that isn't `free` against `assist.monthly_tokens` and needs `assist.allow_metered` for it. Routing takes it as the cost of each model the gateway lists no price for |
| `default` | bool | the gateway to use; at most one |
| `engine` | string | what serves the gateway's models: `vllm`, `ollama`, `llamacpp`, `lmstudio`, `sglang`, `tgi`, `localai` or `mlx`. A label for the route card (its logo and name in the headroom column), not used for routing |
| `mcp` | string | the gateway's MCP endpoint, for [MCP servers](../guides/mcp.md) with `via` set to this gateway (default: `/mcp` on the gateway's host) |
| `host` | string | where that engine runs, such as `factory`; a short label for the route card (default: the gateway's host name) |

A gateway can only be set by you (here or in the environment), never by a cloned project, because AFK sends the gateway its key.

#### `[gateway.<name>.models."<model>"]`

What one model the gateway lists is and costs, by the name the gateway lists it under (quoted when it has a dot). The Config tab's **is** and **cost** rows under Gateways, and `afk gateway set|unset`, write it. See [what AFK knows about each gateway model](../guides/gateways.md#what-afk-knows-about-each-gateway-model).

| Key | Type | Meaning |
| --- | --- | --- |
| `is` | string | the model behind the name, such as `gpt-6-astra` or `Qwen/Qwen3.6-27B`. It decides the benchmark scores the model gets. Unset: what the gateway reports |
| `cost` | string | `free`, `metered`, `subscription` or `unknown`. Unset: what the gateway reports, then the gateway's own `cost` |

Routing picks a gateway model only when both are known; a `metered` one also needs `route.allow_metered`.

### `[local]`

Inference engines on this machine; see [local models](../guides/local-models.md).

| Key | Type | Default | Meaning |
|---|---|---|---|
| `engines` | string | `auto` | `auto` looks on the usual ports (11434, 1234, 8080, 8000, 30000, 5000, 5001, 9997, 12434, 13305, 23333, 9931); `off` looks only at `urls` |
| `urls` | list | | more engines to look at; each an `http(s)` address on this machine (`localhost`, `127.0.0.1`, `::1`) with no user info |
| `gpu` | string | the GPU with the most memory that counts for local models ([`afk local hw`](cli.md#afk-local)) | this machine's GPU, a short label for the route card |
| `installs` | string | `on` | `off` turns [installing, updating and removing engines](../guides/local-models.md#engines) off; starting and stopping still work |
| `idle` | string | `10m` | how long a model AFK loaded for its runs stays after the last run ends before AFK [lets it go](../guides/local-models.md#loaded-for-the-task-unloaded-after) (unloads it, or stops the server AFK started); a duration from `1m` to `24h`, or `off` |
| `idle_others` | string | `off` | `on` lets AFK also unload, once idle, a model it ran on that you loaded yourself; AFK never stops a server it didn't start |
| `busy_gate` | string | `on` | `on` reads the GPUs before routing to a local model: a GPU other programs keep more than 30% busy gets local work only when nothing else can take it, and a cold model that may not fit in the memory they leave is passed over for another route, and used only as the last local choice before a plan's extra usage ([details](../guides/local-models.md#when-other-programs-use-the-gpu)); `off` doesn't look |
| `vllm_sleep` | string | `off` | `on` starts vLLM recipes (`afk local run`) in sleep mode: once idle AFK puts the server to sleep (its weights moved to system memory, its GPU memory freed) instead of stopping it, and wakes it in seconds for the next run. It turns on vLLM's development endpoints, which programs on this machine can reach ([details](../guides/local-models.md#loaded-for-the-task-unloaded-after)) |
| `start_on_route` | string | `on` | `on` lets routing pick a model on a server AFK stopped for being idle, or on an engine AFK installed that isn't running, and AFK starts it first; `off` routes only to engines that run now |

### `[local.sources]`

Where the lists of local models come from; see [sources](../guides/local-models.md#sources). `afk local sources`, the Local tab's Sources view and the web UI set these. Only `config.toml` can set them, never a repository.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `huggingface` | string | `on` | `off` stops AFK listing and searching GGUF repos on Hugging Face |
| `huggingface_token` | string | | a [secret reference](#secrets) to your Hugging Face token, such as `afk:hf.token` (what `afk local sources token` writes), `op://...` or `vault://...`. Never the token itself. `HF_TOKEN` in the environment wins when set |
| `installed` | string | `on` | `off` leaves the models your engines hold out of the list |
| `lmstudio` | string | `on` when LM Studio is installed, else `off` | the list of LM Studio's staff picks, read from `lmstudio.ai` |
| `registry` | string | `off`, or `on` when the registry's catalog is already kept here | the Local AI registry's catalog of tested recipes |

`[local.sources.catalogs.<id>]` adds a catalog of your own in the registry's format, up to 16. The id is lower-case letters, digits and dashes, and not one of the built-in ids.

| Key | Type | Meaning |
|---|---|---|
| `url` | string | an `https` address to download it from (plain `http` only for this machine: `localhost`, `127.0.0.1`, `::1`). A redirect is followed only to another `https` address. One of `url` and `file` |
| `file` | string | a file on this machine, absolute or under `~`, 64 MB at most |
| `name` | string | what to call it in lists. Unset: the id |
| `enabled` | bool | `false` turns it off without forgetting it. Default `true` |

### `[harness.<name>]`

| Key | Type | Meaning |
|---|---|---|
| `enabled` | bool | `false` keeps that CLI (`claude`, `codex`, `opencode`, `grok`, `agy`, `pi`) out of routing |
| `vendor_usage` | bool | `true` lets AFK read the login that CLI saved and ask its vendor for your plan usage, when the CLI reports none itself. Default `false`. Works for `claude` (Anthropic), `grok` (xAI) and `copilot` (GitHub). A vendor's terms may not allow another tool to use its CLI's login, so read [the security page](../security.md#the-vendor-usage-lookup) before turning it on. Only `config.toml` can set it, never a repository |

### `[discovery]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `auto` | bool | `true` | AFK asks each installed CLI for its plan, models and usage, and asks again once the answer is five minutes old. It asks each CLI's status command whether it is signed in whenever it starts. `false` keeps the last answers, the one about being signed in too, until you run `afk harness scan` (or press refresh on the Harnesses tab), sign in with `afk harness login`, the CLI's binary changes, or (for Claude Code and Codex) the CLI's login file changes or another config directory is in use |

### `[alerts]`

When AFK tells you about a plan's limits. See [limit alerts](../guides/pools.md#limit-alerts). Only `config.toml` can set these, never a repository.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `at` | list of whole numbers | `[80, 95]` | percent of a window used at which to alert, from 1 to 100, five at most. `[]` turns these alerts off (`afk config set alerts.at off`), and with them the one raised when a run on a plan has just failed with a rate-limit or quota error |
| `pace` | bool | `true` | alert when a window is heading to run out before it resets, at the rate so far |
| `unused` | whole number | `25` | alert when a window resets within `unused_within` with at least this percent projected unused. `0` turns it off |
| `unused_within` | string | `6h` | how close to the reset the unused alert may be raised: a span of whole minutes such as `6h`, `90m` or `1d`, from `1m` up to `7d`. `afk config set` and the Config tab take nothing else; a shorter or uneven span already in the file (`90s`) still loads and counts as the next whole minute. Never more than the last quarter of the window, so a 5-hour window counts as about to reset in its last 75 minutes at most. The [status line](../guides/pools.md#in-your-status-bar) shows the time to a reset this close |
| `desktop` | bool | `false` | also send each alert as a desktop notification (`notify-send` on Linux, `osascript` on macOS) |

### `[limits.plan]`

The limits on what AFK runs unattended on each plan: the runs `afk bg` and `afk queue` start. See [plan limits](../guides/background.md#plan-limits). `0` turns one off. Only `config.toml` can set these, never a repository.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `shared` | bool | `false` | apply concurrency and hourly start caps across [headless plan attempts on this machine](../guides/background.md#shared-plan-limits). The percentage reserve stays background-only |
| `concurrent` | whole number | `1` | how many background runs go on one plan at once, up to 16 |
| `per_hour` | whole number | `30` | how many background runs start on one plan in an hour, up to 600 |
| `reserve` | whole number | `30` | the share of each of the plan's windows, in percent, left for you, up to 99: no background run starts on the plan while its CLI reports a window fuller than 100 minus this. A plan whose CLI reports no figure has no reserve AFK can check |

### `[[hook]]`

A command of yours that AFK runs when something happens. See [hooks](../guides/hooks.md). Only `config.toml` can hold hooks, never a repository; at most 32.

| Key | Type | Meaning |
|---|---|---|
| `on` | string | the event: `route.chosen`, `run.start`, `run.end`, `run.failed`, `needs.you`, `limit.alert` or `conversation.switch` |
| `run` | list of strings | the program and its arguments, run without a shell. An argument may hold `{event}` `{text}` `{cli}` `{model}` `{pool}` `{task}` `{mode}` `{where}` `{exit}` `{outcome}` `{duration}` `{dir}`; the program can't. A hook with any other `{name}`, or an event AFK doesn't know, is ignored with a warning |

### `[instructions]`

How AFK looks after a project's [instructions](../guides/instructions.md). Only `config.toml` can set these, never a repository.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `warn` | bool | `true` | say on the route card, in `--explain` and before a one-shot run when the chosen CLI would start without the project's instructions |
| `commit` | bool | `false` | leave the files `afk instructions sync` writes out of `.git/info/exclude`, so you can commit them. The next `sync`, `link` or `adopt` takes the earlier entries out |

### `[bench]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `autosync` | bool | `true` | the daily background refresh of the [benchmark catalog](benchmark-catalog.md#refreshing-it) |
| `sources.<name>.enabled` | bool | see meaning | turns a built-in source on or off for `afk bench sync`: `lmarena` (the three LMArena boards), `modelsdev`, `swebench` and `aider` are on by default, `artificialanalysis` is off (it needs your own key). `own` is accepted for later. It also turns a [pack's](../guides/packs.md) leaderboard on or off, by that leaderboard's id; an id that is neither built in nor an installed pack's is warned about and does nothing |
| `weights.<task>.<source>` | number | `1` | how much a source counts when its score is [blended](benchmark-catalog.md#blending-several-sources) with others for that kind of task (`coding_complex`, `coding_standard`, `coding_review`, `architecture`, `security`, `webdev`, `research`, `frontier_synthesis`); `0` leaves it out. Not negative |
| `custom.<id>` | table | | a [leaderboard of your own](benchmark-catalog.md#your-own-sources); `afk bench source add` writes it. One of yours wins over a pack's leaderboard with the same id |
| `override.<model>.<task>` | number | | reserved |

### `[session]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `follow` | bool | `true` | a prompt typed after an answer [carries on the conversation](../guides/route-card.md#conversations) with the same CLI. `false` routes every prompt on its own. A project file can't set it |
| `checkpoints` | bool | `false` | automatically save private [resume notes](../guides/resume.md) with prompts and answers for eligible native conversation turns. User setting only |
| `rollover` | string | `auto` | what AFK does when a conversation's session passes `rollover_at` or `rollover_tokens`: `auto` [starts a fresh session](../guides/route-card.md#starting-afresh-when-the-session-fills) with the context carried over in a note, `ask` only says so (`/rollover` does it), `off` never. A project file can't set it |
| `rollover_at` | int | `70` | the share of the window the CLI reported, in percent, at which a session rolls over. AFK can act sooner if repeating the last measured increase would fill it. `0` turns both off. At most 99 |
| `rollover_tokens` | int | `0` | a token count, by the CLI's own figure, at which a session rolls over whatever its window; the only way for a CLI that reports no window size. `0` is off |
| `rollover_summary` | bool | `true` | allow one more read-only turn for a summary. AFK skips it at 85% or more of a reported window |
| `no_compact` | bool | `true` | turn a CLI's own auto-compaction off for every session AFK starts or reopens, where the CLI can do that for one launch (Claude Code today: [context and compaction](../guides/route-card.md#context-and-compaction)). `false` lets each CLI compact as its own settings say. A project file can't set it |

### `[runs]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `titles` | bool | `true` | a run's record keeps the [first line of its task](../guides/runs.md#task-titles), up to 80 characters, so lists of runs say what each was for. `false` keeps only a hash of it. Served calls never keep one. A project file can't set it |

### `[host]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `serve` | bool | `false` | [`afk host`](../guides/host.md) also answers the model API (`afk serve`) on `serve.listen`. Applies from the host's next start. A project file can't set it |
| `usage_every` | string | `10m` | how often `afk host` reads each plan's usage, from `2m` up to `1d`, or `off`. It also reads shortly before and after each reset a CLI reported. Applies from the host's next start |

Whether `afk host` starts at login isn't a setting: `afk host install` and `uninstall` (or the Config tab's switch) add and remove its service.

### `[web]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `enabled` | bool | `false` | [`afk host`](../guides/host.md) serves the [web UI](../guides/web.md) on `web.listen`. The Config tab asks before it turns it on. A project file can't set it |
| `listen` | string | `127.0.0.1:8485` | where the web UI listens: `host:port` on this computer only (a loopback address or `localhost`). Any other address is refused and the default is used. A listener that isn't open yet uses the new address with the next `afk web open`; one already open moves only when the host starts again |
| `control` | string | `manage` | what a signed-in browser may do: `look` (nothing changes), `manage` (apply or throw away a run's changes, stop and rate runs, everyday settings and route rules, revoke an API key) or `manage+start-runs` (also start read-only and edits runs). Costly settings, permissions, secrets and making or rotating a key stay in the TUI at every level. The web UI can't change any `web.*` key |

### `[terminal]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `status` | string | `auto` | whether AFK [reports its state to the terminal](../guides/terminal-status.md) (idle, working, done, error) with OSC 7501: `auto` in a terminal known to read it (Orca), `on` in any terminal, `off` never. A project file can't set it |

### `[pilot]`

The keys that work from anywhere while Pilot runs (Linux). The easiest way to set them is the [Config tab](../guides/control-panel.md#pilot), which records the keys you press.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `stop_key` | string | none | the key that stops Pilot, such as `super+shift+escape`. An empty value means no key |
| `talk_key` | string | none | the key that turns Pilot's microphone on and off. It can't be the same as `stop_key` |

A key is written as words joined with `+`: any of `super`, `ctrl`, `alt` and `shift`, then one of `a` to `z`, `0` to `9`, `f1` to `f24`, `escape`, `space`, `tab`, `return`, `backspace`, `delete`, `insert`, `home`, `end`, `pageup`, `pagedown`, `up`, `down`, `left`, `right`, `pause`, `print`, `comma`, `period`, `minus`, `equal`, `slash`, `backslash`, `semicolon`, `apostrophe`, `grave`, `bracketleft` or `bracketright`. Name the key without Shift: `super+shift+1`, not `super+!`. It needs `super`, `ctrl` or `alt`, except for `f1` to `f24` and `pause`. AFK refuses keys that other programs need, such as `ctrl+c`. A project file can't set these keys, and neither can the web UI.

### `[secrets]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `backend` | string | `auto` | where a new key goes: `auto` uses the OS keychain when one can be reached and [AFK's encrypted vault](../guides/secrets.md#on-a-machine-with-no-keychain) otherwise; `keychain` or `vault` always use that one. A key already stored stays where it is. `AFK_SECRETS_BACKEND` overrides it |

### `[secrets.vault]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `addr` | string | `$VAULT_ADDR` | the HashiCorp Vault or OpenBao server for `vault://` references |
| `auth` | string | `token` | how AFK signs in: `token`, `approle` or `kubernetes` |
| `role` | string | | the AppRole's role_id, or the Kubernetes auth role; needed by `approle` and `kubernetes` |
| `key` | reference | | where the token (`token`) or the AppRole secret_id (`approle`) is, such as `afk:vault`; never a `vault://` reference. A token with none comes from `VAULT_TOKEN`, then `~/.vault-token` |
| `namespace` | string | `$VAULT_NAMESPACE` | the Vault Enterprise or OpenBao namespace |
| `mount` | string | the method's name | where the sign-in method is mounted |
| `ca_cert` | string | `$VAULT_CACERT` | a PEM file of the CA that signed the server's certificate |

### `[secrets.onepassword]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `auth` | string | `app` | how `op read` signs in: `app`, `service-account` or `connect` |
| `connect_host` | string | `$OP_CONNECT_HOST` | the Connect server, for `connect` |
| `key` | reference | | where the service account's or Connect's token is, such as `afk:onepassword`; never an `op://` reference. AFK sets it in that one `op read`'s environment only |

### `[permissions]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `default` | string | `ask` | the [permission mode](../guides/permissions.md): `read-only`, `ask`, `edits`, `auto` or `yolo` |
| `task.<kind>` | string | | the mode for one kind of task (`coding`, `review`, `quick`, …), over `default` |

`--mode` and `--yolo` win over both. A project's `permissions.default` applies only when it is stricter.

### `[serve]`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `listen` | string | `127.0.0.1:8484` | where [`afk serve`](../guides/serve.md) listens, as `host:port`. The default is this machine only; `0.0.0.0:8484` is every network interface. The API is plain HTTP |
| `agent_gateway` | string | unset | named free gateway with `openai-chat` for [direct inference](../guides/serve.md#direct-inference-for-agents) |
| `agent_model` | string | unset | exact model pinned for all agent keys |
| `plan_runs` | bool | `false` | `true` lets a call through an AFK key run a CLI on its own sign-in (your subscriptions). Off, a call is answered only by a gateway, a local engine or a free pool. Read [using your subscriptions](../guides/serve.md#using-your-subscriptions) first. Only `config.toml` can set it, never a repository |
| `worktrees` | bool | `true` | a call through a key whose folder is in a git checkout, and whose mode edits, works in a [worktree](../guides/worktrees.md) of its own; its changes wait on `afk/<run>` until you apply or discard them. `false` lets it edit the folder directly |
| `tls` | bool | | reserved |

### `[assist]`

The optional [assist model](../guides/assist.md). Only `config.toml` sets it, never a repository.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `fast` | string | `off` | the slot for jobs in the routing path: `off`, `local` or `gateway:<name>` (a `[gateway.<name>]` you have) |
| `fast_model` | string | | the model the fast slot asks, as the engine or gateway lists it |
| `reasoning` | string | `off` | the slot for jobs you start: `off`, `local`, `gateway:<name>` or `plan:<cli>` (that CLI on its own sign-in, as an AFK run) |
| `reasoning_model` | string | | the model the reasoning slot asks; for `plan:<cli>`, empty is the CLI's own default |
| `allow_metered` | bool | `false` | lets a slot use a gateway whose `cost` isn't `"free"` |
| `monthly_tokens` | int | `0` | the metered tokens after which assist starts no new call for the rest of the calendar month, counted from the usage the gateway reports; the call that crosses it can go over; 0 uses none |

### Reserved sections

These are validated so a file written now keeps working, but AFK doesn't act on them yet:

| Section | Keys |
|---|---|
| `[telemetry.<name>]` | `kind`, `endpoint`, `key` (a secret reference), `content` |
| `[source.<name>]` | `kind`, `repo`, `labels`, `task`, `mode` (a permission mode), `approve_plan` |

### Secrets

A key in config is always a reference to where the secret is, never the secret:

| Reference | Where |
|---|---|
| `afk:NAME` | AFK's own store, in your OS keychain: the Secret Service on Linux and the BSDs (GNOME Keyring, KWallet, KeePassXC), the Keychain on macOS, the Credential Manager on Windows; or, on a machine with none, AFK's encrypted vault (`[secrets]`). `afk secret set NAME` puts a value there, and so does pasting a key into a key row on the Config tab. See [keys and secrets](../guides/secrets.md) |
| `env:NAME` | an environment variable |
| `file:/abs/path` or `file:~/path` | a file only you can read (outside Windows AFK refuses one that group or others can read; `chmod 600` it) |
| `cmd:program args` | a command that prints it, run by `sh -c` (`cmd /C` on Windows) |
| `op://vault/item` | 1Password, read with `op read`, signed in as `[secrets.onepassword]` says |
| `vault://mount/path#field` | HashiCorp Vault or OpenBao, KV version 2, read from the server `[secrets.vault]` names ([how](../guides/secrets.md#hashicorp-vault-and-openbao)) |
| `keychain:NAME` | the OS keychain: `security find-generic-password -s NAME -w` on macOS, `secret-tool lookup service NAME` on Linux; not yet on Windows |

A value that isn't a reference is refused, and the error never repeats it; `afk config set` names `afk secret set <name> --for <setting>` instead, which keeps the key out of your shell history. AFK resolves a reference only at the moment the secret is used and never writes the value to disk or prints it; `afk config get` and every `--json` output show the reference. The [assist model](../guides/assist.md) takes every kind: it reads the key right before it calls the gateway, with up to a minute for a command, 1Password or the keychain (time that doesn't count against the slot's own timeout). The value has white space trimmed from both ends, and an empty one is an error. A `cmd:` that fails is reported with its command line, so keep the secret itself out of that line (`cmd:pass show gateway`, never `cmd:echo sk-...`). For a metered gateway, assist checks `allow_metered` and the monthly cap before it reads the key, so a call that would be refused doesn't run the lookup. Launching a gateway route takes every kind too: an `env:` key is copied from its variable when the CLI starts, and any other is read then (the launch plan's `env_ref` names only the reference). The gateway's model list is asked with the key as well; there a command, 1Password or the keychain runs without the terminal (an app prompt still shows), a key read that way is kept in memory for four hours, and a lookup that failed, or a key the gateway refused, waits two minutes before it is read again.

## What a project can set

A cloned repository is someone else's file, so its `.afk/config.json` may only make routing choices for itself:

```json
{
  "route": {
    "prefer": "cheap",
    "prefer_free": true,
    "rules": [
      { "name": "this code stays off free tiers", "never": ["free"] },
      { "name": "reviews here go to Codex", "task": ["review"], "use": ["codex"] }
    ]
  },
  "permissions": { "default": "read-only" }
}
```

| Key | Meaning |
|---|---|
| `route.prefer` | as in config.toml |
| `route.prefer_free` | as in config.toml |
| `route.rules` | [route rules](../guides/routing.md#route-rules) for this project, added to yours: `name`, `task`, `use` and `never` as in `[[route.rule]]`. They take no `repo`, because they are for this project. A rule only narrows, so a project can keep work away from a route but can't open one you haven't allowed. A rule that isn't valid is ignored with a warning |
| `permissions.default` | a [permission mode](../guides/permissions.md), taken only when it is stricter than yours |

Anything else (a gateway, a key, an install, telemetry, a work source, trust, a looser mode, other `route` keys) is ignored, and AFK prints a warning naming each key.

AFK reads the file in the current directory (or `--repo <dir>`) and the one in every folder above it, up to the root of the git repository, so a project's settings hold in its subfolders. Going deeper can only add to them:

- every file's `route.rules` hold
- the strictest `permissions.default` among them holds, so an empty file in a subfolder doesn't loosen the root's mode
- `route.prefer` and `route.prefer_free` come from the nearest file that sets them (for `prefer_free`, under either its new name or the older `router.prefer_free_for_low_risk`)

Outside a git repository only the folder's own file is read. With `--repo <dir>`, the rules of the project you are standing in hold too, because that is where the CLI starts.

A rule AFK wouldn't write itself (a name with a text-direction mark in it) is kept in force and warned about, in a project's file and in config.toml alike.

From the older `router` block only `prefer_free_for_low_risk` is still read, as `route.prefer_free`. Its `litellm_base_url`, `allow_metered_api`, `allow_free_reviewers` and `security_models` are ignored with a warning naming each, even for a project in `trust.repos`: a gateway receives your key, and the others would spend money, lower review quality or claim an entitlement on your behalf. Set them in your own config.toml instead.

## afk config

| Command | What it does |
|---|---|
| `afk config path [--json]` | prints where config.toml, afk.lock, the state directory and an old router.json are |
| `afk config get [key] [--json]` | a key's value and whether it came from config.toml or the default; with no key, the whole file. Secret references are shown as references |
| `afk config set <key> <value> [--dry-run] [--json]` | sets one key and prints the diff. Lists take commas (`afk config set trust.repos ~/a,~/b`). The new file is validated before it is written; comments, key order and spacing are kept. `--dry-run` shows the diff and writes nothing |
| `afk config edit` | opens a copy in `$VISUAL` or `$EDITOR` and saves it only if it validates and nobody changed the file meanwhile |
| `afk config migrate [--dry-run] [--json]` | writes config.toml from the older settings (below) and shows the diff; `--dry-run` writes nothing |

While `router.json` holds your settings and config.toml doesn't exist yet, `set` and `edit` refuse to create config.toml (it would silently stop router.json from being read): run `afk config migrate` first.

Every write replaces the file atomically (a temporary file renamed into place). The whole read, change and write happens while holding a short lock, so two `afk config set` calls never lose each other's change, and `migrate` and `edit` refuse to write over a file that changed after they read it.

## Migrating from router.json

While `config.toml` doesn't exist, `~/.config/afk/router.json` and the `AFK_*` variables work exactly as before. `afk config migrate` copies them into config.toml:

| From | To |
|---|---|
| `router.json` `litellm_base_url`, or `AFK_LITELLM_BASE_URL` | `[gateway.default]` with `kind = "litellm"`, `url`, `key = "env:AFK_GATEWAY_KEY"` (or the variable `AFK_GATEWAY_KEY_ENV` names), `default = true` |
| `router.json` `security_models`, or `AFK_SECURITY_MODELS` | `route.security_models` |
| `router.json` `trusted_repos` | `trust.repos` |
| `AFK_ROUTER_PREFER_FREE`, `AFK_ROUTER_ALLOW_METERED_API`, `AFK_ROUTER_ALLOW_FREE_REVIEWERS` | `route.prefer_free`, `route.allow_metered`, `route.allow_free_reviewers` |
| `AFK_SKIP_BENCHMARK_AUTOSYNC=1` | `bench.autosync = false` |

It writes what AFK uses today: when `AFK_LITELLM_BASE_URL` is set, that address goes into config.toml rather than router.json's, and the command says so. It reads no secret: the gateway key becomes a reference to the variable that holds it. A gateway address with user info in it (a credential) is not copied; the command says so. Keys config.toml already sets are kept. The old files are never deleted or changed; once config.toml exists, `router.json` is no longer read. The environment variables keep winning over the file.

## afk.lock

`afk.lock` records what AFK installs and has a hash for, so a setup can be reproduced on another machine and an npm install undone exactly. `afk harness add` and `update` write it today (kind `harness`): `npm:<package>@<version>` with npm's hash, which pins that install, or `script:<url>` with the hash of the vendor's install script that was run. A script installs whatever its vendor serves that day, so that record says what ran and pins nothing, and no command undoes it. What `brew` or `winget` installed isn't recorded: they give no hash. `afk pack` writes kind `pack`: `version` is the branch, tag or commit it follows (empty for the default branch), `source` is `git:<url>@<commit>`, and `integrity` is a SHA-256 of the pack's files outside `.git` ([packs](../guides/packs.md#pinned-and-checked-before-an-update)). Skills, MCP servers and tools will follow.

```toml
version = 1

[[install]]
name = "pdf"
kind = "skill"                      # skill | mcp | tool | harness
version = "1.2.0"
source = "github:org/repo/skills/pdf@3f2a9c1"
integrity = "sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="
harnesses = ["claude", "codex"]
installed_at = 2026-11-26T12:00:00Z
```

| Field | Meaning |
|---|---|
| `name`, `kind` | what it is; unique per kind |
| `version`, `source` | the exact version and where it came from, pinned (`npm:pkg@1.2.3`, `github:owner/repo@<commit>`, a local path) |
| `integrity` | `sha256-`, `sha384-` or `sha512-` with the base64 hash, as npm writes it |
| `harnesses` | the CLIs it was written into |
| `installed_at` | when |

## Environment variables

### Routing

| Variable | Meaning |
|---|---|
| `AFK_GATEWAY_URL` | the model gateway's base URL. `AFK_LITELLM_BASE_URL`, its older name, is still read (with a warning) until the release after next |
| `AFK_GATEWAY_KEY` | the gateway's key |
| `AFK_GATEWAY_KEY_ENV` | the name of another variable that holds the gateway key |
| `AFK_KEEP_SECRETS` | `1`/`true`: leave the gateway key variables in the environment of the CLIs AFK starts (they are removed by default) |
| `AFK_ROUTER_PREFER_FREE` | `1`/`true`: as `route.prefer_free` |
| `AFK_ROUTER_ALLOW_FREE_REVIEWERS` | `1`/`true`: as `route.allow_free_reviewers` |
| `AFK_ROUTER_ALLOW_METERED_API` | `1`/`true`: as `route.allow_metered` |
| `AFK_SECURITY_MODELS` | comma-separated, as `route.security_models` |
| `AFK_ROUTER_FAILOVER` | `any`, `same-pool` or `none`: as `route.failover` |
| `AFK_ROUTER_LEARN` | `0`/`false` or `1`/`true`: as `route.learn` |
| `AFK_ROUTER_PACING` | `0`/`false` or `1`/`true`: as `route.pacing` |
| `AFK_ROUTER_BENCHMARKS_FILE` | use this benchmark catalog instead of the synced or built-in one |
| `AFK_DISCOVERED_MODELS_FILE` | read models the CLIs reported from this file |

### Discovery and pools

| Variable | Meaning |
|---|---|
| `AFK_HARNESS_BIN_DIR` | the only directory AFK looks in for CLIs |
| `AFK_ROUTER_BIN_CACHE_SEC` | how long a CLI's `--version` answer is remembered (default 300; `0` checks every time) |
| `AFK_ROUTER_BIN_FAIL_CACHE_SEC` | how long a failed answer is remembered (default 30) |
| `AFK_ROUTER_BIN_CACHE_FILE` | where those answers are kept |
| `AFK_CLAUDE_CREDS_FILE`, `AFK_CODEX_AUTH_FILE`, `AFK_GROK_AUTH_FILE`, `AFK_OPENCODE_AUTH_FILE` | check for a CLI's login file here instead of its default place (only that it exists and is larger than 4 bytes; it is never opened). Codex's defaults to `$CODEX_HOME/auth.json` when `CODEX_HOME` is set |
| `AFK_CODEX_SESSIONS_DIR` | read Codex's rate limits from here |
| `CLAUDE_CONFIG_DIR`, `CODEX_HOME` | honoured as the CLIs themselves honour them |
| `AFK_LOCAL_ENGINES` | `off` looks for no [local engines](../guides/local-models.md) |
| `AFK_LOCAL_INSTALLS` | `off` turns engine installs off, as `local.installs = "off"` |
| `AFK_ROUTER_SIGNALS_FILE` | use this [signals file](../guides/pools.md#failure-signals) instead of `~/.config/afk/pool-signals.json` (or the one beside `AFK_CONFIG`) |

### Benchmark sync

| Variable | Meaning |
|---|---|
| `AFK_SKIP_BENCHMARK_AUTOSYNC=1` | don't refresh the catalog in the background |
| `AFK_BENCHMARK_TTL_SEC` | refresh a catalog older than this (default 86400, a day) |
| `AFK_BENCHMARK_RETRY_SEC` | wait this long after an attempt before another (default 900) |
| `AFK_BENCHMARK_CARRY_SEC` | keep a measured score this long while its board is unreachable (default 1209600, 14 days) |
| `AFK_BENCHMARK_FEED_DIR` | read the feeds from files in this directory instead of the network |

### Launching and display

| Variable | Meaning |
|---|---|
| `AFK_STATE_DIR` | AFK's one state folder, as a full path (a relative one is ignored): run records, background runs, handoff notes, sign-in and account answers, the separate Claude config for gateway routes, vendor install scripts, and the empty directory npm is run from (default `$XDG_STATE_HOME/afk`, else `~/.local/state/afk`). Worktrees stay in `$XDG_STATE_HOME/afk/worktrees` (else `~/.local/state/afk/worktrees`) whatever it is set to, because git finds a worktree by its full path. A folder it names starts empty: your state stays in `~/.local/state/afk/` until you run `afk state move`, so pointing it at a scratch folder for a test never takes your state with it |
| `AFK_RELEASE_COOLDOWN_DAYS` | how many days a new release waits before `afk harness add` and `update` install it as latest (default 3, `0` for no wait) |
| `NO_COLOR`, `TERM=dumb`, `AFK_MOTION=off` | no animation (and no colour for `NO_COLOR`) |
| `AFK_LOGOS=text`, `pixel`, `kitty`, `iterm` or `sixel` | route logos as text tags (the default in terminals that draw no images: Apple Terminal, Alacritty, the Linux console, tmux and screen), as two-cell pixel marks (only when you ask for them), as images through the kitty graphics protocol (the default in kitty and Ghostty), as iTerm2 inline images (the default in iTerm2, WezTerm, Warp, VS Code and JetBrains IDEs), or as Sixel (the default where the terminal says it draws Sixel) |
| `AFK_SECRETS_BACKEND` | `auto`, `keychain` or `vault`: where new keys go, over `secrets.backend` |
| `VAULT_ADDR`, `VAULT_TOKEN`, `VAULT_NAMESPACE`, `VAULT_CACERT` | the Vault server and sign-in for `vault://` references when `[secrets.vault]` doesn't say |
| `AFK_VAULT_K8S_TOKEN_FILE` | the service account token file for Vault's Kubernetes sign-in (default `/var/run/secrets/kubernetes.io/serviceaccount/token`) |
| `XDG_CONFIG_HOME` | the base for `afk/config.toml` |
| `XDG_STATE_HOME` | the base for `afk/`, AFK's state folder |
| `AFK_CONFIG` | use this config.toml instead. The files AFK keeps in `~/.config/afk` (the synced benchmark catalog, pool failure signals, the CLI version cache and `discovered-models.json`) are kept beside it too, so a test config doesn't set aside your own plans after its failed runs. When that folder can't be written to, they stay in `~/.config/afk`. If that folder is tracked by git (a dotfiles repository), ignore these files there |

## Files AFK keeps

AFK keeps its state in one folder, `~/.local/state/afk/` (`$XDG_STATE_HOME/afk/`, or `AFK_STATE_DIR`). Older versions spread it over `~/.config/afk/state/`, `~/.local/state/agent-flow-kit/` and `~/.local/state/afk/`. The first afk command after an upgrade moves the first two into the one folder and says so. While `AFK_STATE_DIR` is set nothing moves on its own: the folder it names may be a scratch one, and AFK says once where your state still is. `afk state` shows the state folder and any older folder that still holds state, and `afk state move` moves it in (the default `~/.local/state/afk/` too, when `AFK_STATE_DIR` puts the state folder somewhere else). A file something wrote to in the last two minutes, perhaps an older afk still running, waits for a later command; the rest moves now, and AFK's records of the MCP servers and skills it manages and your account answers always move at once. Worktrees and the install receipt are never moved, and the old vendor install scripts folder becomes `install-scripts/`, since `install` is the install script's receipt. A file the state folder already has is never replaced: the older copy is kept beside it as `<name>.old`. Folders in both are merged, and an old folder is removed once it is empty. Anything that can't be moved stays where it was, and the next command tries again, so no run history is lost.

| File | What |
|---|---|
| `~/.local/state/afk/runs/<id>.json` | [run records](../guides/runs.md) |
| `~/.config/afk/pool-signals.json` | [failure signals](../guides/pools.md#failure-signals); beside `AFK_CONFIG` when it is set, like the other `~/.config/afk` files below |
| `~/.local/state/afk/accounts.json` | what each CLI last reported about this account (plan name, model names, usage figures; never a login), reused for five minutes; `AFK_ACCOUNTS_FILE` names another file |
| `~/.local/state/afk/signin.json` | what each CLI's status command last said about being signed in (yes or no, and for Codex whether it is on its plan or an API key; never a login), with the path, size and time of the login file it was about, which is how AFK knows the answer is for another login. The [status line](../guides/pools.md#in-your-status-bar) and `afk pools check` reuse it for five minutes, and everything does while `discovery.auto` is off. `afk harness scan` and `afk harness login` clear it; `AFK_SIGNIN_FILE` names another file |
| `~/.local/state/afk/plan-usage.json` | the last plan usage a CLI reported in AFK's own runs (Claude's `rate_limit_event`), see [how usage is measured](../guides/pools.md#how-usage-is-measured); `AFK_PLAN_USAGE_FILE` names another file |
| `~/.config/afk/harness-bin-cache.json` | which CLIs answered `--version`, five minutes |
| `~/.config/afk/benchmarks.json` | the [synced benchmark catalog](benchmark-catalog.md#refreshing-it), used when present and current; `.sync-attempt` beside it marks the last attempt. With `AFK_CONFIG` set, it is kept beside that file instead |
| `~/.config/afk/discovered-models.json` | models the CLIs reported, written by older AFK versions; read while it is less than 7 days old and ignored (with a note) after that, since nothing updates it now. `AFK_DISCOVERED_MODELS_FILE` names a file that is always read |
| `~/.local/state/afk/skills.json`, `~/.local/state/afk/mcp.json` | which skill copies and MCP entries AFK wrote, so it never touches yours; backups of what a sync replaced are under `~/.local/state/afk/backups/` (the last 20 of each) |
| `~/.local/state/afk/gateway-claude/` | the separate Claude config for gateway routes |
| `~/.local/state/afk/gateway-models.json` | what LiteLLM's `/model/info` last said about each gateway model (upstream model names and prices, never a key), kept an hour while the model list is the same; see [what AFK knows about each gateway model](../guides/gateways.md#what-afk-knows-about-each-gateway-model) |
| `~/.local/state/afk/keys.json` | your [API keys](../guides/serve.md#keys): names, limits and a hash of each key, never a key itself (mode 600); `AFK_KEYS_FILE` names another file. Deleting it deletes every key |
| `~/.local/state/afk/alerts.json` | which [limit alerts](../guides/pools.md#limit-alerts) were shown, and for which window, so each is raised once. Deleting it makes every current alert new again |
| `~/.local/state/afk/events/<run>.ndjson` | what each run did, step by step ([run events](../guides/runs.md#following-a-run)): never the task or the answer (mode 600). `<run>.lock` beside it is held while the run writes. Removed 30 days after the run's last event |
| `~/.local/state/afk/bg/` | the [background runs](../guides/background.md): one private file per run with its prompt and answer, the supervisor's lock and log, and `starts.json`, the runs started on each plan in the last hour, for `limits.plan.per_hour` |
| `~/.local/state/afk/cli-versions.json` | the version each CLI answered with, kept for a day or until its executable changes (ten minutes when it didn't answer), for [project instructions](../guides/instructions.md) (an older Claude Code doesn't read `AGENTS.md`) |
| `~/.local/state/afk/install` | the [install script](../getting-started/install.md#with-the-install-script)'s receipt: the path it installed `afk` to and that file's SHA-256. `afk update` replaces an afk only when this file names it and the file is still the one that was installed, and rewrites the receipt afterwards. Deleting it makes `afk update` leave that afk alone |
| `~/.local/state/afk/usage-history.ndjson` | the usage readings each plan's CLI reported, one line each, for the [plan report](../guides/report.md) and the web UI's timeline: each plan's windows, and each limit a plan puts on some models alone (Claude's weekly Fable limit) as a line of its own with `limit` naming the models. Moved to `usage-history.ndjson.1` past 8 MB. Deleting both files forgets the history |
| `~/.local/share/afk/packs/<name>` | each installed [pack](../guides/packs.md), a git checkout (`$XDG_DATA_HOME/afk/packs` when that is set). Removing one by hand makes it bring nothing; `afk pack remove` also takes its line out of `afk.lock` |
| `~/.local/state/afk/hooks.log` | what each [hook](../guides/hooks.md) printed and how it ended. Moved to `hooks.log.1` past 1 MB |
| `~/.local/state/afk/assist/metered.json` | the tokens a metered gateway reported for the [assist model](../guides/assist.md) this month, and how many answers came without their usage |
| `~/.local/state/afk/backups/assist/` | each file `afk assist shorten` replaced, as it was |
| `~/.local/state/afk/secrets.vault` | [AFK's encrypted vault](../guides/secrets.md#on-a-machine-with-no-keychain), when you made one (mode 600): each value sealed, never the key. `secrets.vault.key.cred` beside it is the key sealed by systemd-creds. Deleting the vault deletes every key in it |
| `~/.local/state/afk/serve.json` | the running `afk serve`: its process id and address, removed when it stops (`host: true` when [`afk host`](../guides/host.md) answers the API) |
| `~/.local/state/afk/host.json`, `host.lock`, `host.log` | the running [`afk host`](../guides/host.md): its process, socket and version, removed when it stops; the lock it holds while it runs; and what a host started in the background wrote |
| `~/.local/state/afk/audit.ndjson` | each change made through `afk host`'s API: when, who, what and whether it worked, never a secret or a prompt (mode 600). Moved to `audit.ndjson.1` past 4 MB |
| `~/.local/state/afk/web-sessions.json` | the [web UI](../guides/web.md)'s signed-in browsers: a hash of each session and when it runs out, never the session itself (mode 600). `afk web signout` empties it |
| `~/.local/state/afk/web/open.html` | the page `afk web open` hands the browser, holding the one-time link (mode 600). The link works once and runs out after 2 minutes |
| `$XDG_RUNTIME_DIR/afk/host.sock` | `afk host`'s socket (mode 600), in the state folder when `XDG_RUNTIME_DIR` isn't set |

All of them can be deleted; AFK recreates what it needs. Without `state/skills.json` or `state/mcp.json`, AFK no longer knows which copies it wrote, so it treats them as yours and leaves them alone.
