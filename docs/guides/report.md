# The plan report

`afk report` looks back over a month on your plans: how much you ran on each, how much of each window was used by the time it reset, and the plans you barely touched.

```sh
afk report                    # this month
afk report --month 2026-10
afk report --json             # schema afk-report/1
```

```text
Your plans in November 2026

anthropic-max
  runs      42, 6h 12m
  weekly    Nov 8 09:00 71% used
            Nov 15 09:00 unknown (last reading 3d 0h before)
  5-hour    31 seen to reset this month; 18 read within an hour of the reset: 44% used on average, 6 under 20%; 13 unknown
  days      weekly: read on 27, never at the limit
  days      5-hour: read on 27, at the limit on 2
  tokens    1.2M in, 80k out, reported for 12 of 42 runs

xai-grok
  runs      0, 0s
  weekly    Nov 20 00:00 8% used

Not on a plan (API key, extra usage, gateway, local or free model, or a CLI with no plan of its own)
  runs      5, 12m

Barely touched
  xai-grok: its weekly windows were 8% used on average at the last reading before their reset

No price comparison: the benchmark catalog has no list prices yet.
```

Each plan is named by its pool, as `afk pools` names it, with the plan name after it when the CLI reported one.

## What each line says

- **runs**: the [run records](runs.md) that ended this month on the plan's own sign-in: runs in AFK, sessions you opened, served calls, race sides and `/second` reviews, with their total time. One-shot runs (`-p`) leave no record, so they aren't counted. A run on a model you named (`--model`, a harness key's call, a model picked in an editor over ACP) runs the CLI on its own sign-in, so it counts on that CLI's plan. Runs that weren't on a plan (a CLI on an API key, extra usage past the plan's windows, a gateway, a local or free model, or a model you named on a CLI with no plan of its own) are counted on their own line, never as a plan's.
- **weekly** and **5-hour**: each window of the plan AFK saw reset this month, before now. The figure is the share used at the last reading AFK has before the reset, and only when that reading was close to it: within 12 hours for a weekly window, within an hour for a 5-hour one. Otherwise the window says `unknown`, with how long before the reset the last reading was. A window AFK never read at all isn't listed, which is why the 5-hour line says how many were seen. AFK never fills in a figure the CLI didn't report. Readings whose reset times differ by a few minutes (an hour for weekly windows) are one window: two sources of one CLI can round a reset differently. Weekly windows are listed one by one; 5-hour windows are summed up.
- **tokens**: the tokens the CLI reported, added up, and for how many of the runs. Today only served calls record them. A plan whose runs reported none says `not reported`.
- **model**: each limit the plan puts on some of its models alone, such as Claude's weekly Fable limit, read the same way as the plan's windows: `Fable (weekly) Nov 8 09:00 100% used`. It is listed on its own and never counts towards the plan's room, since a plan can have room left while one of its models is at its limit.
- **days**: for each limit, on how many days of the month AFK read it, and on how many of those the day's last reading said it was used up. Unlike the windows above, this counts windows that haven't reset yet, so early in a month a plan has days but no windows (`windows   none reset yet this month`). The web UI's month chart draws the same days, and `--json` lists them under `days`.
- **Barely touched**: a plan whose weekly windows, at the last reading near their reset, were under 25% used on average, or a plan with windows this month but no recorded runs, no weekly figure and no 5-hour window read at 25% or more. Antigravity's windows say `not kept` rather than `unknown`, since AFK leaves its readings out on purpose (see below).

There is no price comparison yet. The roadmap's version compares only models whose list price is in the catalog and whose tokens were reported, labelled as list price, and the catalog has no list prices so far.

## Where the readings come from

Every time AFK reads usage (the route card, `afk status`, `afk pools`, routing a task), it adds each window the plan's CLI reported, and each limit on some models alone, to `~/.local/state/afk/usage-history.ndjson` (`$XDG_STATE_HOME/afk` when that is set to a full path), one line per reading, with the share used, the reset time and when the CLI reported it. A reading already among the last 256 KB of the file isn't added again. Only measured readings are kept: a plan whose CLI reports no usage has none, and its windows are `unknown`. Antigravity's are left out too: its figures are its fullest model group's, and which group that is can change from one reading to the next.

When the file passes 8 MB it is moved to `usage-history.ndjson.1`, replacing the one before, and a new one starts. The report reads both. It only knows the months since AFK started keeping readings, and a window AFK never read near its reset stays `unknown`. If you run AFK rarely, more windows will be unknown.

Each line of the file is one JSON object, schema `afk-usage-reading/1`:

| Field | Meaning |
|---|---|
| `pool` | the entitlement pool (`anthropic-max`, `openai-plus`, `xai-grok`, ...) |
| `plan` | the plan name the CLI reported with the reading, when it did |
| `window` | `5h` or `weekly` (`other` for a model's limit of another length) |
| `limit` | for a limit on some models alone, the models it is on (`Fable`); absent for the plan's own windows |
| `used_pct` | the share of the window used |
| `resets_at` | when the window resets |
| `observed_at` | when the CLI reported the figure |

Delete the file to forget the history; AFK starts a new one at the next reading.
