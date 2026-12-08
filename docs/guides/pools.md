# Subscription pools

A pool is one source of model usage: a plan login, a free tier, or a gateway. AFK shows how much of each plan is left in its current window (five hours or a week) **only when the plan's own CLI reported it**, and uses that to spread work across your plans. When no CLI has reported a figure, AFK shows `usage unknown`. It never estimates one.

| Pool | Feeds |
|---|---|
| `anthropic-max` | `claude` (Claude Pro/Max) |
| `openai-plus` | `codex` (ChatGPT plans) |
| `antigravity-pool` | `agy` |
| `xai-grok` | `grok` |
| `opencode-free` | `opencode` free models |
| `litellm-local` | a model gateway, see [gateways](gateways.md) |

AFK doesn't know which tier of a plan you pay for, and doesn't guess. The Usage tab names a plan in general ("Claude plan", "Grok plan") and adds the tier only when the CLI itself reported it, as Codex does ("ChatGPT plan · pro").

`afk pools` lists every pool AFK knows. A plan whose CLI isn't installed, and that no installed CLI is signed in to, shows `-` and says so (`xai-grok  -  grok isn't installed`) instead of a state, since nothing on this machine can use it. `afk pools --json` keeps the full probe.

A reported figure is as old as the last time the CLI reported it. When that is more than 15 minutes ago AFK says so beside it (`read 3h ago` on the route card, a line under the plan on the Usage tab, and in `afk pools`), so an old reading is not taken for the plan's state right now.

## How usage is measured

A pool has a usage figure only from the provider's own report:

- **Codex**: Codex's own app server (`codex app-server`, asked for `account/rateLimits/read`), which gives the plan, each usage window with its reset time, the credit balance and, on a workspace plan, your monthly credit limit (see [business, team and enterprise plans](#business-team-and-enterprise-plans)). It starts no session and spends nothing. Codex also writes its limits into its session files (`rollout-*.jsonl` under `$CODEX_HOME/sessions`); AFK reads those too and uses whichever reading is newer.
- **Claude**: `claude auth status` gives the plan name. Claude Code reads its own usage when AFK asks it with a `get_usage` control request (`claude -p --input-format stream-json`, the same way AFK lists its models): no message is sent, so no turn runs, and Claude Code asks Anthropic with the login it keeps, the macOS Keychain included, so AFK never sees that login. The answer has the plan's windows, the limits on some models alone, extra usage and an enterprise seat's usage credits. A Claude Code too old to answer `get_usage` gives usage only in the `rate_limit_event` that it prints in its stream-json output, which `afk -p` asks for (`--output-format stream-json --verbose`). It has the plan's utilization per window (five-hour and weekly; overage windows don't count) and when each resets. AFK keeps the last reading in `~/.local/state/afk/plan-usage.json` and uses it until its window resets, for at most 12 hours. On such a Claude Code the figure is as of the last `afk -p` run on Claude; the route card says `measured (last -p)` and names the fuller window (5h or weekly). If Claude refused the call, the limit it named counts as full until the reset time Claude gave.
- **Grok**: `grok usage` answers only while Grok's background service runs, so there is no figure from the CLI. The pool says so: `usage unknown (Grok shows plan usage only inside grok, with /usage)`.
- **Antigravity**: `agy usage --json` (agy 1.5.22 and later); an older agy is asked with its own `/usage` command, run in print mode (`agy -p /usage --output-format json`). agy answers a slash command itself, so no prompt reaches a model: the answer has a turn count of 0, no conversation and no tokens. It lists each group of models (Gemini, and Claude and GPT) with what is left of its weekly and 5-hour windows. The pool shows the fullest window of any group. A window with nothing used yet has no reset time: agy reports one there that is always the current time plus a week, which moves each time it is asked, since the window starts at first use. If an answer ever shows that a turn ran, AFK stops running the command on that install and says so. agy before 1.1.11 is not asked.
- **Anything else**: `usage unknown`.

AFK never sends a prompt to find out usage and never guesses. It opens a login file for usage only for a CLI you turned the vendor usage lookup on for (below); otherwise never.

### The vendor usage lookup

Grok and Copilot have no way to print plan usage outside a run, and neither has a Claude Code too old to answer `get_usage`. Their vendors do answer it to the login the CLI uses, which is how each CLI's own usage screen gets it. You can let AFK ask the same way, one CLI at a time:

```toml
[harness.claude]
vendor_usage = true
```

or on the Config tab (`harness.claude.vendor_usage`, `harness.grok.vendor_usage`, `harness.copilot.vendor_usage`), where enter flips the switch. Turning one on shows the warning first and takes one more enter. It is off by default, because a vendor's terms may not allow another tool to use its CLI's login. That is yours to weigh.

With it on, AFK reads the access token from the CLI's login file, sends one request to the vendor's own host (`api.anthropic.com` for Claude, `cli-chat-proxy.grok.com` for Grok), and drops the token. For Copilot it takes a GitHub token from `COPILOT_GITHUB_TOKEN`, `GH_TOKEN` or `GITHUB_TOKEN`, else from `gh auth token`, and asks `api.github.com/copilot_internal/user` (`api.<name>.ghe.com` when `COPILOT_GH_HOST` or `GH_HOST` names a GHE.com host) for the plan and its monthly premium requests or AI credits. Copilot's own `/login` (kept in the system keychain) is never opened, so if you signed in to Copilot and to `gh` with different GitHub accounts, the figures are for the `gh` account; set `COPILOT_GITHUB_TOKEN` to pick the account. The figures show on Copilot's Usage card only: Copilot is not a routing pool. A GitHub Enterprise Server host isn't asked. It never stores, prints, refreshes or rewrites a login, and follows no redirect. An expired login is left for the CLI to renew: the pool says to open the CLI once. The figure shows as `reported by the vendor's usage service`, with extra usage when the vendor reports it. The CLI's own sources are still tried first, and a newer reading from a run wins.

