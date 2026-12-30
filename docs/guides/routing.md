# How routing works

For every task AFK asks one question: of the models the installed CLIs can run right now, which is the best fit for this kind of work, given how much is left on each plan and what it costs? The answer is one route: a CLI, a model and an effort.

Routing runs locally in the `afk` binary and takes a fraction of a second. Nothing is sent anywhere except the usage checks described in [pools](pools.md).

## 1. The kind of task

Every route starts from a task kind. Give it with `--task`, or let AFK guess from the prompt.

| Task | Guessed from words like | Scored as |
|---|---|---|
| `coding` (default) | anything else | standard coding |
| `quick` | rename, typo, format, lint, bump, small, one-liner, comment; or a prompt that asks for a tool call and isn't about code ("using the X connection", "via the X MCP", "call the X tool", `call server_name.tool`) | standard coding at low effort, on a light model, free and local models first |
| `complex` | refactor, migrate, rewrite, debug, race condition, deadlock, performance, optimise, concurrency, memory leak | complex coding |
| `review` | review, audit, look over, critique | code review |
| `architecture` | architect, design doc, system design, plan out, roadmap, PRD, spec out | architecture |
| `webdev` | CSS, HTML, frontend, React, Vue, Svelte, Tailwind, UI, UX, component, responsive | web development |
| `research` | research, compare, explain, what is, why does, how does, summarise, investigate | research |
| `security` | security, vulnerability, CVE, exploit, threat model, pentest, XSS, CSRF, SQL/command/prompt injection, secret leak | security review |

Words match at the start of a word, so "optimizing" counts as optimise. A prompt that asks for a change (fix, patch, add, implement, write, build, create, make, update, change, remove, delete, port, wire) is never taken as research. `--explain` tells you when the kind was guessed.

## 2. Your preference

`--prefer` shifts the balance:

- `balanced` (default): best score for the work, weighed against pool headroom.
- `cheap`: free and local models first. `quick` tasks always behave this way.
- `best`: the strongest model the kind allows (treated as high-risk work). Ignored for `quick`.

### Quick tasks

A quick task (a typo, a version bump, one tool call) doesn't need a plan's strongest model. It runs at low effort, and the score leans to the plan's light models:

- A light model (Luna, Haiku, mini, nano, lite, Spark, Flash-Lite) gets +10, and competes on its score even when no leaderboard rates it.
- A plan's strongest model (Astra, Opus, Fable, Mythos, Daybreak, Gemini Carbon, Grok 4.7) gets −10, so it stays free for bigger work.
- Standard models (Sol, Sonnet, Flash) are left as they are.

A plan with no light model still takes the work, at low effort. `--task coding` (or another kind) routes the prompt as ordinary work.

### A prompt that names an MCP server

When a prompt names a server in your [`mcp.toml`](mcp.md) as a server ("use the Open Connector connection", "call the github MCP", `github.list_issues`), the route goes only to a CLI that has that server in its own MCP config: AFK's synced entry, or one you added yourself under that name. A CLI without it would only start, look for the tools and say it can't. The route card says which CLIs have it on an `mcp:` line, `--explain --json` carries it as `mcp_note`, and the CLIs without it aren't offered as alternatives. If none has it, the route is not narrowed, and the reason says so (`afk mcp sync` adds it). The name counts only as whole words and only when the prompt also talks about a tool server (MCP, connector, connection, tool, server) or calls it as `name.tool`, so "fix the memory leak" doesn't name a server called memory. Names shorter than five letters aren't looked for. With `--harness`, the route stays on that CLI and the note says which other CLIs have the server. A call with no folder (`afk serve`, answer mode) runs with MCP off, so nothing is looked for.

## 3. Who may take the work

A model is only considered when all of these hold:

