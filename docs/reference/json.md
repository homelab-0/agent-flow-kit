# JSON formats

Every machine-readable output carries a `schema` field with a name and a version. A change that could break a reader gets a new version.

| Schema | Written by |
|---|---|
| `afk-bench-eval/1` | `afk bench eval --json` includes `suite`, `model` and `cost`. A preview adds `preview: true`, `target`, `questions` and planned `requests`. A completed `--run` adds `at`, total `passed` and `results` with `name`, `passed` and `ms` per question. |
| `afk-bench-models/1` | `afk bench models --json` returns the task, filtered `coverage` totals, `personal` and a models array. With `--personal`, `personal_score` includes any learned adjustment and `score` retains its original value. Optional `trial` contains the latest complete local report. `evidence_type` distinguishes a single board, blend, inference and other bases. Each row identifies the harness, inventory source, redacted local endpoint when applicable, cost, score (null when unrated), basis, measured task classes and any available price or benchmark evidence. |
| `afk-bench-mine/1` | `afk bench mine --json` includes per-route counts, signals and combined adjustment. Optional `project_runs` lists the rated turns used for this checkout, newest first. The `project` signal shows points before the combined cap. Each optional `areas` entry gives a fixed area name, rated task counts, independent check counts, contributing `runs` and incremental `points` after caps for a matching prompt. |
| `afk-route-explain/2` | `afk --explain --json` includes optional `project_rating` on a route with enough checkout ratings when a learning signal moves its score. It gives `tasks`, `solved`, `partly` and net `points` after the combined cap. Optional `project_rating.area` gives the matching subset and the points already included in `project_rating.points`. `task_area` identifies the area when a route carries area evidence or a comparison. Optional `project_pick` names the eligible leader without area ratings when that changes the winner, otherwise the leader without checkout weighting when that changes the winner. |
| `afk-launch-plan/1` | `afk --launch-plan` |
| `afk-harnesses/3` | `afk harness --json` |
| `afk-harness-scan/1` | `afk harness scan --json` |
| `afk-harness-files/1` | `afk harness files --json` ([below](#harness-files-afk-harness-files1)) |
| `afk-adopt/1` | `afk harness adopt --json` ([below](#adopt-afk-adopt1)) |
| `afk-router-pools/5` | pool usage (used by the receipt) |
| `afk-run/1` | run records |
| `afk-flight/1` | [Flight Recorder](../guides/autopilot.md#flight-recorder) via `afk runs flight <run> --json` returns `task_id` and ordered `steps` through the selected run. A checkpoint on disk adds `checkpoint_available: true`. A resumed turn has `via` set to `resume`. Steps have task turn fields, timing, optional file counts and reported context. Consecutive Autopilot attempts include `comparison` (previous or unavailable) and optional `overlap` (only_a, same, different, only_b) from prior to selected. Autopilot adds `budget` (max_starts, starts, unused) and `replay` rows (policy, observed_starts, result). An unknown replay result needs unobserved evidence. No prompts, note paths, command output or raw diffs. |
| `afk-autopilot/1` | [Autopilot](../guides/autopilot.md) with `--json` returns `preview`, `max_starts`, actual `starts`, `baseline`, stop `reason`, `attempts` and optional `verified_run`. Each attempt identifies the CLI, model, `action` (start, independent or retry), `launched`, decision `reason` and optional `consensus`, `run`, `verdict` and `evidence_saved`. A preview has no run IDs or verdicts. Saved task turns expose the `decision` including `autopilot.action`, `max_starts` and `launched`. New attempt records may also include `base_exits` and `patch_exits` for recorded checks. |
| `afk-race-inbox/1` | `afk race inbox --json` returns `races`, an array of pending `afk-blind-race/1` ballots. |
| `afk-race-compare/1` | `afk race compare <race> --json` returns `race` and `paths` with counts `only_a`, `same`, `different` and `only_b`. [Comparison rules](../guides/race.md#race-inbox). |
| `afk-consensus-preview/1` | `afk race --consensus --preview --check cmd --json prompt` returns `still-failing` and `regressed` decisions. Each has `basis` (`adaptive`, `preferred`, `skip` or `no-challenger`), `trials` and `rescues` for the selected challenger, and the number `excluded`. A skip totals trials across excluded challengers. A live decision appears as optional `consensus` on solo results and blind ballots. [Decision rules](../guides/race.md#consensus-routing). |
| `afk-adaptive-run/1` | [Adaptive races](../guides/race.md#adaptive-races) with no challenger launched return `run`, `launched`, CLI success `ok`, file count `files`, `verdict`, `evidence_saved` and `reason` (`passed`, `approval-required`, `declined`, `no-challenger`, `consensus-skip`, `agent-failed`, `unverified`, `changed`, `unavailable`, `not-started` or `interrupted`). Two launches return `afk-blind-race/1`. |
| `afk-blind-race/1` | `afk race --blind --json` and `afk race review <race> --json` return a `race` ID and two `sides` with `side`, `ok`, file count `files`, `verdict` and `evidence_saved`. |
| `afk-recovery/1` | `afk runs recover <run> --harness CLI --json` returns `source`, `base`, `patch_sha256`, file count `files`, `harness`, permission ceiling `mode` and `status` (`preview` or `queued`). A queued receipt adds the new `run`. Its saved run record includes `task_id`, `previous_run` and `recovery_patch_sha256`. |
| `afk-event/1` | each line of a run's events file, and `afk runs events --json` ([below](#run-events-afk-event1)) |
| `afk-benchmark-catalog/3` | the [benchmark catalog](benchmark-catalog.md) |
| `afk-benchmark-sync/3` | `afk bench sync --json` |
| `afk-instructions/1`, `afk-instructions-sync/1` | `afk instructions --json`, `afk instructions sync --json` ([below](#instructions-afk-instructions1)) |
| `afk-skills/1`, `afk-skills-sync/1` | `afk skills status --json`, `afk skills sync --json` |
| `afk-mcp/1`, `afk-mcp-sync/1`, `afk-mcp-test/1` | `afk mcp status --json`, `afk mcp sync --json`, `afk mcp test --json` |
| `afk-mcp-found/1`, `afk-mcp-import/1` | `afk mcp import --json`: the servers it found (`found`), or with `--all` or names the ones it added (`imported`) |
| `afk-keys-list/1` | `afk keys --json`; each key's `mode` is `answer`, `read-only`, `edits`, `auto` or `yolo`, or `inference` for an agent key, which never starts a CLI |
| `afk-serve-status/1` | `afk serve status --json` |
| `afk-machine/1` | `afk local hw --json` ([below](#this-machine-afk-machine1)) |
| `afk-gpu-now/1` | `afk local gpu --json` ([below](#gpus-now-afk-gpu-now1)) |
| `afk-local-models/2` | `afk local models --json` ([below](#local-models-afk-local-models2)) |
| `afk-local-sources/1` | `afk local sources --json` ([below](#local-sources-afk-local-sources1)) |
| `afk-local-search/1` | `afk local search --json` ([below](#local-search-afk-local-search1)) |
| `afk-local-catalog/2` | `afk local catalog --json` ([CLI](cli.md#afk-local)) |
| `afk-local-engines/1` | `afk local engines --json` ([below](#local-engines-afk-local-engines1)) |
| `afk-local-idle/1` | `afk local idle --json` ([below](#local-idle-afk-local-idle1)) |
| `afk-local-pulled/1` | `afk local pulled --json` ([below](#local-pulls-afk-local-pulled1)) |
| `afk-local-bench/1` | `afk local bench --json` ([below](#local-bench-afk-local-bench1)) |

The one exception is `afk -p --json`, whose one line keeps the shape it has always had, without a `schema` field; see [below](#one-shot-answer-afk--p---json).

Fields AFK can't know are `null`, never zero, unless a section below says otherwise (as `afk local pulled --json` does for an unreported context).

## Explain (`afk-route-explain/2`)

```json
{
  "schema": "afk-route-explain/2",
  "task": "coding",
  "task_guessed": true,
  "prefer": "balanced",
  "choice": { "...": "a route" },
  "by_harness": [ { "...": "the best route on each installed CLI, highest score first" } ],
  "rules": [
    { "name": "security work goes to Claude", "source": "config", "task": ["security"], "use": ["claude"], "applies": false, "removed": 0 }
  ]
}
```

`instructions` says whether the project's [instructions](../guides/instructions.md) reach each installed CLI: `source` (`AGENTS.md` when the project has one), `warn` (the `instructions.warn` setting) and `harnesses`, each with `harness`, `state`, `reads`, `note`, and for a CLI that would start without them a `fix` (`sync`, `link` or `adopt`), the `file` it is about, `adopt` (how making that file the source would go, as in `afk instructions --json`) and the `warning` AFK shows.

`rules` lists every [route rule](../guides/routing.md#route-rules) in effect here, yours (`source: "config"`) and then the project's (`"project"`): its `name`, its conditions (`task`, `repo`) and effects (`use`, `never`), whether it `applies` to this task, and how many routes that were otherwise usable it `removed`. `unsure` is how many of those went because AFK couldn't tell which sign-in they run on (absent when none), and `note` says when the rule applies only because the lookup of its `repo` pattern was cut short. The key is absent when there are no rules.

Version 2 drops the routes' `role` and `memory_mode` fields that version 1 had. Version 1 is no longer read or written.

It also has `mode` (the [permission mode](../guides/permissions.md) asked for), `mode_source` (`flag`, `permissions.task.<kind>`, `permissions.default`, `project` or `default`) and `mode_by_harness`: for each installed CLI, the `mode` it runs that as and a `note` when it is stricter (an empty `mode` means the CLI can't run it at all). When the prompt names a server from `mcp.toml`, `mcp_note` says which CLIs have it (or that none does), and `by_harness` leaves out the CLIs that don't, as [routing](../guides/routing.md#a-prompt-that-names-an-mcp-server) explains.

With `--harness` and `--model` together, `choice` is a pinned route (`harness`, `model`, `effort`, `entitlement_pool: null`, `reason`, `pinned: true`) and `by_harness` is empty. On a CLI that [runs on an API key](../guides/pools.md#a-cli-on-an-api-key) the pinned route says so: `entitlement_pool` and `cost_class` are `api-metered`, `pool_quota_source` is `api_key`, and `pool_usage_note` names how AFK knows.

## Route

| Field | Meaning |
|---|---|
| `harness`, `model`, `canonical_model`, `model_family` | the CLI, the model as that CLI names it, and its vendor-neutral name and family |
| `candidate_id` | the catalog entry |
| `launch_class` | how it is launched, for example `claude-native` or `claude-gateway` |
| `effort`, `base_effort`, `effort_escalated`, `effort_reason`, `supported_efforts` | the effort chosen, before any escalation, why, and what the CLI accepts |
| `task_class`, `stage`, `risk`, `round` | what the task was scored as |
| `cost_class`, `is_free` | `subscription`, `free` or `api-metered` |
| `entitlement_pool`, `pool_state`, `pool_used_pct`, `pool_headroom_pct` | the [pool](../guides/pools.md) and its state when routed. The two figures are `null` or absent unless the plan's CLI reported them |
| `pool_quota_source` | where the pool figures came from: `codex_rate_limits` or `claude_rate_limit_event` (reported by the CLI; the only sources with figures), `runtime_signal:<kind>`, `gateway_probe`, `unauthenticated`, `api_key` (the CLI runs on an API key, so no plan is drawn on) or `unknown` |
| `extra_usage` | `true` when the plan is spent and the route draws on its [extra usage](../guides/pools.md#extra-usage), billed beyond the plan; `cost_class` is then `api-metered` and `pool_usage_note` says so with the balance or cap the CLI reported. Absent otherwise |
| `benchmark_name`, `benchmark_score`, `benchmark_basis`, `benchmark_live`, `benchmark_synced_at` | the score used and where it came from (`measured`, `inferred`, `capped`, `estimate`, `stale`, or `unrated` for a model the CLI listed that the catalog has no score for: it ranks at a default, which is a place in the order and not a measurement, so `benchmark_score` and `effective_score` are `null` for it) |
| `effective_score` | the score after adjustments; routes are ranked by it |
| `outcome_runs`, `outcome_adjustment` | when a signal from [your runs](../guides/routing.md#your-runs) counts for this route: how many runs gave one, and the points all of them added or took away (absent otherwise). `score_parts` has each signal on its own |
| `pacing`, `pacing_adjustment` | where the route's measured plan window is heading (below), and the points [plan pacing](../guides/routing.md#plan-pacing) moved the score (absent when pacing is off or moved nothing) |
| `window_tokens` | the model's context window |
| `router_source` | `afk-benchmarks`, `afk-benchmarks+gateway` for a gateway model (`afk-benchmarks+litellm` in older versions), or `afk-benchmarks+local` |
| `gateway_url` | the gateway, for a gateway route. `litellm_base_url`, its older name, carries the same value until the release after next |
| `auth_alerts` | pools waiting for a sign-in, with the command to run |
| `gateway_name`, `gateway_kind`, `engine`, `engine_host` | for a gateway route: the gateway as config names it, its `kind`, and the `engine` and `host` labels from its config |
| `engine_url`, `engine_gpu`, `engine_state` | for a [local model](../guides/local-models.md): the engine's address, this machine's GPU, and `idle` or `loaded` when the engine says |
| `local_passed_over`, `local_busy` | why local models were passed over for this route (other programs keeping the GPU busy, a cold model that may not fit in the memory they leave; only models that would have ranked above it), and, on a local route picked because nothing else could take the work, why it was a last choice (the GPU busy with other programs, or the model may not fit in the memory they leave, which can be said with the GPU idle or its use unknown); both absent otherwise ([when other programs use the GPU](../guides/local-models.md#when-other-programs-use-the-gpu)) |
| `model_state`, `load_seconds`, `load_timed` | for a local model: `warm` (in memory now) or `cold` (its engine loads it first), absent when the engine doesn't say ([warm and cold models](../guides/local-models.md#warm-and-cold-models)); how long it took to load here, the median of AFK's latest timings, and how many timings that is; both absent when AFK never timed a load of it |
| `pool_usage_note` | why the pool has no usage figure, when its CLI reports none |
| `score_parts` | the points added to `benchmark_score` to make `effective_score`, each with its `label` and `points`, in the order applied |
| `benchmark_parts` | the leaderboards a [blended](benchmark-catalog.md#blending-several-sources) score came from: `source`, `name`, `label`, `score`, `weight`, and `carried` for a score kept while its board was unreachable |
| `pinned` | `true` for a route you pinned with `--harness` and `--model` |
| `metered_by_you` | `true` for a pay-per-token gateway model you typed yourself (`--model`, `/model`). A conversation on it carries on there with `route.allow_metered` off; any other gateway conversation whose model turned pay-per-token stops. Absent otherwise |
| `rules` | the [route rules](../guides/routing.md#route-rules) that applied when this route was chosen, each with `name`, `source`, `use`, `never`, `removed` and, when some were removed for want of knowing their sign-in, `unsure` (absent when none did) |
| `reason` | one line explaining the pick |
| `cross_family_review` | for a review, whether the reviewer is from a different model family than the work it reviews |
| `specialist_domain` | set for a specialist model, for example `security` |

When nothing qualifies there is no route document: afk exits with code 4 and says why on stderr (see [when nothing qualifies](../guides/routing.md#when-nothing-qualifies)).

## Launch plan (`afk-launch-plan/1`)

```json
{
  "schema": "afk-launch-plan/1",
  "ok": true,
  "argv": ["/usr/local/bin/claude", "--model", "sonnet", "--effort", "medium", "--", "fix it"],
  "env_set": {},
  "env_from": {},
  "env_unset": [],
  "cwd": "/home/me/project",
  "answer": null
}
```

| Field | Meaning |
|---|---|
| `argv` | the command, with the CLI's absolute path |
| `env_set` | variables to set |
| `env_from` | variables to copy at launch: target name → source variable name. Values are never in the plan |
| `env_ref` | variables to read at launch from a secret reference: target name → `afk:`, `file:`, `cmd:`, `op://` or `keychain:` reference (a gateway key kept outside the environment, or an MCP server's token as `AFK_MCP_<NAME>_TOKEN`). Only present when used; values are never in the plan. Each target is also in `env_unset`, so a consumer that ignores `env_ref` launches without a key rather than with one from its own environment |
| `env_unset` | variables to remove: on any launch, the gateway key variables that are set (`AFK_GATEWAY_KEY`, the one `AFK_GATEWAY_KEY_ENV` names, each gateway's and benchmark source's `key = "env:NAME"`, unless an MCP server AFK synced into that CLI reads the same variable); on a gateway launch, the Claude and Anthropic variables too |
| `cwd` | where to start it |
| `mode`, `mode_note` | the permission mode the CLI runs in, and why when it is stricter than the one asked for |
| `config_note` | for a one-shot run (or one without a terminal) outside a trusted repository: what happens to the settings that directory carries |
| `instructions_note` | set when the CLI would start without the [project's instructions](../guides/instructions.md), with what fixes it; absent otherwise and when `instructions.warn` is off. `afk -p` prints it on stderr before the CLI starts |
| `answer` | print mode only: `{"format":"json","file":null}` (the answer is on stdout) or, for Codex, `{"format":"text-file","file":"<path>"}` |

A refused plan is `{"schema":"afk-launch-plan/1","ok":false,"error":"<reason>"}`. See [scripting](../guides/scripting.md#applying-a-plan) for how to apply one.

## Harnesses (`afk-harnesses/3`)

```json
{ "schema": "afk-harnesses/3", "os": "linux", "checked_at": "2026-11-26T08:35:58Z", "harnesses": [ ... ] }
```

Each entry: `name`, `display`, `vendor`, `installed`, `healthy`, `problem`, `binary`, `resolved_path`, `version`, `install_method`, `package`, `update_command` (a list of words, never a shell string), `auth` (`authenticated`, `signed_out`, `unknown`, `not_installed`), `auth_note`, `auth_checked` (how `auth` was found: `status_command`, the CLI's own status command, `login_file`, a login file on disk, or `env_variable`, a variable the CLI takes a token or key from is set; neither says whether it still works), `auth_via` (the other program whose login the CLI is using, as that program's status command reported it: `gh` for Copilot on the GitHub CLI's login), `auth_expired` (true when a login is saved on disk but the CLI's own check says it isn't signed in: it has run out or was revoked; `auth` is then `signed_out`), `login`, `api_key` (only in `afk harness --json`, for a CLI whose runs an API key pays for: how AFK knows, such as `ANTHROPIC_API_KEY is set`; never the key), `efforts` (always a list), `effort_flag`. Without `--all`, only installed CLIs are listed.

## Harness files (`afk-harness-files/1`)

`afk harness files --json`. Each installed CLI's own files, under `harnesses`; `unsupported` lists the installed CLIs whose module names none.

| Field | Meaning |
|---|---|
| `harness`, `display` | the CLI |
| `items` | its files: `kind` (`instructions`, `agent`, `persona`, `settings`), `name` (an agent's name, else the kind), `path`, `exists`, `bytes`, `lines`, `model` and `description` (an agent's front matter, as written), `managed` (AFK wrote or adopted it), `changed` (it differs from what AFK last noted) |
| `settings_file`, `settings_format` | the settings file and `json` or `toml` |
| `settings` | the declared settings: `name`, `key`, `kind`, `values`, `loosens`, `note`, and `value` and `set` from the file |
| `other` | the names of the settings file's other top-level keys. Never their values |
| `checked` | what the module's paths were checked against |
| `problems` | files AFK couldn't read |

## Harness extensions (`afk-harness-extensions/1`)

`afk harness extensions --json`. Each installed CLI's extensions, under `harnesses`; `repo` is the repository whose own ones are listed, and `unsupported` the installed CLIs whose module declares none.

| Field | Meaning |
|---|---|
| `harness`, `display` | the CLI |
| `items` | its extensions: `kind` (`hook`, `plugin`, `command`, `output-style`, `status-line`, `extension`), `format` (how the module keeps it), `scope` (`user`, `project`, or a plugin's own scope such as `local`), `name`, `on`, `switch` (`command`, `move`, or empty when AFK only lists it), `run` (what a hook or status line runs, as written), `path`, `version` (a plugin's), `off_since` (when AFK took it out) |
| `kinds` | the module's declared kinds, as in its [manifest](harness-manifests.md#extensions) |
| `problems` | what AFK couldn't read, such as a plugin list command that failed |

## Insights (`afk-insights/1`)

`afk insights --json`.

| Field | Meaning |
|---|---|
| `repo`, `days` | the project and the number of days of runs looked at |
| `findings` | each place a practice isn't followed: `practice` (its id), `title`, `harness` (when it is about one CLI), `what`, `evidence` (files and figures), `fix`, `why`, `source`, `checked` |
| `usage` | per kind of task, CLI and model: `task`, `harness`, `model`, `runs`, `token_runs` (runs whose CLI reported tokens), `avg_input_tokens` and `avg_output_tokens` (null when none did), `rated`, `solved`, `follow_ups` |
| `practices` | the practices checked: `id`, `check`, `title`, `why`, `fix`, `params` (AFK's budgets), `source`, `checked` |
| `problems` | what AFK couldn't read |
| `saw_clis` | whether AFK found any installed CLI to check; with `false` and no findings, nothing was checked |

## Safety (`afk-safety/1`)

`afk safety --json`: the [account safety report](../guides/safety.md).

| Field | Meaning |
|---|---|
| `days`, `from`, `to` | the number of days of runs looked at, and the period |
| `thresholds` | AFK's own lines between `fine` and `worth a look`: `at_once` (sessions at once), `hours` (hours with traffic, of one day or in a row), `unattended_day` (unattended runs in one day). A figure over one reads `worth a look` |
| `plans` | per plan: `pool`, `cli`, `display`, `vendor`, `policy` (the vendor's own policy page) and `policy_checked` (the day the link was last opened, `""` when it wasn't), `runs` (the runs the lines rest on), `incomplete` (true when AFK couldn't read every run record that may be this plan's, so `runs` and the counts may be short) and `lines` |
| `plans[].lines` | `id` (`at-once`, `hours`, `unattended`, `keys`, `address`, or `runs` alone for a plan with no runs), `title`, `verdict` (`fine`, `worth a look` or `nothing to go on`), `what` (the figure, in words) and `evidence` (what it rests on) |
| `unseen` | what the report can't see, such as one-shot runs, anything started in a CLI outside AFK, and a proxy in front of `afk serve` |
| `problems` | what AFK couldn't read: its settings, its keys, `afk serve`'s state file, the run records, one of them or its start time |

## Assist (`afk-assist/1`)

`afk assist --json`: the [assist model](../guides/assist.md)'s slots.

| Field | Meaning |
|---|---|
| `slots` | `slot` (`fast` or `reasoning`), `source` (`off`, `local`, `gateway:<name>`, `plan:<cli>`), `model`, `where` (where its text goes), `cost` (`free` or `metered`, gateway slots only), `problem` (why it can't be used as set) |
| `allow_metered`, `monthly_tokens` | the metered switch and cap |
| `metered_tokens` | the tokens metered gateways reported for assist this calendar month |
| `unreported` | metered calls this month that came back without their usage, or one in progress (metered assist then stops for the month) |
| `meter_unreadable` | true when AFK can't read its count file; metered assist is off until that file is fixed or deleted |

## Assist shorten (`afk-assist-shorten/1`)

`afk assist shorten <file> --json`: the proposal, and with `-y` whether it was written.

| Field | Meaning |
|---|---|
| `path` | the file |
| `by` | the model that proposed it and where it ran |
| `before`, `after` | `bytes` and `lines`, counted by AFK |
| `diff` | the changed lines (`- ` and `+ `) with two lines around each |
| `run` | the AFK run, when a plan answered |
| `tokens` | `input` and `output` as the engine or gateway reported them; null when it reported none |
| `written`, `backup` | whether the file was written, and where the old one is |

## Adopt (`afk-adopt/1`)

`afk harness adopt --json`: what the CLIs have that AFK doesn't manage yet.

| Field | Meaning |
|---|---|
| `mcp` | servers, as in `afk-mcp-found/1`: `name`, `in`, `files`, `server`, `why` (why it can't be taken), `left` (what isn't copied), `differs` |
| `skills` | `name`, `differs`, `why` (why none of it can be taken), and `copies`: `harness`, `path`, `hash`, `why` |
| `files` | the files to note, as the `items` of [harness files](#harness-files-afk-harness-files1) |
| `done` | after a run without `--dry-run`: the `mcp`, `skills` and `files` adopted, what was `skipped` (by choice, or it can't be taken) and what `failed`, each with why |

## Advice (`afk-advice/1`)

`afk advise --json`, the `pick_model` tool of `afk mcp serve`, and `POST /v1/afk/advise` in `afk serve`. Which of one CLI's own models a sub-agent should run on.

| Field | Meaning |
|---|---|
| `cli` | the CLI the sub-agent runs in |
| `task`, `task_guessed`, `prefer` | as in [explain](#explain-afk-route-explain2) |
| `model` | the model as AFK routes it |
| `subagent_model` | the name the CLI's sub-agents take for it (`opus` for Claude Code's Agent tool); the model itself when the CLI has no names of its own |
| `effort` | the effort AFK would run it at |
| `route` | the whole [route](#route), with its score, pool and headroom |
| `ways` | how the CLI is told a sub-agent's model: `tool`, `agent-file`, `config`; `[]` when AFK doesn't know |
| `note`, `checked` | where the name goes, and what that was checked against |
| `alternatives` | the picks for the other preferences when they differ: `prefer`, `model`, `subagent_model`, `effort`, `score`, `reason` |

## Instructions (`afk-instructions/1`)

`afk instructions --json`:

```json
{
  "schema": "afk-instructions/1",
  "root": "/home/you/work/app",
  "source": "AGENTS.md",
  "files": [
    { "path": "AGENTS.md", "by": "you" },
    { "path": "CLAUDE.md", "by": "you" }
  ],
  "harnesses": [
    { "harness": "claude", "state": "shadowed", "reads": ["CLAUDE.md"], "file": "CLAUDE.md", "fix": "link", "adopt": "replace",
      "note": "reads CLAUDE.md, which doesn't include AGENTS.md", "checked": "docs 2026-11-28" },
    { "harness": "codex", "state": "ok", "reads": ["AGENTS.md"], "note": "reads AGENTS.md", "checked": "docs 2026-11-28" }
  ]
}
```

`source` is absent when the project has no `AGENTS.md`. A file's `by` is `you`, `afk`, or `afk, edited` for one of AFK's that was changed since; `includes_source` is set when the file pulls in `AGENTS.md`, `stale` when it is AFK's copy of an older `AGENTS.md`, and `personal` for a personal or override file (`CLAUDE.local.md`, `AGENTS.override.md`), which is never the `file` of a fix. A row's `state` is `ok`, `none`, `missing`, `shadowed`, `stale` or `unknown`; `via` names the file `AGENTS.md` reaches the CLI through when that isn't `AGENTS.md` itself, and `checked` says what the CLI's table was checked against. A row names a `fix` only when that command would run as things are. Beside a `link` or `adopt` fix, `adopt` says how `afk instructions adopt <file>` would go: `adopt` when it runs as it is, `replace` when the project's `AGENTS.md` says something else and the command takes `--replace`. It is absent when adopt would be refused. When no change is open, the row has no `fix` and its `note` ends with the reason.

`afk instructions sync --json` prints `afk-instructions-sync/1`: `root`, `dry_run`, `done` (each file written, with `kind`, `path`, `for` and `note`) and the `harnesses` rows afterwards.

## Pools (`afk-router-pools/5`)

`harnesses` (per CLI: `installed` and, when the CLI reported them, `models` with `models_known`, `default_model`, `plan`, `usage_windows` (`minutes`, `used_pct`, `resets_at`, and `scope` when the window is for one group of models; a cap the vendor names over the whole plan, such as a seat's monthly credit limit, has no `minutes` and instead `label` (its name, such as `Monthly credit limit`), `period` (`monthly`) and, when reported, `amount` (such as `1250 of 5000 credits`)), `model_windows` (the limits on some models alone, in the same shape with `model` naming them, such as Claude's weekly `Fable` limit; never in `usage_windows`), `extra`, `usage_note` and `usage_source` (`vendor` when the figures came from the vendor usage lookup) and `asked_at` (when the CLI reported them, in Unix seconds); plus `gateway` with `online` and `models`, also written as `litellm_gateway`, its older name, until the release after next), `auth_alerts`, `unavailable_models` (models set aside, with reason and time), `api_key` (each CLI that [runs on an API key](../guides/pools.md#a-cli-on-an-api-key), with how AFK knows, such as `ANTHROPIC_API_KEY is set`; never the key), `key_set_aside` (for a CLI whose API key a failed run set aside: a pool-shaped entry named `api-key-<cli>` with `state`, `degraded_reason`, `set_aside` and `set_aside_until`, and no usage figure), `bindings` (for each pool, the CLIs signed in to it; absent when unknown), `local` (the [local engines](../guides/local-models.md) found: `engine`, `url`, `models`, `state` when the engine says `idle` or `loaded`, `loaded` (its chat models in memory now; embedding models aren't listed) with `loaded_read` (`true` when the engine said which, or serves only the model it started with; absent when it didn't say, and `loaded` is then unknown, not empty), `embedding`, its models that make embeddings, and `sizes`, the bytes of each model's weights where the engine says (Ollama), and `wake_need`, for a vLLM server AFK put to sleep, the bytes of GPU memory waking it takes back), `local_gpu`, `local_busy` (what the GPUs were doing besides the local models when `local.busy_gate` is on and an engine answered: `util` with `util_known`, the most any GPU was kept busy by other programs over the read, `why` naming them, `room` with `room_known`, the GPU memory a model may load into beside them, `total`, that GPU's whole memory, and `span_ms`; absent when not read), `local_no_api` (engines found without the Anthropic Messages API, which get no routes), `local_embed` (engines with only embedding models, which [`afk serve`](../guides/serve.md#embeddings) passes embeddings calls to) and `pools`. Each pool: `pool_id`, `provider`, `cost_class`, `plan` (the plan name, only when the CLI reported one with its usage; AFK never guesses which plan you pay for), `state`, `used_pct` and `headroom_pct` (`null` unless the plan's CLI reported them), `quota_source` (`codex_app_server`, `codex_rate_limits`, `claude_rate_limit_event`, `agy_usage_command`, `claude_usage_command` (Claude Code's own usage read), `vendor_usage`, `gateway_probe`, `local_probe`, `runtime_signal:<kind>`, `unauthenticated`, `api_key` or `unknown`), and when known `weekly_used_pct`, `five_hour_used_pct`, `weekly_resets_at` and `five_hour_resets_at` (when each of those two windows resets), `resets_at`, `observed_at` (when the CLI reported the figure) and `window` (`5h` or `weekly`, the window the figure and reset are for; `other` for a length AFK doesn't project; absent when the CLI didn't name it, and AFK doesn't work it out from the figures), `stand_in` (`true` when the fullest window of a kept reading has reset since it was read, and `used_pct`, `window` and `resets_at` are the other window's from the same reading; a limit the CLI didn't name may then be fuller than the figure), `limit_windows` (the kinds of limit the plan's CLI listed in its account report, from `5h`, `weekly` and `other`: a kind left out is a limit the plan doesn't have; absent when there is no full report, and then nothing is known), `degraded_kind`, `degraded_reason`, `set_aside` and `set_aside_until` (a failed run, not a reading, is why the pool isn't used), `extra` (usage beyond the plan's windows as reported: `enabled`, `blocked` (on, but the CLI says the workspace stops its use now), `unlimited`, `balance`, `spent`, `limit`, `currency` for a spending cap, and `free_resets`, the free full limit resets Codex reports), `model_limits` (the limits the plan puts on some models alone, as reported: `model`, `window` (`5h`, `weekly` or `other`) (`null` once the window has reset since the reading), `resets_at`, and `routed_around` (`true` while routing keeps off the plan CLI's model scoped to this limit); these never make up `used_pct`), `usage_note` (why there is no figure, when the CLI reports none), and for a measured pool `pacing`: `window`, `resets_at`, `elapsed_pct`, `unused_at_reset_pct` or `runs_out` with `runs_out_at` (the projection at the rate so far, when there is one: `runs_out` is `true` when the window is heading to run out before its reset, and `runs_out_at` is when, left out once that time has passed for a reading that old) and `adjustment` (the points it gives routes on the pool with pacing on).

## Limit alerts

`afk pools check --json` prints `{"new": [...], "active": [...]}`: `active` is every [limit alert](../guides/pools.md#limit-alerts) that holds now, and `new` the ones not printed by an earlier `afk pools check`. Each alert has `id` (`<pool>/<window>/<kind>`, with the share after a `used` alert, such as `anthropic-max/weekly/used:80`; the window is `limit` when the CLI didn't name it), `pool`, `name` (the CLI), `kind` (`used`, `pace`, `unused`, or `spent` for a plan set aside because a run on it failed with a rate-limit or quota error), `window` (`5h` or `weekly`, absent when the CLI didn't name it), `level` (`info`, `warning` or `critical`), `threshold` (the share a `used` alert is for), `text` (the sentence shown to a person) and `resets_at` when the window's reset is known (for `spent`, when the plan is used again).

`afk pools --waybar` prints one object for Waybar: `text`, `tooltip`, `class` (`ok`, `warning`, `critical` or `unknown`) and `percentage` (absent when no plan has a reported figure). `text` and `tooltip` are escaped for Pango markup.

## This machine (`afk-machine/1`)

`afk local hw --json` prints `os`, `arch`, `read_at`, and:

- `gpus`: each GPU, those that count for local models first and then by memory: `vendor` (`nvidia`, `amd`, `intel`, `apple`), `name`, `index` (`nvidia-smi`'s, -1 otherwise), `pci`, `vram_known`, `vram_total` and `vram_used` in bytes (`used_known` says whether `vram_used` was read; for NVIDIA it is the total less `nvidia-smi`'s free figure, so it includes the driver's reserve), `unified` (the GPU uses the machine's memory: Apple silicon, a GPU the `amdgpu` driver says is part of the CPU, parts known to such as GB10 and Jetson), `shared_limit` (how much of it the GPU may use, in bytes, when the OS says: an AMD integrated GPU's GTT size, a Mac's `iogpu.wired_limit_mb` when set), `shared_used` with `shared_used_known`, `integrated` (a GPU built into the CPU, which counts only when no GPU with memory of its own does), `util` with `util_known` (how busy it was when read, in percent), `driver`, `cuda`, `compute`, `counts` (whether it counts for local models), `why` (why not) and `source`.
- `cpu`: `model`, `threads` (CPUs AFK may run on), `cores`, `online` and `present` (from the kernel's lists), `limit` (a container's CPU quota), `features` (of `avx2`, `avx512f`, `avx_vnni`, `amx`) and `source`.
- `memory`: `total`, `available` with `available_known` (in a container with a `memory.max`, what is left under that limit when it is less), `limit` (a container's `memory.max`, when lower) and `source`.
- `disks`: one per filesystem (btrfs subvolumes with the same free and total space are one), `paths` and `labels` (the folders on it and what each is for), `free`, `total`, `source`.
- `containers`: `docker` and `podman` (their paths), `gpu` (the toolkit command or CDI spec that lets a container have an NVIDIA GPU).
- `notes`: what couldn't be read, in words.

A figure with a flag (`vram_known`, `used_known`, `available_known`) is only read when the flag is true; then an absent figure is 0. A figure without a flag is absent when not read.

## GPUs now (`afk-gpu-now/1`)

`afk local gpu --json` prints `read_at`, `samples` (how many times utilization was read), `span_ms` (over how long), `notes`, and `gpus`. Each GPU has every field of a GPU in [`afk-machine/1`](#this-machine-afk-machine1) (`util` is the first read's), and:

- `util_avg`, `util_max` and `util_reads`: over the reads that gave a figure (both 0 when `util_reads` is 0).
- `procs_known` (a source listed the programs; an empty `procs` then means none), `procs_source` (`nvidia-smi pmon`, `nvidia-smi (compute programs only)` or `/proc fdinfo`), `procs_partial` (only this user's programs could be listed), and `procs`, most memory first: `pid`, `name`, `kind` (`compute`, `graphics` or `compute+graphics`, where the source says), `mem` with `mem_known` (bytes), `util` with `util_known` (its share of the cores over `nvidia-smi pmon`'s own sample).
- `unlisted` with `unlisted_known`: memory in use that no listed program accounts for.
- `owners`, one per program in `procs`, in the same order: `kind` (`afk`, `engine` or `other`) and `label`.
- `others`: the programs of kind `other` added up: `programs`, `util` with `util_known`, `mem` with `mem_known` (each known only when every such program had it), `compute_only` (the list left graphics programs out), and `partial` (the list can't show every program, so the figures are a floor).

## Local models (`afk-local-models/2`)

`afk local models --json` prints what the [sources](../guides/local-models.md#sources) that are on list: `read_at` (when the machine was read), `sources` (every source, as [`afk local sources --json`](#local-sources-afk-local-sources1) lists them) and one part per kind of source.

- `installed` (absent when that source is off): `engines`, each with `name`, `display`, `running`, `note` (why it lists no models) and `models`: `name`, `status`, `check` (AFK's last load of it, in words), `checked_at` and `speed` (AFK's last bench). `check` and `speed` are absent when AFK never ran one.
- `huggingface` (absent when that source is off): `sort` (`trending` or `downloads`), `fetched_at`, `repos` (each as in [`afk local search`](#local-search-afk-local-search1)), `not_read` (the list was never read on this machine), `stale` (it is over a day old) and `error` (why the last read failed; the kept list is still printed).
- `lmstudio` (absent when that source is off): `fetched_at`, `models`, `installed` (LM Studio is on this machine), `memory_bytes` (this machine's RAM and GPU memory together, which a model's least-memory figure is held against (GPUs that don't count for models are left out); absent when the RAM wasn't read), and `not_read`, `stale` and `error` as for `huggingface`. Each model has `key` (owner/name, what `afk local pull lmstudio:` takes) and what LM Studio says of it, all optional: `description`, `downloads`, `likes`, `formats` (`gguf`, `mlx`), `architectures`, `params` (the sizes it comes in), `min_memory_bytes` (the least memory its smallest download takes), `tool_use`, `vision` (`yes`, or `some` when only some sizes have it), `reasoning`, `max_context` and `updated`. AFK measured none of these.
- `catalogs`, one per catalog that is on: `source` (its id), `name`, and `report`, or `not_downloaded`, or `error`.

Version 1 printed one catalog's report at the top level. That report is now each catalog's `report`; it keeps `schema: "afk-local-models/1"` and adds `source` and `source_name`.

A `report` has `catalog` (`url`, `fetched_at`, `sha256`, `bytes`), `target_ctx` (the context agent CLIs need, 65536), `read_at`, `notes`, and `groups` (empty when no GPU here counts), one per kind of GPU that counts:

- `gpu`, `count` (how many of it), `card` and `card_name` (the registry's card it matched), `near` (the cards an estimate borrowed from, when none matched), `ambiguous` (the cards the GPU's name fits equally, when it matched none for that), `by_memory` (the card was picked by memory from several the driver's name lists), `why` (why it has no recipes), and `fits`.
- Each fit: `key` (the recipe), `model`, `model_name`, `good_for`, `engine`, `card`, `setup`, `cards`, `weights` (repo@revision), `format`, `size_gb`, `ctx`, `seqs`, `tps` (the decode speed of the recipe's run, or of AFK's own bench of it; absent when none) with `speed_from` (where that figure comes from), `prompt_tps` and `measured` (both only when AFK benched the recipe here: its prompt reading speed, and `true`), `shadowed_by` (the catalog listed earlier that has a recipe with the same key, which is the one `afk local run`, `pull` and `bench` mean by that key; absent otherwise), `tools` (tool calls passed the registry's check; a publisher's report doesn't count), `reasoning`, `vision`, `runs` (`container` or `host`), `basis` (`tested`, `sibling`, `reported`, `loadchat` or `estimate`) with `basis_text`, `pick` (one of the registry's picks), `status` (`fits`, `busy`, `setup` or `no`), `agent` (`tools` and a `ctx` of at least `target_ctx`), `unchecked` (the checks AFK couldn't make here) and `checks`, each with `name`, `state` (`ok`, `warn`, `busy`, `setup`, `fail` or `unknown`) and `text`.

## Local sources (`afk-local-sources/1`)

`afk local sources --json` prints `sources` and `huggingface_token` (where the token comes from, in words; never the token). Each source has `id`, `name`, `kind` (`repos`, `installed`, `picks` or `catalog`), `on`, `why` (what decided `on` when no setting did), `absent` (true for a source that goes with a program this machine doesn't have, such as LM Studio's picks without LM Studio), `about`, `builtin` (false for a catalog of your own), `setting` (the `config.toml` key that turns it on or off), `urls` (where it is read from, the first that answers), `file` (a catalog read from this machine), `cache` (where AFK keeps what it downloaded) and `fetched_at` (absent when nothing was downloaded).

## Local search (`afk-local-search/1`)

`afk local search --json` prints `query` and, for words, `repos` (absent when nothing matched): `id`, `downloads`, `likes`, `updated` (absent when Hugging Face didn't say), `gated` (absent when not) and `pipeline`. For a repo it prints `repo` instead:

- `id`, `revision` (as asked), `commit` (what it pointed to), `header_from` (the file whose header AFK read), `target_ctx` (as asked), `check_ctx` (what the fits are checked at: `target_ctx`, or the model's trained context when that is less), `read_at`, `notes`.
- `shape`, from the header: `arch`, `name`, `layers`, `train_ctx`, `kv_per_token` (bytes of f16 KV cache per token, over all layers) with `kv_known` (false when the header doesn't say enough; then every fit is `unknown`), `kv_layers`, `sliding_window`, `recurrent`, `mla` (the file was converted for latent attention), `experts` and `experts_used` (absent for a dense model), `params` (absent for a split file, whose first part holds only some tensors), `tensor_bytes` and `expert_bytes` (the tensors in that file, and the experts' share; absent when a type's size isn't known), `tools` (the chat template handles tools), `has_template`, `split_count` and `file_type`.
- `quants`, smallest first: `quant` (the name llama.cpp picks it by), `files`, `bytes`, `pull` (the `afk local pull` argument; absent when the file name names no quantization, or another file has the same name) and `fit`: `level` (`gpu`, `experts`, `cpu`, `busy` (the machine has room, but not with what is free now), `too-big` or `unknown`), `ctx` (the context checked), `weights`, `kv`, `need` (bytes), `gpu_free` and `ram_free` (less AFK's reserves), `gpu_unread` (true when a GPU's use couldn't be read, so `gpu_free` counts it as idle; a fit that would lean on that GPU is `unknown`, while `busy` and `too-big` stay as they are), `free_unread` (true when the machine's available memory wasn't read: `ram_free`, and on a shared-memory GPU `gpu_free`, are then 0 for not known), `now_ctx` (for `busy`: the most context that fits in what is free now, GPU and system memory together; absent under 4K), `unified` (true when the GPU uses the machine's memory: `gpu_free` is then what of that one pool is free, and `ram_free` only what a limit on the GPU leaves to the CPU), `reserve` (bytes AFK holds back from that pool), `capacity` (bytes the machine could give the model with nothing else running; absent when its memory wasn't read), `max_ctx` (the most context that fits on the GPUs; absent when none does or a GPU's use is unread), `agent`, `text` and `notes`. All of it is AFK's estimate.

## Local idle (`afk-local-idle/1`)

`afk local idle --json` prints `idle_seconds` (`local.idle`; 0 for `off`), `idle_others` and `start_on_route` (the settings in effect), and:

- `held`: the runs holding a local model now, oldest first: `id`, `engine`, `url`, `model`, `pid` and `ident` (the AFK process that runs it, and its start time), `at`, `owned` (AFK may let the model go once idle: it loaded it, or started its server), `action` (what it does then: `expire` (Ollama's keep_alive), `unload` or `stop`; absent for an engine AFK leaves alone) and `run` (the `afk local run` record that serves it).
- `idle`: the models whose last run ended, waiting out `local.idle`: `engine`, `url`, `model`, `action`, `run`, `since` (when the last run ended) and `due` (when AFK acts).
- `stopped`: the engines routing may pick that don't run now: `engine`, `url`, `models`, `at`, and either `run`, `recipe` and `again` (a server AFK stopped for being idle, and the `afk local run` options that start it the same way), or `install` (an engine AFK installed, with the models it had when AFK last saw it running).
- `asleep`: the recipes of the vLLM servers AFK put to sleep (`local.vllm_sleep`); a route to their model wakes them. An empty list when none is.

## Local engines (`afk-local-engines/1`)

`afk local engines --json` prints `engines`, one per engine AFK knows: `name` (`ollama`, `llama.cpp`, `lmstudio`), `display`, `engine` (the router's name), `docs`, `installed`, `bin` and `path` (the program found), `version` (llama.cpp's as `b13004`), `method` (`script`, `brew`, `winget`, `pacman`, `apt`, `rpm`, `mise`, `app` or `other`) with `method_text`, `by_afk` (AFK installed it), `build` (llama.cpp: `backend` of `cuda`, `rocm`, `vulkan`, `metal` or `cpu`, `why`, `skip` (the installer switches AFK sets) and `installed`, the build the install here got when its files show it), `service` (`scope` `system` or `user`, `unit`, `active`, `enabled`, `file`, `by_afk`), `afk_process` (a server AFK started: `pid`, `port`, `path`, `argv`, `log`, `started`), `afk_started` (LM Studio: AFK started the server its daemon runs now, so it may stop it), `url`, `port`, `running`, `messages_api` (absent when not running), `models`, `models_unread` (`true` when the engine answers but its model list couldn't be read, for instance because it asks for a key; a note says why), `embedding`, `store` and `store_from` (where it keeps models, and where that was read), and `notes`.

## Local pulls (`afk-local-pulled/1`)

`afk local pulled --json` prints `engines`, one per engine AFK knows, each with `name`, `running`, `note` (why its models aren't listed; absent when they are) and `models`: `name`, `status` (llama.cpp's: `unloaded`, `loading`, `loaded` and so on; LM Studio: `loaded` when it has the model loaded; absent for Ollama) and `check`, AFK's last load of it (absent when AFK hasn't loaded it) (`engine`, `model`, `ctx` (the context it loaded at; 0, not `null`, when the engine didn't report it), `asked_ctx`, `gpu_bytes`, `cpu_bytes` (the part in system memory: for llama.cpp a load with no GPU, for Ollama its `size` less `size_vram`, so also nonzero when part of the model is on a GPU), `host_bytes` (llama.cpp's share of system memory beside the GPU), `gpu_full` (a GPU had under 1 GiB left), `devices`, `load_seconds` (how long the load took), `at`, `error`; `host_bytes`, `gpu_full`, `devices`, `load_seconds` and `error` are absent when they don't apply, and a failed check has `gpu_bytes` and `cpu_bytes` 0, not `null`, since nothing was measured), `bench`, AFK's last [bench](#local-bench-afk-local-bench1) of it (absent when there is none), and `load`, how long it took to load here (`seconds`, the median of the latest three loads AFK timed; `n`, how many; `at`, the latest; absent when AFK never timed one). `cache` is the Hugging Face cache, and `weights` the recipe weights AFK pulled into it: `repo`, `revision`, `files`, `bytes`, `fetched_at`, `ref` (the branch or tag the recipe named, when not a commit), `for` (the recipes), `complete` (the recipes whose pull of the whole repository finished, so every file in it is in place; absent when none has; `afk local run` of a recipe that takes the whole repository needs it), `dir` (the snapshot folder), `blobs` and `wrote`, the blobs and snapshot files AFK itself put there (absent when it put none, for a pull that found everything in the cache), and `pending`, files whose download started and didn't finish, absent when there are none (the next pull goes on from a partial file that's still there, and starts again a file whose partial was deleted, after a failed sha256 check say; `afk local rm` deletes them unless another recipe still uses the snapshot, or another revision of the repo shares the partial blob). `recipe_benches` are AFK's last [bench](#local-bench-afk-local-bench1) of each recipe it ran (a recipe for another card too), each with `recipe` (empty list when none).

## Local bench (`afk-local-bench/1`)

`afk local bench --json` prints `done`, `kept` (false when AFK measured the model but couldn't save the result, so `afk local pulled` won't show it) and `bench`: `engine` (`ollama`, `llama.cpp`, `lmstudio`, or `run` for a recipe AFK runs), `model` (the name the server knows it by), `recipe` (absent for an engine's model), `image` (the image a recipe's run was started from) and `recipe_print` (a fingerprint of the recipe that ran, `1:` and 16 hex digits: its card, engine, model, weights and the launch settings that decide what is started; a speed is shown on a recipe only when its fingerprint is the same, and a bench with no fingerprint, or one from another version of it, goes by the image), `ctx` (the context Ollama or LM Studio ran it at; absent for the others, which keep their own), `prompt_tokens`, `prompt_tps` (0 when no run could time the reading), `gen_tokens`, `decode_tps`, `first_token_ms` (absent when no token came with text, a model that only reported counts), `from` (`engine`: the engine's own timings; `clock`: AFK timed the stream), `samples` (each run: `prompt_tokens`, `prompt_ms`, `gen_tokens`, `gen_ms`, `first_token_ms`) and `at`. The figures are medians over the runs. On failure: `done` false and `error`.

## Local vLLM environments (`afk-local-vllm/1`)

`afk local vllm --json` prints `venvs`, one per vLLM release AFK installed for native runs (`afk local run <recipe> --native`): `version`, `dir` (the environment's folder), `ready` (false for one whose install didn't finish; the next native run of that release installs it again) and `in_use` (a server started on it still runs, from this or another AFK state folder). `venvs` is `null` when there are none.

## Scan (`afk-harness-scan/1`)

`afk harness scan --json` asks every installed CLI again and prints `checked_at` and `harnesses`. Each entry: `name`, `installed`, `version`, `sign_in`, `plan`, `models_known`, `models` (how many it listed), `limit_windows` (as for a pool) and `usage_note`.

## One-shot answer (`afk -p --json`)

```json
{"ok":true,"harness":"codex","model":"gpt-6.1-sol","effort":"medium","attempts":2,"output":"..."}
{"ok":false,"tried":"claude/sonnet, codex/gpt-6.1-sol","exit":1,"error":"..."}
```

| Field | Meaning |
|---|---|
| `ok` | whether an answer was printed |
| `harness`, `model`, `effort` | the route that answered; `effort` is `null` for the CLI's default |
| `attempts` | how many routes were tried, at most 3 |
| `output` | the answer text |
| `session` | the CLI's own id for the run, when it printed one. The CLI reopens the session with it (`codex resume <id>`, `claude --resume <id>`). Left out when the CLI printed none |
| `tried` | every route tried, as `harness/model`, comma-separated in order |
| `exit` | the last CLI's exit status (1 when it exited 0 but its JSON reported an error, 127 when it could not be started) |
| `error` | the last failure's text, at most 600 bytes |

## Benchmark sync receipt (`afk-benchmark-sync/3`)

```json
{
  "schema": "afk-benchmark-sync/3",
  "result": "synced",
  "catalog_path": "/home/me/.config/afk/benchmarks.json",
  "synced_at": "2026-11-26T12:00:00Z",
  "candidates_count": 11,
  "live_scores": 23,
  "unmatched": ["opencode-grok-native"],
  "feeds": {
    "lmarena_agent": "live_synced (2026-11-11)",
    "lmarena_webdev": "live_synced (2026-11-11)",
    "lmarena_text": "offline",
    "swe_bench_official": "not_scored",
    "models_dev": "live_synced",
    "artificial_analysis": "not_used"
  }
}
```

| Field | Meaning |
|---|---|
| `result` | `synced` (at least one leaderboard read), `feeds_unavailable` (none reachable) or `error` (then only `reason`, `catalog_path` and possibly `synced_at` are given) |
| `candidates_count`, `live_scores` | candidates in the catalog now, and how many of their scores are measured |
| `unmatched` | general candidates the agent board did not list under their `arena_match` name |
| `feeds` | each feed: `live_synced` (with the board's date), `offline`, or `not_scored`/`not_used` for feeds AFK does not read. Artificial Analysis needs an API key, and AFK never sends one. `why` says why an LMArena board is offline, by the same key (`"lmarena_agent": "HTTP 503"`); the dataset server answers 503 for a while after LMArena updates a board |

The catalog it writes also carries the same figures under `sync_receipt`, plus `estimated_scores` and `capped_scores`.

## Sessions (`afk-sessions/1`)

`afk sessions --json`: `{"schema": "afk-sessions/1", "sessions": [...]}`, each as [sessions](../guides/sessions.md) lists the fields.

## Run record (`afk-run/1`)

See [run records](../guides/runs.md#whats-in-a-record).

Interactive answers can have an `evidence` object. A [chat check](../guides/route-card.md#run-an-independent-check) adds `check_preset`, `check_verdict`, optional nonzero `check_exit` and `repair_attempt` on a repair. A launched repair that fails or stops before answering has verdict `incomplete`. Flight Recorder includes these fields on the corresponding step. Use matching AFK versions for clients and web hosts sharing a run store. Older writers can discard unfamiliar fields when saving a rating.

## Run events (`afk-event/1`)

One object a line, in `events/<run>.ndjson` in the state folder and from `afk runs events --json`. See [following a run](../guides/runs.md#following-a-run).

```json
{"schema":"afk-event/1","seq":5,"at":"2026-12-04T15:16:52.118Z","run":"r-7f3c","kind":"step","step":{"id":"toolu_01","name":"Edit","detail":"internal/config/gateways.go","op":"edit","status":"done"}}
```

| Field | Meaning |
|---|---|
| `seq` | the event's number in the run, from 1. A reader that has seen up to n reads what comes after |
| `at` | when it was written, UTC |
| `run` | the run id |
| `kind` | `started` (`where`: `here`, `bg`, `race`), `route` (`harness`, `model`: an attempt began there; a run that fails over has one per attempt), `session` (`session`: the CLI's id for it), `step` (`step`), `usage` (`input`, `output`: tokens the CLI reported), `context` (`used`, and `window` when the CLI reported one), `compacted`, `truncated` (the file reached 4 MB: later steps aren't kept), `ended` (`status`: `done`, `failed` or `stopped`; `exit`; `error` on a failure). Nothing follows `ended` |
| `error` | on a failed `ended`: what kind of failure it was (not signed in, the usage limit, the provider refused the model, or the CLI failed), or AFK's own reason. Never the CLI's output, which can carry the task or the answer |
| `step` | `name` (the CLI's own name for the tool), `detail` (what it was about, on one line), `op` for a file change (`edit`, `write`, `add`, `delete`), `status` (`started`, `done`, `failed`), and `id`, the CLI's id for the call when it gave one |

A reader skips a kind it doesn't know: new kinds may come within `afk-event/1`.