On macOS Claude Code keeps its login in the keychain, which AFK doesn't open, so the Claude lookup gives no figure there. A Claude Code that answers `get_usage` doesn't need the lookup, on macOS or anywhere else. An unknown plan still routes; its usage just doesn't count for or against it. When a CLI reports usage beyond the plan's windows (Codex's credit balance), the pool shows it as `extra usage`.

Each CLI is asked through [its own module](harnesses.md#what-afk-asks-each-cli), and the answer is reused for five minutes (`~/.local/state/afk/accounts.json`).

### Business, team and enterprise plans

A seat on a company plan often has no 5-hour or weekly window. What it has instead is a monthly cap, set by the workspace or organization, and AFK shows that cap when the CLI or vendor reports it, under its own name, on the plan card (`Monthly credit limit · month`, with the amount used, and the reset when the CLI gives one; Claude's usage credits come without one) and in the web UI. For Codex and Claude it also shows in `afk pools` and counts in routing like any other limit of the plan: a cap at 100% means the plan is spent until it resets, and a newer reading of another window doesn't lift it. Copilot has no routing pool, so its allowance shows on its card only.

| CLI | What a company plan reports | Where AFK reads it |
|---|---|---|
| Codex (ChatGPT Business, Enterprise, Edu) | `Monthly credit limit` (or `Monthly spend limit` in dollars): your share of the workspace's credits, as Codex's own `/status` shows it. When the workspace or your allowance runs out, Codex says so, and AFK shows the plan as spent with Codex's reason. A workspace with no per-person cap says it runs on the workspace's credits | Codex's app server, as above |
| Claude Code (Team, Enterprise) | the 5-hour and weekly windows on a seat that has them; on a seat billed by usage, `Usage credits`, the monthly cap with the dollars spent | Claude Code's own `get_usage` |
| Copilot (Business, Enterprise) | `Premium requests` or `AI credits`: the monthly allowance GitHub reports for your seat, with what is used | the vendor usage lookup, when you turn it on for Copilot |

What these plans don't report, AFK says rather than guesses:

- An Anthropic enterprise seat whose organization set a spend limit per member has every figure empty in Anthropic's answer; that limit shows only in claude.ai, Settings > Usage. The card says so.
- Copilot pools a company's AI credits across its seats. When GitHub reports no allowance for your seat, the card says the pool shows in the organization's billing settings. Copilot's 5-hour and weekly session limits come only with a model call, so they show only inside `copilot`, with `/usage`.
- A CLI that runs on a key or a cloud account rather than a plan (an API key, Amazon Bedrock, Google Vertex) has no plan limits. Claude Code says so, and the card does too.

A [failure signal](#failure-signals) from a real run sets a pool aside for a while. That is a state, not a figure: the pool shows as set aside, with no percentage made up for it.

Which plan Codex uses (ChatGPT or an API key) comes from `codex login status`; when it can't answer, Codex is bound to neither rather than guessed. A CLI that runs on an API key draws on no plan at all: see [a CLI on an API key](#a-cli-on-an-api-key). Claude's and Codex's folders follow `CLAUDE_CONFIG_DIR` and `CODEX_HOME` when they are set. Which vendor plans OpenCode or Pi are signed in to is written only inside their credential files, so AFK doesn't count them against those plans: OpenCode draws on its own free pool. If Claude's or Codex's own status command says it is signed out, or Grok says it isn't signed in (also when its saved login has run out), or Antigravity (whose own check only ever confirms a sign-in) is installed with no login on disk, that plan's pool is offline, shows `not signed in`, and AFK says which sign-in command to run. Being installed is not being signed in.

## A CLI on an API key

A CLI signed in to a plan can still be run on an API key, and then every run is billed per token to the key's account and the plan isn't touched. AFK counts such a CLI as pay-per-token, whichever CLI it is:

| CLI | AFK counts it as on an API key when | From |
|---|---|---|
| Claude Code | `ANTHROPIC_API_KEY` is set | its documentation: the key is used in place of the subscription even when signed in, and always with `-p`, which is how AFK runs it |
| Codex | `codex login status` says "API key", or `CODEX_API_KEY` is set | the CLI's own answer; and its documentation, for the variable `codex exec` reads |
| Grok | `XAI_API_KEY` is set and there is no saved sign-in | its documentation: a saved sign-in wins over the variable |

AFK looks only at whether the variable is set. It never reads, keeps or prints the value.

What follows from it:

- **Routing leaves the CLI's own models out** while `route.allow_metered` is off, which is the default. AFK is for running on what you already pay for, and it doesn't spend on a key without being told to. That holds wherever AFK picks the CLI: for a task it routes, for `--harness` alone, for `--model` alone, and when a failed run moves on to another route. When that leaves no route at all, the message says which variable it saw and the two ways on: turn `route.allow_metered` on, or take the variable out of the shell AFK starts from. When another CLI takes the task, nothing is said. A gateway or local route that runs on the same CLI is not on the key, and is routed to as before. A model the catalog has behind a gateway that isn't set up here would run on the CLI's own sign-in, so `--model` alone doesn't start it on the key either: the message says so, and naming the CLI with `--harness` runs it.
- **With `route.allow_metered` on** the CLI is routed to as a pay-per-token route. Its cost shows as `pay-per-token`, it has no headroom figure, and the plan's usage neither helps nor hurts it.
- **A route you pin still runs** (`--harness` with `--model`, or `/harness` and `/model`). The pin is your choice, and the route card says it is billed to the key.
- **A conversation follows what the CLI is on now.** A follow-up in a conversation that began on the plan, on a CLI that has a key by then, is refused while `route.allow_metered` is off, with the reason. With it on, the follow-up runs, says first that the key pays for it, and is recorded as pay-per-token. A conversation that began on a key and whose key is gone carries on as a plan run.
- **A failed run sets the key aside, not the plan.** A quota, rate-limit or sign-in failure on a key is recorded against that CLI's key (`api-key-claude`, `api-key-codex`, `api-key-grok`), so the next run doesn't walk into it again, another CLI's key is not touched, and the plan is still there once the key is gone. A quota failure holds for an hour. A refused key from a variable holds for an hour too, and Codex signed in with a key until it is signed in again or a day has passed. `afk pools clear api-key-claude` takes it back sooner.
- **Every run a key pays for says so before it starts**, in AFK, with `-p` and when AFK hands you the CLI's own screen: `afk: claude runs on an API key, billed per token (ANTHROPIC_API_KEY is set)`.
- **[Rules](routing.md#rules) see it as `metered`**, not `plan`.
- **`afk serve` doesn't send a served call there while `route.allow_metered` is off**, even with `serve.plan_runs` on and even on a harness key that names the CLI and a model. The caller isn't you, so their choice of route is not a pin you made. With `route.allow_metered` on, the call runs as a pay-per-token route. Without `serve.plan_runs` it doesn't reach the CLI at all, key or no key.
- `afk pools` shows the plan as `on an API key, pay-per-token` when the plan has no figure of its own, and names the key beside a figure the plan still reports. The Harnesses and Usage tabs, the plain `afk harness` table and `afk harness scan` say `API key` where they would say `signed in`. The Benchmarks tab lists the CLI's models only while routing would pick from them.

What AFK can't see:

- A key set inside the CLI's own settings, such as a per-model `api_key` or `env_key` in Grok's `config.toml`.
- Other ways Claude Code is billed outside a subscription (`ANTHROPIC_AUTH_TOKEN`, Bedrock, Vertex). Its documentation doesn't say how those rank against a sign-in, so AFK doesn't guess.
- Whether you declined the key when Claude Code asked in an interactive session. AFK's own runs use `-p`, where the key is always used.
- Codex reads `CODEX_API_KEY` in `codex exec`, which is how AFK runs a task, and AFK says so beside the variable. A Codex session you open in its own screen is plain `codex`, which its documentation doesn't say reads the variable. AFK still counts the CLI as on the key there, so with `route.allow_metered` off the route card offers no Codex route while the variable is set.

These come from each vendor's documentation as read on 2026-11-29 and have not been checked against a signed-in install. The variables are in the [manifests](../reference/harness-manifests.md) as `auth.api_key_env`, and a manifest of your own can change them: another variable, none at all (`api_key_env = []`), or when a saved sign-in wins.

## Extra usage

Some plans let their CLI keep going once the plan's windows run out: Codex's credits, Claude's extra usage, a Grok prepaid balance. That usage is billed beyond the plan, so AFK counts it as pay-per-token. AFK knows of it only when the plan's CLI reports it (Codex's account report, Claude Code's `get_usage`, or the [vendor usage lookup](#the-vendor-usage-lookup)), and shows it beside the plan as `extra usage`. On a company seat with no 5-hour or weekly window, the monthly cap is not extra usage: it is the plan's own limit. On a seat that has those windows, the cap is extra usage like on any other plan (see [business, team and enterprise plans](#business-team-and-enterprise-plans)).

- **While `route.allow_metered` is off** (the default), a spent plan is not used, extra usage or not. When that leaves no route, the message says the extra usage is there and how to allow it.
- **With `route.allow_metered` on**, a plan spent by a reading of its own usage, whose extra usage is on and not known to be used up, is a last resort. AFK picks it only when no other route is left, any plan, free, local or pay-per-token one included. The route card shows it as `pay-per-token` with `plan spent, extra usage`, and the run says so before it starts:

  ```text
  afk: codex's plan is spent, so this run draws on its extra usage, billed beyond the plan (credits 56656.97)
  ```

- Extra usage that is off, a balance of 0 or a cap that is used up is not a route. A balance or cap AFK can't read as a number counts as usable, and the CLI's own answer decides.
- A plan a failed run set aside is not drawn on: a run that failed on the plan had the extra usage too. The mark lasts as long as any [failure signal](#failure-signals) does (an hour for a quota failure), or until `afk pools clear` takes it back.
- What you didn't name by hand doesn't draw on extra usage while `route.allow_metered` is off: not `--model` alone, not a served call from `afk serve`, and not a follow-up in a conversation that began on the plan. A pin you type (`--harness` and `--model`) runs there, as any pin does, and says it draws on the extra usage first. A follow-up after the plan refills is back on the plan, and the note goes away.
- [Rules](routing.md#route-rules) see such a route as `metered`, not `plan`, a pin included. The rule tally in `afk rules` may count a last-resort route a rule removed even when another route ran; that is known and harmless.
- AFK never spends extra usage on a plan that still has room by routing there. A run on a plan close to its limit can still cross into its extra usage, as it would in the CLI itself; that is the plan's setting, made in the vendor's account page.
- `afk pools` and the Usage tab say, beside a spent plan's extra usage, that it is used only as a last resort with `route.allow_metered` on.

## Pool states

| State | Reported use | Effect on routing |
|---|---|---|
| `available` | under 75%, or unknown | normal |
| `warning` | 75–90% | −15 on low and medium-risk work, so other plans take it |
| `exhausted` | 90% or more, or set aside by a failed run | not used, except a plan whose [extra usage](#extra-usage) is left, as a last resort with `route.allow_metered` on |
| `auth_required` | a sign-in failure was recorded | not used; AFK prints the sign-in command |
| `offline` | the gateway is down, OpenCode isn't installed, or the plan's CLI isn't signed in | not used |

## Failure signals

When a CLI fails in a way that says something about its pool, the failure is recorded in `~/.config/afk/pool-signals.json` (beside your config file when `AFK_CONFIG` names one) and the pool is set aside for a while:

| Failure | Set aside for |
|---|---|
| sign-in (401, revoked or expired token, not logged in) | 24 hours, or until you sign in again |
| quota or rate limit (429, usage limit, out of credits) | 1 hour |
| anything else | 15 minutes |

Only error text is read: the CLI's error document, its stderr, and stdout that isn't JSON. An answer the model gave is never read for failure words, so an answer about HTTP 429 doesn't set a pool aside. Status codes count only as status codes: on their own, after `HTTP`, `status`, `code`, `error` or `api`, or with their reason phrase (`429 Too Many Requests`). A line number such as `line 1401` or `main.go:429` doesn't count. An overloaded provider (529) moves the run to another route, and sets the pool aside only for the 15-minute transient time.

A pool set aside this way has `set_aside` (and `set_aside_until`, when the mark ends by itself) in `afk pools --json`. The Usage tab shows it under the plan as "set aside after a run failed with …, for another 42m", not as a usage figure. If a mark is wrong, or you've just signed in again, press `c` on the Usage tab, or run `afk pools clear <pool>` (or `afk pools clear` for all).

A model that a provider refuses ("not found", "no access") is set aside on its own for an hour, without affecting the rest of its pool.

Signals are written by one-shot runs (`afk -p`) today, under a short lock so runs that fail at the same time don't lose each other's marks. A truncated or hand-edited signals file is ignored rather than breaking routing.

## Seeing it

`afk pools` lists every pool with its state and, when its CLI reported one, how much is left and how that was found; otherwise `usage unknown`, `not signed in` or `set aside by a failed run`. Under a measured pool with a 5-hour or weekly window it shows where the window is heading at the rate so far, projected from when the reading was taken (in the first 10% of a window it says it is too early), for example `weekly window resets in 9h with ~58% unused at this rate` or `5h window runs out 16:40 at this rate, before it resets in 3h`, and, with [plan pacing](routing.md#plan-pacing) on, how much that moves routing. When the reading is old enough that the projected time has passed, the line names no time (`5h window was heading to run out before it resets in 2h (by a reading too old to say when)`), and routing goes on leaning away from the plan. `afk pools --json` prints the [pools document](../reference/json.md#pools-afk-router-pools5), with `pacing` per pool.

`afk --explain` shows each route's pool, its state and its headroom when reported (`usage unknown` otherwise); `--explain --json` has every figure, with the source in `pool_quota_source`. The receipt shows the pool before and after a session only when both are reported readings.

In the TUI, the status line under the input shows each route's logo with `NN% left` or `usage unknown`, and the Usage tab lists each plan's 5-hour and weekly figures the same way.

## Limits on some models alone

A plan can cap some of its models on top of its own windows. Claude's plans that include Fable have a weekly Fable limit: Fable can be spent while the plan's own week still has room. AFK reads these limits only from what is reported, per plan, and never assumes one from a plan's name:

| CLI | What it reports | Where AFK reads it |
|---|---|---|
| Claude Code | the weekly Fable limit, and the Opus, Sonnet and Haiku limits on plans that have them | the [vendor usage lookup](#the-vendor-usage-lookup): `limits` entries of kind `weekly_scoped` with the model's name, and `seven_day_<model>` keys that aren't null; also the same keys in a run's rate-limit event. Keys that are code names (`seven_day_omelette`) name no model and aren't read as one |
| Codex | none today: a Pro plan has one limit (`codex`), and no model, Astra included, has a quota of its own | `rateLimitsByLimitId` in `account/rateLimits/read`; any limit besides `codex` would show under its name |
| others | none | |

Such a limit never stands for the whole plan: the pool's figure stays the plan's own week and 5-hour window, and a run refused for one model's limit marks that model's limit full, not the plan. It shows under the plan on the Usage tab, in `afk pools` (`Fable's own weekly limit 100% used, so AFK doesn't route to Fable for now`) and as `model_limits` in `afk pools --json`. A limit holds until a newer reading names it again or its window resets, whichever reading gave the plan's figure. Routing keeps off Claude's Fable, Opus or Sonnet while that model's own limit is 90% or more used, and takes it back once the limit resets; other models on the same plan route as usual. A per-model limit on another CLI is shown but not routed on, since AFK's catalog doesn't tie it to a model.

Codex also reports free full resets of its limits that the account was granted. AFK shows how many there are beside the plan (`2 free limit resets to use in the CLI`). It never spends one: that is done in Codex.

## In your status bar

`afk pools --line` prints every plan on one line, for tmux, Starship, Waybar or anything else that can run a command:

```console
$ afk pools --line
claude 38% left ! · codex 71% left ↻4h · grok ? · agy 55% left
```

Each installed CLI with a plan of its own is listed, in the order `claude`, `codex`, `grok`, `agy`.

| You see | It means |
|---|---|
| `38% left` | what the plan's CLI reported for its fullest window. When that window has reset since the figure was read, the fuller of the 5-hour and weekly figures from the same reading that are still in their windows is shown in its place (`stand_in` in the JSON), until the CLI reports again |
| `!` | at the rate so far, the window runs out before it resets |
| `↻4h` | the window resets in 4 hours. Shown when the reset is within `alerts.unused_within` (6 hours unless you change it) and the window is in its last quarter, so a 5-hour window shows it in its last 75 minutes. A window the CLI didn't name never shows it, because AFK doesn't know how long it is |
| `(3h ago)` | the CLI reported the figure three hours ago. Shown once a figure is 15 minutes old, so an old figure is never taken for the plan's state now |
| `?` | no CLI has reported a figure for this plan. AFK shows that instead of a guess |
| `signed out` | the CLI is installed but not signed in |
| `set aside` | a run failed on this plan and routing is leaving it alone for now, see [failure signals](#failure-signals) |

`afk pools --waybar` prints the same line as the JSON a Waybar custom module reads:

| Field | Value |
|---|---|
| `text` | the line above |
| `tooltip` | the full `afk pools` report |
| `class` | `critical` when a plan is spent, is set aside after a run failed with a rate-limit or quota error, or is past your highest `alerts.at` share, `warning` when one is past a lower share or heading to run out early, `ok` otherwise, `unknown` when no plan has a figure |
| `percentage` | the share left on the plan with the least left. Absent when no plan has a figure |

Both read the figures AFK already has. Each CLI's report and its answer about being signed in are reused for five minutes, so calling this every minute starts a CLI at most once in five. With [`discovery.auto`](../reference/configuration.md#discovery) off the only thing it starts is each CLI's `--version`, once in five minutes, to see that the CLI still runs. A CLI that gave no answer is asked again the next time. Codex's answer to which kind of sign-in it uses is kept the same way, also when it says it is signed out. A `codex` that couldn't be started, was stopped before it finished, or printed something AFK doesn't recognise gave no answer. `afk pools check` works the same way. No prompt is sent to read usage.

The five minutes for the sign-in answer are for these commands, which are made to be run over and over. Everything else in AFK asks each CLI whether it is signed in when it starts, so signing in shows at once. A status command that answers with its exit code and fails for some other reason reads as signed out. For a CLI whose answer is read from its output, only the known words or field count, and a "signed in" needs the command to have succeeded too. With `discovery.auto` off nothing asks until the next scan, so that answer stays until then too, with one exception: Claude Code and Codex are asked again when their login file changes or another config directory is in use (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`). AFK looks at that file's size and time and never opens it. A sign-in that leaves no file AFK can see, such as Claude Code's on macOS, shows after `afk harness scan`.

Waybar, in `~/.config/waybar/config.jsonc`:

```jsonc
"custom/afk": {
  "exec": "afk pools --waybar",
  "return-type": "json",
  "interval": 60,
  "on-click": "alacritty -e afk status"
}
```

Style it by class in `style.css`, for example `#custom-afk.warning { color: #e5c07b; }` and `#custom-afk.critical { color: #e06c75; }`.

tmux, in `~/.tmux.conf`:

```tmux
set -g status-interval 60
set -g status-right "#(afk pools --line)"
```

Starship, in `~/.config/starship.toml`. A prompt is drawn often, so this is best kept for a prompt you don't mind waiting a moment for when the five minutes are up:

```toml
[custom.afk]
command = "afk pools --line"
when = true
```

## Limit alerts

AFK tells you about a plan's limits before you run into them. There are four kinds of alert, and each is raised once per window:

| Alert | Raised when | Setting |
|---|---|---|
| `claude: 82% of the weekly window used, resets in 2d 3h` | a window crosses a share you set | `alerts.at` (default `[80, 95]`) |
| `claude: weekly window runs out Thu 14:00 at this rate, before it resets in 2d` | a window is heading to run out before its reset | `alerts.pace` (default on) |
| `codex: weekly window resets in 5h with ~40% unused at this rate` | a window is about to reset with a lot left to spend | `alerts.unused` (default 25) and `alerts.unused_within` (default `6h`), and only in the last quarter of the window |
| `claude: a run failed with a rate-limit or quota error; set aside for 58m` | a run on the plan has just failed with an error that reads as a rate limit or a spent quota (an HTTP 429 counts), and routing is leaving the plan alone. AFK can't tell from the error which of the two it was, so it doesn't say | on with `alerts.at`, whatever its shares; `off` turns it off too |

When a window is past several of your shares only the highest is raised, and a higher share crossed later in the same window is raised then. Both a plan's 5-hour and weekly figures are watched, each under its own name and with its own reset. A plan split into groups of models (Antigravity) has a window per group, and the alert is for the fullest: each group's window is raised once, however often the fullest changes from one group to another. Two groups whose windows reset within a quarter of an hour of each other are told as one window: a CLI reports a reset a little differently each time it is asked, and AFK can't tell the two apart from that. For the same reason an alert can, rarely, be raised a second time in a window's last minutes, when the CLI has just said the reset is past and then says it is still ahead.

An alert is only ever raised from a figure the plan's own CLI reported. A plan showing `usage unknown` raises nothing, and the two "at this rate" alerts come from the same projection `afk pools` prints, which exists only for a measured window that is at least 10% through. Nothing is worked out that the CLI didn't say:

- A figure is put on the 5-hour or the weekly window only when the CLI named that window. Otherwise the alert says `of the plan's limit`, and nothing is projected for it.
- A figure for a window that has reset since it was read raises nothing. When the CLI gave no reset time, a 5-hour figure read more than five hours ago and a weekly figure read more than a week ago count as that, and an alert for such a figure is held back for the same span from when the figure was read. A figure read inside that span is taken to be the same window's and isn't told again at the same share; a figure read after it is a later window's. A figure with no reset time that was read before the window on record began (for a record with no reset time, before the figure its span began with) is about a window that is over, and raises nothing.
- An alert from a figure the CLI reported a while ago ends with its age, such as `(read 3h ago)`. A projection whose run-out time has already passed is dropped.

Where alerts show:

- **In AFK.** A line under the composer (or under the route card), marked `▲`, the first time AFK sees the alert, on as many rows as it needs. It stays until you send the next prompt. It counts as shown once it has been on screen for a quarter of a second: a run with `--yes`, which draws neither, leaves it for the next time, and so does a key that covers it (`?`, say) or a prompt sent before then. A window too short for every alert shows as many as it has rows for, with a row that says how many are left. Those stay new until a taller window shows them.
- **On your desktop**, with `alerts.desktop` on: `notify-send` on Linux, `osascript` on macOS. AFK sends them whenever it reads usage, which includes every `afk pools --line` and `--waybar` call, so a status bar is all the scheduling they need. Where neither program exists AFK says so once on stderr, once in AFK, and keeps the other two. When the program is there and fails (under cron or ssh it has no session to show anything in), AFK says that once on stderr and once in AFK itself, since nobody reads a status bar's stderr; the alert is not sent again, and still shows in the other two.
- **To a hook** of yours: a [`limit.alert` hook](hooks.md) gets each alert once, as JSON on its stdin, with `{text}` for the alert's line.
- **From `afk pools check`**, which prints the alerts that are new since its last run, one per line, and nothing when there are none. Run it from a timer and send its lines wherever you like, for example to your phone. `--json` prints `new` and `active`, see [the JSON formats](../reference/json.md#limit-alerts).

Each of these keeps its own record of what it has shown, so a status bar sending desktop notifications never uses up the line you would have seen in AFK. The record is `~/.local/state/afk/alerts.json`; deleting it makes every current alert new again.

Change the settings on the Config tab (the Alerts group) or with `afk config set`:

```sh
afk config set alerts.at 70,90       # or: off
afk config set alerts.desktop true
```

They are described in [the configuration reference](../reference/configuration.md#alerts). Only your own `config.toml` sets them; a project can't.

## Privacy

Sign-in checks never open a credential file: they look only at whether login files exist, their size and when they changed. The only thing that reads a login is the vendor usage lookup, for a CLI you turned it on for. See [security and privacy](../security.md).