- Its CLI is installed and answers `--version`.
- Its pool isn't exhausted (90% or more used), offline, or waiting for a sign-in.
- The model hasn't failed recently with "not found" or "no access" (it is set aside for an hour).
- **The CLI can reach the model.** A plan model on another vendor's CLI (OpenCode or Pi with a Claude, ChatGPT or xAI plan, say) counts only when that CLI is signed in to the plan. Which CLIs you use with which logins is up to you; AFK doesn't police it.
- **A plan never goes through a gateway.** This is credential safety: a gateway is someone else's server, so gateway routes run only on `claude`, with the gateway's own key and your plan login kept out (see [gateways](gateways.md)). A gateway model counts only while the gateway is up and lists it.
- **Reviews never go to a free or local model**, unless a project opts in (`allow_free_reviewers`).
- Pay-per-token routes are skipped unless allowed (`route.allow_metered`). That is API models, any CLI that [runs on an API key](pools.md#a-cli-on-an-api-key) in place of its plan, and a spent plan's [extra usage](pools.md#extra-usage), which is only ever a last resort.
- Specialist security models are considered only when you are entitled to them (`security_models`).
- With `--harness`, only that CLI.
- For a task with pictures, AFK knows how to give the CLI pictures and that the model takes them. For a CLI's own models its manifest (`[pictures]`) says so. For the others it is what OpenRouter, LiteLLM, Ollama or LM Studio reports. When nobody says, AFK counts it as no. The rest are ranked as for any other task.
- **None of your [route rules](#route-rules) removes it.**

## 4. The score

Each remaining model starts from its benchmark score for the task class (see the [benchmark catalog](../reference/benchmark-catalog.md)) and is adjusted:

| Adjustment | Amount |
|---|---|
| Pool headroom, as the plan's CLI reported it | + headroom % × 0.0325 (up to +3.25) |
| Pool headroom not reported | + 1.625 (the middle: unknown is never treated as full or as empty) |
| Pool in warning (75–90% used), low or medium risk | −15 |
| Free model, low-risk coding or research, when cheap is preferred or every plan is under pressure | +14 |
| Local or gateway model, low-risk coding or research | +6.5 |
| Frontier-only model (kept for the hardest work) on anything less | −6 |
| [Quick task](#quick-tasks): a light model / a plan's strongest model | +10 / −10 |
| Specialist security model: on security work / on anything else | +4 / −15 |
| A third-party CLI using a vendor login | −0.5 |
| [Your runs](#your-runs) of this CLI and model on this task class: your ratings and the other signals | −8 to +6 |
| [Plan pacing](#plan-pacing): a measured window heading for a reset with quota unused, or running out before its reset | −4 to +4 |

### Your ratings

When a session ends, the receipt asks how it went: solved, partly, or wrong pick. Those ratings count toward the score of that CLI and model on that task class, once there are at least 2 of them:

- solved is 1, partly is ½, and wrong pick is 0. A success rate of 60% leaves the score as it is.
- The effect grows with the number of ratings: weight n / (n + 4), times 20 points per unit of success rate above or below 60%. It is capped at +6 and −8, so ratings steer between models that are close but don't override the benchmarks.
- Only the newest 30 ratings per route count, and none older than 180 days.
- Skipped ratings, one-shot runs (they have no receipt) and a wrong pick on a route you pinned yourself don't count.

Ratings are the strongest of the signals below. `--explain` shows what they all did together in `outcome_runs` (the runs that gave a signal) and `outcome_adjustment`, each signal in `score_parts`, and the reason line (`your runs: 4 solved, 1 partly (your ratings) +3.3; ...`). Set `route.learn = false` (or `AFK_ROUTER_LEARN=0`) to route on benchmarks only: then none of the signals moves a score. A project can't change it.

### Checkout ratings

Use `/rate` after a chat turn. AFK compares the results here with your overall ratings for the same CLI, canonical model and task class. For example, an agent with six solved and four wrong picks overall has a 60% rating. If you marked two tasks solved and one partly solved in this checkout, its local rate is 2½ out of 3. That adds 2 points. An identical local and overall rate adds zero.

- This signal starts with turns saved by AFK 0.35 or later. AFK matches a fingerprint of the checkout’s `.git` directory or worktree file. Replacing it resets this signal. If the filesystem cannot report its identity and creation time, AFK skips the adjustment. Older ratings still count toward the overall rate.
- AFK looks for rated chat turns among the last 40 events in [project memory](route-card.md#project-memory). Only the latest eligible rating per task and route counts here. Linked follow-ups share a task. The overall rating still counts individual turns.
- With at least three distinct tasks, the adjustment is 20 × (local rate − overall rate) × n / (n + 4), limited to ±3 points. The usual combined learning limits and eligibility rules still apply. A route with no sample can win if another loses points.
- When the winner changes, the route explanation and Ctrl+R preview name the route that would lead with the checkout adjustment removed. The comparison keeps overall ratings, verified fixes, plan headroom, costs and rules in place. It requires no agent calls.
- `afk bench mine --json` lists contributing run IDs under `project_runs`. Forgetting the checkout in `/memory` removes this adjustment. The ordinary run records, global ratings and verified patch history remain. Turn off `route.learn` to disable all run-based adjustments.

### Task areas

A single checkout can contain a Go service, a Python worker and a frontend. An agent with average results across the project might have solved every frontend task you rated. AFK uses that difference to refine close calls within the same task class.

1. Work as usual and use `/rate 1` for solved, `/rate 2` for partly or `/rate 3` for a wrong pick. A linked conversation supplies at most one rating per CLI, canonical model and task class. Only its most recent eligible rated turn supplies the area.
2. Run `afk bench mine` to see the area breakdown. `afk bench mine --json` includes the contributing run IDs. The main table shows the general routing adjustment. Each area line shows how much more or less a matching task would get. Pass counts come from independent AFK checks on those turns. They add no votes, and a pass alone never means solved.
3. Compare `afk --explain --task coding "fix parser.go"` with `afk --explain --task coding "fix parser.py"`. The Why panel and Ctrl+R preview use the same scoring. An existing conversation keeps its agent unless you ask AFK to reroute.

AFK recognizes Go, Python, Rust, frontend, backend, database, infrastructure and docs. It looks for cues such as `go test`, `pytest`, `.rs`, `.tsx`, `backend`, `.sql`, `Terraform` and `README.md`. This is a local heuristic. It does not read files or ask another model. Unrecognized requests, conflicting areas and prompts over 16 KiB get the general score. A single successful chat attempt can also supply the area through observed file edits. Conflicting edits or a truncated edit sample prevent attribution. A repair uses observed edits alone.

Three distinct rated tasks in the same area are required. The adjustment uses 20 × (area rate − checkout rate) × n / (n + 4), limited to ±2 points. Both rates give partial credit for partly solved work. Checkout and area ratings together stay within ±3 points, and the combined learning limits still apply. For example, four wrong picks on Go tasks against a 60% checkout rate subtract two points on the next matching task. If the rates are equal, nothing changes.

Area labels start with new chat turns recorded by AFK 0.36. Older ratings still contribute to the checkout rate. Project memory stores only a fixed label for this feature. The usual run records can include score explanations and counts. Forgetting project memory clears the area samples used for routing. `route.learn = false` disables learning adjustments.

### Learn from a verified fix

Run `afk runs prove <run> --check "your focused test" --learn` on a retained background or race patch. Choose a trusted check that reproduces the bug. AFK compares fresh copies of the original commit and patch at least twice. A consistent failure that becomes a pass counts as an improvement. The reverse counts as a regression, even though the command exits with a failure status. No model calls are made.

Learning requires a successful single-agent run with a recorded task class, base and patch digest. Older records, mixed-author recoveries and manually edited patches stay eligible for ordinary proof only. Already-passing, still-failing, unstable, interrupted and file-writing checks leave the saved vote unchanged. An eligible new result replaces the run's previous vote. AFK stores hashes and the verdict locally without the command or its output.

The verified signal is specific to the checkout, CLI, model and task class. AFK counts distinct patches once and waits for three before adjusting a score. Other signals retain their usual scope. The existing eligibility rules, plan limits and combined score caps still apply. Use `afk bench mine --json` for the counts, contributing `verification_runs` and points, `afk runs prove <run> --forget` to remove one vote, or `afk config set route.learn false` to disable all score adjustments from run history.

### Your runs

Your ratings aren't the only thing your run records say. AFK also reads the signals that need no keypress, each about the CLI and model the run was on, for its task class:

| Signal | Counted | Weight | Neutral at | Needs | Moves the score |
|---|---|---|---|---|---|
| your ratings | solved 1, partly ½, wrong pick 0 | 1 | 60% | 2 runs | up or down |
| rated here | [checkout ratings](#checkout-ratings) | 1 | overall rating | 3 tasks | up or down, at most 3 points |
| area | [tasks in a matching area](#task-areas) | 1 | checkout rating | 3 tasks | up or down, within the checkout limit |
| verified | repeatable improvement versus regression in this checkout | 0.9 | 50% | 3 distinct patches | up or down |
| races | the side of an [`afk race`](race.md) you kept, against a side you didn't (keeping neither counts against both) | ¾ | 50% | 2 | up or down |
| checks | the race's `--check` passed or failed in that side's worktree | ½ | 70% | 2 | up or down |
| exit status | the CLI exited with 0 or with an error. A run you stopped (130) is neither, and so is a session AFK handed the terminal to, which ends however you quit it | ¼ | 90% | 5 | down only |
| card picks | you launched AFK's pick from the route card, or picked another row over it (the signal is about AFK's pick). AFK's row at another effort is neither, and so is a pick you pinned (`--harness`, `--model`, `/model`), a card with one row, a launch with `--yes`, or one after AFK's pick failed to start | ½ | 80% | 3 | down only |
| asked again | a run in AFK whose task you sent again, on another CLI or model, within a day of it ending. The same route again, a follow-up turn of a conversation, a task under 16 characters, and race sides don't count | ½ | 90% | 3 | down only |

Each signal moves the score the same way ratings do: its weight, times n / (n + 4), times 20 points per unit of its rate above or below its neutral point. The last three can only take points away. A clean exit, AFK's pick taken and a task not asked again are what an ordinary run looks like, and only AFK's own pick can be taken from the card, so rewarding them would keep raising whatever AFK picks already. All the signals together are capped at +6 and −8, the newest 30 runs of each signal count per route, and none older than 180 days. The Why panel lists each signal that moved the score as its own line. Passing a route over is a signal about it but not a run of it, so a route you only passed over shows 0 runs (`outcome_runs` 0) and can still lose points.

`afk bench mine` prints them per task class, and the Benchmarks tab's Your runs view shows them for the task you pick. A share needs 5 runs. Smaller samples show `too few runs` or, for checkout ratings, a task count. A signal can move the score sooner. The last column is what the signals add to the score now, or `off` with `route.learn` off. Routing reads 180 days, so with another `--days` the column is what those runs would add instead.

```sh
afk bench mine
afk bench mine --task review --days 30
afk bench mine --json      # schema afk-bench-mine/1, with every count
```

To tell the same task from a new one, a run record keeps a hash of the task (`prompt_hash`), never the task itself. A task under 16 characters ("yes", "continue") gets no hash. Served calls (`afk serve`) count for the exit status only: gateway automations send the same prompt all day, and nobody picks a row for them.

### Plan pacing

A flat-rate window that resets with quota left is quota you paid for and didn't use, and one that runs dry before its reset stops your work. When a pool's figure is measured (Codex, and Claude after an `afk -p` run), AFK projects where the window ends at the rate used so far:

- **Heading for unused quota**: routes on that plan gain up to +4, more the closer the reset and the more would be lost (full weight at half the window unused).
- **Running out before the reset**: routes on that plan lose up to −4, more the longer the plan would sit empty.
- Nothing is projected in the first 10% of a window, for a pool with no reported figure, or for a spent one (its state already rules it out).

`afk pools` shows the projection per pool (`weekly window resets in 9h with ~58% unused at this rate`). `--explain` adds it to the reason line (`pacing: ...; +3.8`), and `--explain --json` has `pacing` and `pacing_adjustment`. Set `route.pacing = false` (or `AFK_ROUTER_PACING=0`) to keep the projection on show without it moving scores. A project can't change it.

The highest effective score wins; ties keep catalog order. `--explain` prints the effective score for the pick and the best route on each installed CLI.

## 5. The effort

Effort starts from the task class and is clamped to what the chosen CLI supports:

- `low`-risk coding and research: medium
- complex coding, architecture, security, or anything high-risk: high
- critical work: xhigh
- otherwise: the model's own default from the catalog

When the exact level isn't supported, AFK takes the nearest one, the higher one on a tie. `--effort` (or `tab` on the route card) overrides it.

## Route rules

A route rule is something you say about where work may go, and routing can't break it. Each rule has a name, and the route card shows the name whenever the rule shaped the routes on it.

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

You don't have to write that by hand. `afk rules add` writes it, and the Config tab has a **Route rules** group where you add a rule, fill in its parts and remove it.

```sh
afk rules add "security work goes to Claude" --task security --use claude
afk rules add "client code stays on paid plans" --repo "~/work/acme/**" --never free,local,gateway
afk rules                                   # your rules, and the project's
afk rules test "audit the login flow"       # what the rules do to this task; starts nothing
afk rules set "security work goes to Claude" --use claude,codex
afk rules remove "security work goes to Claude"
```

A rule has two conditions, both optional. A rule with neither always applies.

- `task`: the kinds of task it is for (`coding`, `quick`, `complex`, `review`, `architecture`, `webdev`, `research`, `security`).
- `repo`: a path pattern for the git repository the task runs in (the folder itself outside a repository). `~` is your home directory, `*` and `?` match within one folder name, `[ab]` matches one of the letters in the brackets, and `**` matches any depth, so `~/work/acme/**` covers `~/work/acme` and everything under it. Write `\[` for a bracket that is part of a folder's name (`\\[` when you type it into config.toml yourself, inside double quotes). On Windows `\` separates folders and can't escape, so write `?` in the bracket's place. A pattern AFK can't read is refused when you save it with `afk rules` or the Config tab. One that is already in a file still loads: AFK warns about it, names the rule, and matches the part it can't read as it is written until you fix it.

A `repo` pattern matches the repository by its real path and by the path you reached it through, so a rule for `~/clients/*` holds in `~/clients/acme` whether `acme` is a folder or a symlink to one, and whichever of the two paths you `cd` into. AFK looks up the folders a `*` or `?` covers to find the ones that are symlinks; it doesn't walk what `**` covers, so put the `**` after the folder that is a link. The lookup has a limit (about four thousand folders read, sixty-five thousand entries in them, five hundred links to folders followed). Past it AFK stops looking and takes the rule to apply, because a rule that holds one folder too many shows on the route card and one that quietly stops holding shows nowhere. It says so where the rule is listed: `afk rules test` and `--explain` add "taken to apply" under the rule, and the Why panel marks it. A pattern with fewer wildcards before `**` avoids it. The home directory `~` stands for is taken as a folder, so a bracket or a star in its name is not read as a pattern. On macOS and Windows, where `~/Work/Acme` and `~/work/acme` are the same folder, the pattern matches without regard to case. On Linux it doesn't.

And two effects:

- `use`: only these may take the task.
- `never`: these may not.

Both take a list. Each entry is one of:

| Entry | What it matches |
|---|---|
| a CLI (`claude`, `codex`, `opencode`, `grok`, `agy`, `pi`) | that CLI on its own sign-in. Not a gateway or local model that happens to run through it |
| a pool id (`anthropic-max`, `openai-plus`, ...; `afk pools` lists yours) | every route that draws on that plan, whichever CLI runs it |
| `plan` | a CLI on its own paid sign-in |
| `free` | a vendor's or a CLI's free tier |
| `local` | a model on this machine |
| `gateway` | a model behind a gateway |
| `metered` | an API billed per token |

Every route is in exactly one of the five classes: a local model is `local` and a gateway model is `gateway` whatever they cost.

What a rule can and can't do:

- **Rules only narrow.** They are applied after everything in [who may take the work](#3-who-may-take-the-work), so a rule never brings back a route that was set aside, and `use = ["metered"]` doesn't switch on metered models.
- **AFK never sets a rule aside.** When the rules leave no route, AFK says which rule did it and starts nothing (exit code 4). Failover after a failed run obeys the rules too.
- **A pin obeys them.** `--harness` with `--model` skips the scoring, not your rules. A pinned route is checked as the same thing the router would have offered: a free model is `free`, a model the catalog doesn't list is still on its CLI's own plan, and a CLI on an API key is `metered`. When AFK can't tell what a pinned route would cost, any rule that names a class or a plan stops it, and the message says AFK couldn't tell. That covers a model no list covers on a CLI with no plan of its own (Pi, or OpenCode on anything but its own free models), and OpenCode on another vendor's model, since AFK can't see how OpenCode pays for it. Those CLIs take any provider, so such a model may be local, behind a gateway, free or billed per token. A rule that names the CLI itself still decides it.
- **A CLI on an API key is `metered`**, not `plan`: `never = ["metered"]` keeps Codex out while it bills an API key, and `use = ["plan"]` does too. The same holds for Claude Code with `ANTHROPIC_API_KEY` set and Grok with `XAI_API_KEY` and no saved sign-in ([a CLI on an API key](pools.md#a-cli-on-an-api-key)). Codex is the one CLI AFK asks which of the two it is on. When Codex gives no answer, it is on one of the two and AFK doesn't know which. A rule that would let both through lets it through: `never = ["free", "local", "gateway"]` isn't about Codex either way. A rule that tells the two apart (`use = ["plan"]`, `never = ["metered"]`, `never = ["openai-plus"]`) keeps it out until it answers, and the message says AFK couldn't tell which sign-in it runs on. A rule that names `codex` still decides it. Codex is asked whenever it is installed, including when it keeps its login in the system's keyring and has no `auth.json`. In the other CLIs AFK sees an API key only by the variable that sets it, so a key kept in a CLI's own settings still counts as `plan`.
- **`--repo` adds rules, it never removes one.** The CLI starts in the folder you are in, so that folder's rules hold (its `repo` rules and its own project's) along with those of the project `--repo` names. That is so when both folders are in one repository too.
- **A project can add its own**, in its `.afk/config.json`, and those can only narrow too. This is how a repository says where its code may not go. They hold in every folder below the file: AFK reads the `.afk/config.json` of the folder you are in and of every folder above it, up to the root of the repository. See [what a project can set](../reference/configuration.md#what-a-project-can-set).
- **A pack can bring rules too** ([packs](packs.md)), and they only narrow as well. Yours win over a pack's rule of the same name, and AFK names the pack whenever one of its rules takes a route out.

`--explain` and the Why panel (`?` on the route card) list each rule that applied and how many usable routes it removed. `afk rules test` shows the same for any prompt, along with the rules that didn't apply and why:

```text
$ afk rules test --task security "audit the login flow"
task: security
applies: "security work goes to Claude" (use claude): removed 4 routes
doesn't apply: "client code stays on paid plans" (it is in ~/work/acme/**)
route: claude / opus [effort high]
```

A name in `use` or `never` that AFK doesn't know (a CLI you haven't installed yet, a typo) is saved, and AFK tells you it matches no route. For `use` that means the rule leaves nothing until the name exists.

## Pinning

- `--harness <cli>`: route among that CLI's models only.
- `--model <id>`: use this model. Without `--harness`, AFK looks up which installed CLI serves it; if more than one does, it asks you to choose.
- `--harness` and `--model` together skip the router's scoring and its set-aside plans. Your [route rules](#route-rules) still hold.

## When nothing qualifies

If no model passes the rules, AFK says the router found no usable model for the task and exits with code 4, rather than starting something that would fail or showing made-up numbers. The message names each plan that was set aside and why, for example:

```text
afk: the router found no usable model for this task on claude; anthropic-max is exhausted (100% used, runtime_signal:quota): a run failed with "429 Too Many Requests"; if that was wrong, run: afk pools clear anthropic-max. To use a set-aside plan anyway, pin it with --harness and --model
```

A pool waiting for a sign-in gets the sign-in command instead. Pinning a route with `--harness` and `--model` skips the router, so you can still use a plan AFK thinks is spent.

When your [route rules](#route-rules) are what left nothing, the message names them, and a pin doesn't get around it:

```text
afk: no route is left for this task on claude,codex,opencode,grok,agy,pi: the routes that were usable were removed by the rule "only local here" (6 routes). AFK never sets a rule aside to find a route (afk rules lists them)
```

## Project settings

A project can tune routing in `.afk/config.json` (`--repo <dir>` picks which project). See [configuration](../reference/configuration.md#project-settings).
