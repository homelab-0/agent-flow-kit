# Account safety report: `afk safety`

`afk safety` shows, for each subscription plan, how it was used through AFK and what can reach it besides you. Three lines are patterns of use that vendors are known to look at: how many sessions ran at once, in which hours there was traffic, and how much ran with nobody at the keyboard. Two are what AFK itself exposes: which of its API keys can run the plan, and whether `afk serve` can be reached from other machines. It works from AFK's own run records, its keys and its settings. Nothing runs, nothing is sent anywhere, and none of your settings, keys or run records change.

```text
$ afk safety
Account safety: AFK's own runs over the last 30 days

Claude Code (anthropic-max), 217 runs
  policy: https://code.claude.com/docs/en/legal-and-compliance (link checked 2026-12-04)
  sessions at once    worth a look      6 at most, on 2026-12-01 10:05
                                          AFK's line is 4 at once
  hours with traffic  fine              9 hours of a day's 24 at most (2026-11-30), 5 hours in a row at most
                                          hours of the day with runs: 08-17, 21
  unattended runs     fine              12 of 217 runs (9 in the background, 3 through keys), 4 in a day at most (2026-12-04)
                                          key gateway: 3 runs
  keys                fine              1 key can run this plan, each with every limit set
                                          gateway (router key): 10 /min · 500 /day · 2 at once
  network address     fine              afk serve is set to listen on 127.0.0.1:8484, a loopback address

Codex CLI (openai-plus), no runs
  policy: https://openai.com/policies/terms-of-use/ (link checked 2026-12-04)
  runs                nothing to go on  AFK recorded no runs on this plan in the last 30 days
  ...
```

`--days <n>` changes how far back it looks (30 days by default) and `--json` prints [`afk-safety/1`](../reference/json.md#safety-afk-safety1). It is also in the control panel's command palette (`ctrl+p`, then type "safety"). The command exits with 0 when it wrote the report, whatever the lines read, with 1 when it couldn't write it, and with 2 for an argument it doesn't take.

## What a line reads

A line reads `fine`, `worth a look` or `nothing to go on`. It never reads "safe", and `fine` doesn't mean it. No vendor publishes the thresholds it acts on, so AFK can't know them. The lines between `fine` and `worth a look` are AFK's own, the report prints them, and `fine` means only that a figure is at or under AFK's line.

A line reads `nothing to go on` when AFK can't tell: it recorded no runs on the plan in the period, or it couldn't read its settings, its keys, `afk serve`'s state file or one of the period's run records. A run record AFK can't open may belong to any plan, so a count that came out at or under the line reads `nothing to go on` on every plan, with the figure it did reach. A record it can open but can't place in time does the same on the plan it names. A count already over the line still reads `worth a look`. Such a plan's heading says "runs AFK could read", and what AFK couldn't read is listed at the end of the report.

`worth a look` is not a warning that something will happen to the account, and AFK doesn't stop anything on the strength of it. It marks the figures to look at first.

## The lines

| Line | What it counts | Reads `worth a look` when |
|---|---|---|
| sessions at once | the most runs on the plan under way at the same moment | more than 4 |
| hours with traffic | the most hours of one day with runs, and the most hours in a row | more than 16, either way |
| unattended runs | background runs (`afk bg`, `afk queue`) and calls through AFK's keys (`afk serve`) | more than 200 in one day |
| keys | the active keys that can run the plan, with their limits | one of them has a limit turned off |
| network address | where `afk serve` listens | other machines can reach it while a key can run the plan |

Why these numbers: four sessions is a few terminals' worth of work for one person; a day with traffic in more than 16 hours has no stretch long enough to sleep in; and 200 a day is the limit a new harness key starts with ([limits](serve.md#limits)). They are AFK's own lines and nothing more.

Some detail on each:

- **Sessions at once.** Run records keep their times to the second, so two runs count as at once only when the records say for certain that they overlapped. Quick calls one after another in the same second don't. A run that began before the period counts as under way from the period's first second.
- **Hours with traffic.** Hours are clock hours in this machine's time zone, also across a change of the clocks. A run AFK ran itself counts in every hour it ran. A session you worked in yourself (AFK handed the terminal to the CLI) counts for the hour it began, because AFK can't see when anything was sent in it.
- **Unattended runs.** Runs that came from another tool with AFK inside it (an editor over [ACP](acp.md), an agent over [MCP](mcp-serve.md)) are listed beside the figure and not counted in it: AFK can't tell whether anyone was driving that tool. Runs through keys are listed by key.
- **Keys.** With `serve.plan_runs` off (the default) no key can run a plan at all, whatever keys exist. With it on, a router key reaches every plan and a harness key its own CLI's. A key with no folder reaches only a CLI that can run with its tools off (Claude Code and Codex). See [using your subscriptions](serve.md#using-your-subscriptions). The line shows what is set up. A call can still be refused when it is made: Codex with its tools off is only run on the version AFK checked, a CLI on an API key bills the key and not the plan, and a key's folder may be gone.
- **Network address.** The line uses `serve.listen`, and, when an `afk serve` is running (in the foreground, the background or inside `afk host`), the address in its state file as well. Either one beyond this machine counts. An address beyond this machine reads `fine` while no key can run the plan. Unless AFK knows that no key can run the plan, a loopback address reads `nothing to go on` when AFK couldn't read the other one: the setting is where the next `afk serve` listens, and a state file AFK can't read may be a server on another address. A loopback address says nothing about a gateway, proxy or tunnel you put in front of it: AFK sees only the address it listens on.

## Which runs are on a plan

A run counts on a plan when its route was one of the plan's own. A run on a model you named (`--model`, a harness key's call, a model picked in an editor over ACP) runs the CLI on its own sign-in, so it counts on that CLI's plan. Runs billed per token (an API key, a pay-per-token gateway, a plan's extra usage), runs through a gateway and runs on local models are not on a plan and are not counted.

## The policy link

Each plan links its vendor's own policy page. That page, and not AFK, says what the plan may be used for, and AFK doesn't summarise it. The link and the day someone last opened it come from the CLI's [manifest](../reference/harness-manifests.md) (`policy_url`, `policy_checked`), so an override can point at another page, such as the terms for your country. An override's link shows its own `policy_checked` day, or none. Grok's link has no day yet: xAI's page could not be fetched when the link was added.

## What it can't see

The report rests on the runs AFK recorded, so it leaves out:

- one-shot runs (`afk -p`), which keep no record
- anything you start in a CLI outside AFK
- a run that hasn't ended yet
- a run on a model you named, on a CLI that has no plan of its own (OpenCode, say)

A plan whose CLI isn't installed, or is turned off in AFK, is left out unless AFK recorded runs on it.
