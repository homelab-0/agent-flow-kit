# Best practices and usage: `afk insights`

`afk insights` checks how your agent CLIs are set up and used against AFK's list of best practices. It also sums AFK's own run records by kind of task, CLI and model. It works only from what AFK already sees: each CLI's files, the project's instruction files, your skills, the MCP servers AFK gives each CLI, and AFK's run records. It never reads a conversation, runs nothing and changes nothing.

```text
$ afk insights
Sub-agents with a model of their own
  Claude Code: 2 sub-agents with no model of their own, so they run on the main session's model (grep, notes)
    ~/.claude/agents/grep.md
    ~/.claude/agents/notes.md
  fix: set model: in the agent's file; afk advise --cli claude says which
  why: A sub-agent with no model runs on the main session's model, often the strongest and most expensive one, even for searching or summarising.
  source: https://code.claude.com/docs/en/sub-agents (checked 2026-12-01)

Runs in the last 30 days, by kind of task
  task    cli     model  runs  avg tokens in/out  solved     follow-ups
  coding  claude  opus   14    41k / 6200         9 of 11 rated  3
  quick   codex   gpt-5  22    unknown            not rated  0
```

Each finding shows what it found, the files or figures it rests on, what to do about it, why it matters, and the source it comes from with the date it was last checked. `afk insights checks` shows only the findings, and `afk insights usage` only the table. `--days <n>` changes how far back the run checks and the table look (30 days by default), `--repo <dir>` picks the project (default: the folder you are in), and `--json` prints [`afk-insights/1`](../reference/json.md#insights-afk-insights1). It is also in the control panel's command palette. With the [assist model](assist.md)'s reasoning slot on, the finding about long instruction files also names `afk assist shorten` for the largest file, which proposes a shorter one as a diff.

## The practices

| Practice | What it checks | AFK's budget |
|---|---|---|
| Instruction files every session loads | each CLI's global instruction file plus the project's files it reads, together | 20,000 bytes or 300 lines |
| The project's instructions reach every CLI | a CLI that reads none of the project's files, leaves the shared one out, or has an old copy ([afk instructions](instructions.md)) | |
| Sub-agents with a model of their own | agent files with no `model:` (or `inherit`), for a CLI whose module knows how a sub-agent gets its model | |
| Short skill descriptions | AFK's central skills whose description is long; a description is loaded into every session | 500 characters |
| MCP servers each CLI loads | the MCP servers in each CLI's config that AFK manages or knows of | 10 servers |
| Permissions loosened for every session | a declared setting such as `bypassPermissions` or `approval_policy = "never"` in a CLI's global settings | |
| Quick work at high effort | quick runs at `xhigh` or `max` effort, from AFK's run records | 3 runs in the period |
| Runs billed beyond the plan | runs on an API key or on extra usage, from AFK's run records | |

The budgets are AFK's own defaults, not a vendor's numbers. The list lives in AFK as data (`internal/insights/practices.toml`), and each practice names the check it runs, so a practice can be added or retuned without new code.

## The usage table

For each kind of task, CLI and model in the period:

- **runs**: how many runs AFK started.
- **avg tokens in/out**: the average per run, over the runs whose CLI reported tokens. It says how many runs that is when some didn't report. A CLI that reported none shows `unknown`, never an estimate.
- **solved**: the runs you rated solved, out of those you rated.
- **follow-ups**: runs that carried on a conversation.

## What it doesn't do yet

- Read practices from a pack, pinned in `afk.lock`, so they update without an AFK release.
- Apply a fix for you and then check whether the measure improved.
- Look at CLIs you use outside AFK. That needs their local transcripts, and it will come later as a switch per CLI that is off by default and keeps only counts.
- Say which MCP servers your runs never call. AFK's run records don't hold tool calls yet.
