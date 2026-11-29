# The plan report

`afk report` looks back over a month on your plans: how much you ran on each, how much of each window was used by the time it reset, and the plans you barely touched.

```sh
afk report                    # this month
afk report --month 2026-10
afk report --json             # schema afk-report/1
```

```text
Your plans in November 2026

claude-plan (Max)
  runs      42, 6h 12m
  weekly    Nov 8 09:00 71% used
            Nov 15 09:00 unknown (last reading 3d 0h before)
  5-hour    31 reset this month; 18 read within an hour of the reset: 44% used on average, 6 under 20%; 13 unknown
  tokens    1.2M in, 80k out, reported for 12 of 42 runs

grok-plan
  runs      0, 0s
  weekly    Nov 20 00:00 8% used

Barely touched
  grok-plan: its weekly windows were 8% used on average at their reset

No price comparison: the benchmark catalog has no list prices yet.
```

## What each line says

- **runs**: the [run records](runs.md) that ended this month on the plan: runs in AFK, sessions you opened, served calls, race sides and `/second` reviews, with their total time. One-shot runs (`-p`) leave no record, so they aren't counted.
- **weekly** and **5-hour**: each window of the plan that reset this month and before now. The figure is the share used at the last reading AFK has before the reset, and only when that reading was close to it: within 12 hours for a weekly window, within an hour for a 5-hour one. Otherwise the window says `unknown`, with how long before the reset the last reading was. AFK never fills in a figure the CLI didn't report. Weekly windows are listed one by one; 5-hour windows are summed up.
- **tokens**: the tokens the CLI reported, added up, and for how many of the runs. Today only served calls record them. A plan whose runs reported none says `not reported`.
- **Barely touched**: a plan whose weekly windows, read near their reset, were under 25% used on average, or a plan AFK had readings for but no runs on.

There is no price comparison yet. The roadmap's version compares only models whose list price is in the catalog and whose tokens were reported, labelled as list price, and the catalog has no list prices so far.

## Where the readings come from

Every time AFK reads usage (the route card, `afk status`, `afk pools`, routing a task), it adds each window the plan's CLI reported to `~/.local/state/afk/usage-history.ndjson` (`$XDG_STATE_HOME/afk` when that is set), one line per reading, with the share used, the reset time and when the CLI reported it. The same reading isn't added twice. Only measured readings are kept: a plan whose CLI reports no usage has none, and its windows are `unknown`.

When the file passes 8 MB it is moved to `usage-history.ndjson.1`, replacing the one before, and a new one starts. The report reads both. It only knows the months since AFK started keeping readings, and a window AFK never read near its reset stays `unknown`. If you run AFK rarely, more windows will be unknown.

Each line of the file is one JSON object, schema `afk-usage-reading/1`:

| Field | Meaning |
|---|---|
| `pool` | the entitlement pool (`claude-plan`, `codex-plan`, ...) |
| `plan` | the plan name the CLI reported with the reading, when it did |
| `window` | `5h` or `weekly` |
| `used_pct` | the share of the window used |
| `resets_at` | when the window resets |
| `observed_at` | when the CLI reported the figure |

Delete the file to forget the history; AFK starts a new one at the next reading.
