# Sessions: `afk sessions` and `afk attach`

Every CLI session AFK starts can be found and opened again: the turns you run in AFK, background runs and race sides. AFK lists them from its [run records](runs.md) and its [background runs](background.md), one row for each session a CLI named.

```text
$ afk sessions
  #   ID       CLI / MODEL              STATE    LAST  TURNS CONTEXT            FOLDER
  1   r-1c06   claude                   running  2m    0     –                  ~/.local/state/afk/worktrees/r-1c06  · update the changelog
  2   r-51c3   claude / sonnet          idle     14m   3     4% of 1M           ~/src/app  (fresh session 2, from r-51c2)
  3   r-51c2   claude / sonnet          idle     1h    6     71% of 1M          ~/src/app
  4   r-da10   codex / gpt-6.1-sol      idle     3h    2     4% of 475k         ~/src/app

afk attach <#> opens one in its CLI's own screen.
```

| Column | |
|---|---|
| `ID` | AFK's id for the session: the run its conversation began with, or its only run |
| `STATE` | `idle`, or `queued` or `running` for a background run that hasn't ended |
| `LAST` | how long ago its last run ended |
| `TURNS` | how many runs it has had |
| `CONTEXT` | how full its window was after its last run, by its CLI's own figures ([context and compaction](route-card.md#context-and-compaction)); `unknown` when the CLI reported nothing |
| `FOLDER` | the folder it ran in, where the CLI keeps it: your checkout, or a run's worktree |

A session that [rolled over](route-card.md#starting-afresh-when-the-session-fills) says which link of the chain it is and the run it came from. A background run shows the first line of its task.

`afk sessions` shows the 20 most recent; `--all` shows every one, and `--json` prints them (schema `afk-sessions/1`: `id`, `cli`, `session`, `model`, `via` (`sign-in`, `gateway` or `local`), `dir`, `where`, `state`, `turns`, `runs`, `started`, `last`, `context`, `link`, `rolled_from`, `worktree`, `prompt`).

## Opening one

`afk attach <session>` hands the terminal to the session's CLI, reopened on it (`claude --resume <id>`, `codex resume <id>`, `grok --resume <id>`, `agy --resume <id>`), in the folder it ran in. Exit the CLI to come back. `<session>` is its number in the list (as `afk sessions` shows it now), its id, the id of any of its runs, or the CLI's own session id (or six or more characters of its start).

- It opens with the environment a launch of that route gets, so Claude Code's auto-compaction stays off (`session.no_compact`).
- A background run that is still queued or running is waited for, and opened when it ends. ctrl+c stops waiting and leaves the run going. A running turn has no screen to attach to: it runs headless.
- A run's worktree goes when its changes are applied or discarded, and at once when it changed nothing. The session is then opened from the checkout a background run started from (from the folder you are in, for a race side), and AFK says so: Claude Code and Codex find a session by its id from any folder (checked on Claude Code 2.1.334 and Codex 0.173.0).
- A gateway or local session can't be reopened yet, nor can a session a CLI named no id for.

In AFK, `/sessions` prints the same list under your prompt, and `/open <#>` opens the session with that number in that list, even if other sessions have run since, as `/open` opens the last run's. When you come back, the line above the input shows the conversation as it is now ([after `/open`](route-card.md#context-and-compaction)).

Sessions opened from the route card (`ctrl+o`) aren't listed: AFK doesn't learn the id the CLI gives them.
