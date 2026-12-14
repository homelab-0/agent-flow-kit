# Benchmark catalog

The router scores models from a catalog of candidates: each model a CLI can run, with a benchmark score per kind of work.

## Inspect coverage

```sh
afk bench sync
afk bench models --task complex --harness codex
afk bench models --free --local
afk bench models --task review --json
afk bench models --measured --details
afk bench models --personal
```

AFK uses CLI model reports, including the visible pages of Codex's model picker, and marks catalog fallbacks when no list is available. A list is a snapshot. The CLI report time and benchmark refresh time can differ. Discovery uses AFK's existing account cache. Refresh discovery from Harnesses after changing accounts. Each harness keeps its own rows, including models with no score for the current task. An inventory entry does not override authentication, spend limits, project rules, model capabilities or headroom.

For example, a Codex report containing `gpt-6.3-astra` can match the GPT-6.3 Astra leaderboard row even when the bundled catalog only names an older Astra. **Complex** and **Review** use the agent board. **Architecture** also uses that board and blends reasoning when available. These are correlated signals. **Coding** and **Quick** use standard coding. Missing measurements on a newly reported model stay unrated. A normalized rank of 97 does not predict a 97% pass rate on your project. Use `afk bench mine` to compare your own results.

The totals count models in your current filter. `--details` shows sources, dates, raw rank when available, price notices and other tasks with measurements. `--measured` keeps direct matches, including weighted blends. A single board can measure human preference or performance on a specific exercise. The evidence label describes the source and makes no statistical confidence claim.

For reported model IDs, AFK prefers an exact normalized match. If an undated ID has only dated matches for a particular task, AFK uses the newest matching release for that task and labels it **inferred**. A dated ID cannot borrow a different release's score. Check the source date before relying on an inference.

`--personal` sorts by the benchmark plus the router's learned adjustment when learning is enabled and enough outcomes exist. Unrated models stay unrated. This comparison leaves the public scores intact and excludes live headroom and cost adjustments. See **Why AFK picks** for the complete routing decision.

## Try a model yourself

Preview an eligible target first. Both commands below check availability without sending evaluation prompts.

```sh
afk bench eval --free opencode/big-pickle
afk bench eval --local qwen3:8b
```

Add `--run` to send five fixed questions, one at a time, with a 90-second timeout per question. The `coding-trace-v1` suite checks exact JSON arrays for boundary cases, cache hits, shortest paths, mutation and rollback. Each answer is worth one point. Formatting errors count as misses. AFK never executes answers. This is a small check of tracing and instruction following. It cannot establish how well a model will edit a repository or use tools.

- Free trials send the questions to a remote provider. Provider limits and data policies apply. AFK starts OpenCode with a temporary profile, requests denied tool permissions and rechecks the exact model and current saved price for every question. A CLI without standalone support or a model unavailable in that profile can fail.
- Local trials call a loopback engine's `/v1/messages` directly. Rows marked `direct` can run trials without Claude Code. The normal router still requires its CLI. Use a plain loopback URL without credentials, query or fragment. Use `--endpoint URL` to select among engines offering the same ID. Check that your engine runs the model locally. AFK cannot control where the engine forwards requests.
- No automatic trials or fallback to another model. A failed request stops the trial and preserves the previous complete result. AFK stores the latest complete result per model, cost class, endpoint and suite under its state directory, including per-question outcomes and elapsed times. Times include discovery and startup. The report excludes prompts and replies.

Use `afk bench models --tested --details` to order tested models by pass count and inspect missed cases. The trial column always refers to the same five questions, even when viewing another task. Trials have no effect on routing or public scores.

## Free and local models

`afk bench models --free` selects remote free offers. `--local` selects local engines. Combining them returns both. The Benchmarks tab also supports filtering with `/` followed by `cost:free` or `cost:local`. The selected row shows the full model ID and source.

For OpenCode, AFK intersects the CLI's model IDs with the exact `opencode` provider on [models.dev](https://models.dev/). A free offer requires explicit zero input and output prices, zero for any other reported charges, and a snapshot under 24 hours old. Missing prices, unfamiliar tariffs and conflicting provider IDs do not qualify. A `-free` suffix alone proves nothing. For a verified offer only, AFK can try the base ID without that suffix for a leaderboard match. Prices are never borrowed across providers.

AFK stores prices beside the benchmark file in `benchmarks.json.prices` and refreshes them independently of score availability. Automatic refresh retries missing or expired price data after the usual retry interval, even when scores are fresh. After upgrading, run `afk bench sync`. Disabling the models.dev source disables automatic OpenCode free discovery. AFK checks the CLI list again and reads the latest saved prices at launch. A price change between syncs or a provider-side billing change can still go undetected.

**Free remote models send prompts off the machine.** [OpenCode lists Big Pickle as temporarily free and describes how data may be used](https://opencode.ai/docs/console/models/). AFK does not assume a permanent offer. Use a local-only route rule for work that must stay on the device.

To limit AFK's model selection, use **Config → Routing → Local or verified free only** or run

```sh
afk config set route.zero_spend true
```

This adds a routing rule for local or free models. Existing rules and the reviewer restrictions still apply. If no model qualifies, routing stops. Subscriptions and gateways are excluded even when metered routing is enabled. This governs AFK's route selection. It cannot enforce provider billing, tools used inside a vendor session, or a later manual model switch. Set the same key to `false` to restore normal routing. Use `--prefer cheap` for a preference that allows other eligible routes.

## Which catalog is used

1. `AFK_ROUTER_BENCHMARKS_FILE`, when set.
2. `~/.config/afk/benchmarks.json`, when it exists with the current schema. With `AFK_CONFIG` set, the one beside that file comes first, and `afk bench sync` writes there, so an AFK with a config of its own never rewrites the usual catalog. A relative `AFK_CONFIG` counts from the current folder, as the config itself does. When that folder can't be written to (a read-only mount), the usual `~/.config/afk` is used. A config that has not synced yet routes on the usual catalog, which another config's sources built, until its own first sync. [`afk bench sync`](#refreshing-it) writes it from public leaderboards.
3. The catalog built into `afk` ([`internal/router/benchmarks.json`](../../internal/router/benchmarks.json)).

> **Planned:** overriding a model's score for a task, and tuning how much headroom and cost weigh.

## Refreshing it

`afk bench sync` rescores the built-in catalog from public data and writes `~/.config/afk/benchmarks.json`:

| Feed | Gives |
|---|---|
| LMArena agent leaderboard | `coding_complex`, `coding_review`, and the agent half of `architecture` |
| LMArena webdev leaderboard | `webdev` |
| LMArena text leaderboard | Coding category for `coding_standard`, overall category for `research` and the reasoning part of `architecture` |
| models.dev | `window_tokens` and provider-specific OpenCode price evidence |
| SWE-bench Verified (on by default) | `coding_complex`, `coding_standard`, `coding_review`: the share of 500 real GitHub issues solved, a model's best result across agents |
| Aider Polyglot (on by default) | `coding_standard`, `coding_complex`: the share of 225 coding exercises passed in six languages |
| Artificial Analysis (off by default) | `research`, `frontier_synthesis`, `architecture`: its Intelligence Index. Needs your own free key in `ARTIFICIAL_ANALYSIS_API_KEY`; the data is credited to [artificialanalysis.ai](https://artificialanalysis.ai) |
| your own sources | the tasks you give each one |

AFK reads successive pages of the [Arena data](https://huggingface.co/datasets/lmarena-ai/leaderboard-dataset) through the relevant categories. An inconsistent page sequence or an exceeded page, size or time limit fails that feed. Other tasks retain existing estimates when available. Requests are plain HTTPS GETs. The only key AFK ever sends is one you gave a source yourself (Artificial Analysis, or `--key` on your own), read from the environment variable you named at the moment of the sync, sent only to that source's host, and never written anywhere.

Public boards may take time to add new models. An absent result contributes no weight to a blend. `afk bench sync` says how many of AFK's models each source matched (`swebench: live synced (80 models, 0 matched)`), so you can tell a board that scores your models from one that doesn't list them yet.

How a board becomes a score:

- A candidate's `arena_match` is compared whole with each row's model name, ignoring case, punctuation and an effort suffix such as `(Max)` or `(High, thinking)`. The best-ranked row wins. A partial name never matches, so `Grok 4.5` can't take the row of `Grok 4.7`.
- Rank 1 scores 98 on the agent board and 97.5 on the others, with 0.9 less per rank through rank 17. Beyond 17 the score drops from the rank-17 value by `5 × ln(1 + 0.18 × (rank − 17))`. This keeps lower ranks distinct without making the score depend on page length. `architecture` is 60% agent rank and 40% reasoning rank.
- For the agent, web development and overall text boards, an unlisted catalog estimate can be held to the score of the rank after the board's last (basis `capped`), so an unranked model can't outscore a ranked one on a guess. The Coding category never caps a missing score.
- Security specialists are never rescored from a general board, and `frontier_only` models are excluded from agent-board scoring.
- When a board is unreachable, the scores it gave last time are carried for 14 days (`AFK_BENCHMARK_CARRY_SEC`), then fall back to the estimates. A score carried for a model whose `arena_match` has since changed is dropped.
- When no board is reachable, AFK keeps the existing catalog. An explicit source opt-out removes its old measurements at the next sync, even during an outage.

On Linux, macOS and other Unix systems, `afk` also refreshes the catalog by itself: when it routes and the catalog is missing, has no measured score, or is more than a day old (`AFK_BENCHMARK_TTL_SEC`), it starts `afk bench sync` in the background and routes with the catalog it has. A failed refresh is retried no sooner than 15 minutes later (`AFK_BENCHMARK_RETRY_SEC`). `AFK_SKIP_BENCHMARK_AUTOSYNC=1`, or naming your own catalog in `AFK_ROUTER_BENCHMARKS_FILE`, turns this off. On other systems there is no background refresh: run `afk bench sync` yourself to keep the catalog current.

## Blending several sources

When more than one source scores the same model for the same kind of task, its score for that task is their weighted average. Each source's place on its own board becomes a score the way LMArena's ranks do (starting at 97.5 for #1), so boards measured in different units (a percentage, an Elo, an index) average on one scale. Every weight is 1 unless `bench.weights.<task>.<source>` says otherwise (`afk bench weight`, or `w` on the Sources view); a weight of 0 leaves the source out.

- An estimate is never averaged with a measurement: a measured score replaces it.
- The entry keeps each part (`parts`: the source, its rank and raw result, its score and weight), and a route shows them as `benchmark_parts`; **Why AFK picks** in the Benchmarks tab lists them.
- When a source is unreachable, the part it gave last time is carried for the same 14 days, marked `carried`.

## Your own sources

A [pack](../guides/packs.md) can bring leaderboards too (https only, without a key). `afk bench source list` marks them with the pack's name, and they are turned on and off like a built-in source.

Any leaderboard published as JSON, YAML or CSV, at an `https://` URL or in a file, can be added:

```sh
afk bench source add my-evals https://example.com/board.json complex,review
```

AFK reads it once, finds the list of records and the fields holding each model's name and score, and shows what it matched before saving:

```toml
[bench.custom.my-evals]
url = "https://example.com/board.json"
tasks = ["coding_complex", "coding_review"]
rows = "results"           # dotted path; leaderboards[name=Verified].results picks one list element
model = "model"            # field with the model's name (dotted for nested fields)
score = "score"            # field with its result; a "71%" string is read as 71
# lower = true             # when a smaller result is better
# weight = 1
# key = "afk:bench.my-evals" # where its API key is: any reference (afk:, op://, keychain:, cmd:, env:, file:)
# key_header = "x-api-key"
```

A model's names are matched loosely: case, punctuation, word order, an effort suffix, a date and `preview`/`latest` are ignored, so `Claude 4.5 Opus`, `claude-opus-4-5` and `Claude Opus 4.5 (high)` are one model. Every word must still match, so `Grok 4.5` never takes the row of `Grok 4.7`. Where a board lists a model more than once, its best result counts. In the control panel, `a` on the Sources view adds one, `t` tests it and `x` removes it.

For offline use and tests, `AFK_BENCHMARK_FEED_DIR` reads each feed from a file in that directory instead (`lmarena-agent.json`, `lmarena-webdev.json`, `lmarena-text.json`, `models-dev.json`, and `source-<id>.json`, `.yml` or `.csv` for each other source).

## Format (`afk-benchmark-catalog/3`)

```json
{
  "schema": "afk-benchmark-catalog/3",
  "updated_at": "...",
  "entitlement_pools": {
    "anthropic-max": { "provider": "Anthropic", "cost_class": "subscription" }
  },
  "candidates": [
    {
      "id": "claude-sonnet-native",
      "harness": "claude",
      "launch_class": "claude-native",
      "entitlement_pool": "anthropic-max",
      "model": "sonnet",
      "canonical_model": "anthropic/claude-sonnet-5-5",
      "model_family": "anthropic",
      "tier": "standard",
      "effort": "medium",
      "supported_efforts": ["low", "medium", "high", "xhigh", "max"],
      "window_tokens": 1000000,
      "benchmarks": {
        "coding_standard": { "score": 95.0, "benchmark": "LMArena Agent" }
      }
    }
  ]
}
```

### Candidate fields

| Field | Meaning |
|---|---|
| `id` | unique id |
| `harness` | the CLI that runs it |
| `launch_class` | `<cli>-native`, or `<cli>-gateway` for a gateway model |
| `entitlement_pool` | the [pool](../guides/pools.md) it draws on |
| `cost_class` | optional; otherwise the pool's |
| `model`, `canonical_model`, `model_family` | the CLI's name for it, a vendor-neutral name, and the vendor |
| `tier` | `standard` for mid-tier models |
| `effort`, `supported_efforts` | its default effort and the levels its CLI accepts |
| `window_tokens` | context window |
| `requires_gateway` | a gateway model: a candidate only while the gateway lists it |
| `requires_entitlement` | `mythos` or `daybreak-blue`: only when you are entitled (`security_models`) |
| `specialist_domain` | `security`: preferred for security work, held back elsewhere |
| `frontier_only` | kept for the hardest work |
| `scoped_quota` | `fable`, `opus` or `sonnet`: a model with a limit of its own on top of the plan's. When the plan reports that limit (the vendor usage lookup, or a run's rate-limit event) and it is 90% or more used, routing keeps off the model until it resets; see [limits on some models alone](../guides/pools.md#limits-on-some-models-alone) |
| `is_bridged_oauth` | a third-party CLI using a vendor login |
| `arena_match`, `models_dev_provider`, `models_dev_id` | the names the sync looks the model up by |
| `benchmarks` | per task class: `score`, `benchmark` (its name) and, when synced, `basis`, `synced_at`, `synced_epoch`, `live`, and for a measured score `feed`, `rank`, `value` and `match` |

### Models scored by name

A synced catalog also has `models`: every model a reachable leaderboard lists (LMArena's boards and each source that is on), by its name there, scored the same way a candidate is. It holds measured scores only, never an estimate, and a model no board lists isn't in it. While a board is down, a model's scores from it are carried for the same 14 days as a candidate's. `sync_receipt.scored_models` counts them.

```json
"models": [
  { "id": "board:deepseek v4.1 flash", "name": "deepseek-v4.1-flash", "arena_match": "deepseek-v4.1-flash",
    "benchmarks": { "coding_complex": { "score": 90.8, "benchmark": "LMArena Agent #9 (2026-12-01)", "basis": "measured", "live": true } } }
]
```

AFK uses them for [gateway models](../guides/gateways.md#what-afk-knows-about-each-gateway-model) whose identity it knows but the catalog has no candidate for. The name is compared whole (lower case, punctuation and the provider prefix left out), so `deepseek/deepseek-v4.1-flash` matches `DeepSeek-V4.1-Flash` and never `deepseek-v4.1`. A board's effort suffix such as ` (Max)` is left out of both `id` and `name`. When a board lists only dated releases (`DeepSeek-V4.1-Flash-20261017`, `gpt-5-2025-08-07`), a model named without the date takes the newest one's scores.

### Task classes

`coding_standard`, `coding_complex`, `coding_review`, `architecture`, `webdev`, `research`, `security`, `frontier_synthesis`. A model without a score for a class falls back to its `coding_complex` score, then to 75.

### Score basis

| Basis | Meaning |
|---|---|
| `measured` | read from a public leaderboard by a recent sync |
| `capped` | the board was reachable and doesn't list the model |
| `estimate` | a fixed catalog figure, never measured. Its benchmark is named `AFK's estimate` wherever a score is shown (`--explain`, `afk advise`, the route card, the Benchmarks tab), whatever the catalog's own label says, so a guess is never read as a leaderboard rank |
| `stale` | a measurement older than two weeks |
