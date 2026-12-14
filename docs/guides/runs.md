# Run records and receipts

Every task run inside AFK, every session started from the route card, and every call [`afk serve`](serve.md) runs is recorded, so you can see later what ran, where, and how it went.

## Where

`~/.local/state/afk/runs/<id>.json` (or `$XDG_STATE_HOME/afk/runs/`, or `runs/` in `AFK_STATE_DIR`). The id is reserved when the session starts and shown on the launch line.

## What's in a record

Schema `afk-run/1`:

| Field | Meaning |
|---|---|
| `schema` | `afk-run/1` |
| `id` | the run id |
| `started_at`, `ended_at`, `duration_s` | when it ran |
| `where` | where it ran: `here`, `serve` for a call answered by [`afk serve`](serve.md), `race` for a side of an [`afk race`](race.md), `second` for a [`/second`](route-card.md#a-second-opinion) review, `mcp` for a run [`afk mcp serve`](mcp-serve.md) started from another CLI, `acp` for a turn sent from an editor through [`afk acp`](acp.md), `bg` for a [background run](background.md), or `assist` for a job the [assist model](assist.md) ran on a plan |
| `key` | for a served call, the name of the API key it came in with |
| `route` | the full route that was launched; a gateway address keeps its host but loses any user info |
| `exit` | the CLI's exit code; 130 for a turn you stopped inside AFK, which is saved when it is part of a conversation |
| `pool_before`, `pool_after` | the pool's headroom (%) when the card opened and after the session |
| `files_changed`, `commits` | in a git repository: files changed and commits made during the session |
| `outcome` | your answer: `solved`, `partly`, `wrong-pick`, or `null` when skipped. Ratings feed back into routing, and so do the other signals here: see [your runs](routing.md#your-runs) |
| `session` | the CLI's own id for the session, when it reported one (absent otherwise). A follow-up you stopped before the CLI reported its id keeps the id of the conversation it was sent into. `/open` in AFK reopens it, and so does the CLI itself, for example `codex resume <id>` |
| `conversation`, `turn` | for a run that is part of a [conversation](route-card.md#conversations): the id of the first run saved for it, and this run's number among the ones saved (the first is 1). A turn whose record could not be written leaves no gap. Absent for a run on its own, and for every run while `session.follow` is off |
| `worktree` | for a run that worked in a [worktree](worktrees.md) of its own and changed something: the branch its changes wait on (`afk/<id>`). It stays in the record after you apply or discard them. Absent otherwise |
| `race` | for a side of an [`afk race`](race.md): the race id, which side (`a` or `b`), the other side's run id, the check command's exit status, and once you chose, `kept` (`true` on the side you kept). Absent otherwise |
| `reviews` | for a `/second` review: the id of the run whose answer it reviewed. Absent otherwise |
| `prompt_hash` | for a run in AFK, a session you opened, or a race side, when the task is 16 characters or more: `sha256:` and the first 32 hex digits of the SHA-256 of the task, with white space trimmed at either end. AFK uses it to see the [same task sent again](routing.md#your-runs) on another route. The whole task is not kept |
| `title` | for a run in AFK, a background run or a race side: the task's first line that isn't blank, with its spaces squeezed, cut to 80 characters (an ellipsis marks the cut). It is what lists of runs show the run as. Absent when `runs.titles` is off, for served calls, MCP and ACP runs, and for records written before this field existed |
| `pick`, `passed_over` | for a session you launched from the route card: `pick` is `afk` when you launched AFK's own pick, `yours` when you picked another row; then `passed_over` names AFK's pick (`harness`, and `model`, the canonical model id when there is one). Absent for a run with no card, a card with one row, a pick you pinned (`--harness`, `--model` or `/model`), and AFK's row at an effort you changed |
| `headless` | `true` for a run in AFK that AFK ran itself and read the answer of; its exit status is a [signal](routing.md#your-runs). Absent for a session AFK handed the terminal to, whose exit status is however you left the CLI, and for records written before this field existed, so neither counts |
| `tokens` | the tokens the CLI reported for the run (`input`, `output`), when it reported them. Today served calls record them. Absent otherwise. The [plan report](report.md) adds them up |
| `link`, `rolled_from` | for a conversation AFK [rolled over](route-card.md#starting-afresh-when-the-session-fills) from a full session: its place in the chain (2 for the first fresh session) on each of its runs, and, on its first run, the last run of the session it carries on. Absent otherwise |
| `dir` | the folder the run ran in, which is where its CLI keeps the session |
| `context` | how full the session's context window was when the run ended, as the CLI reported it: `used` (tokens), `window` (`null` when the CLI reported no window size), `source` (`claude stream` or `codex session file`) and `compactions` (how many times the CLI has compacted the session so far). Absent when the CLI reported nothing. See [context and compaction](route-card.md#context-and-compaction) |
| `checkpoint_sha256`, `resumed_from` | digest of a [private checkpoint](resume.md) when saved, and the source run on the first resumed turn. The digest remains after forgetting a note. |
| `handoff` | for the first turn of a conversation moved with [`/switch`](route-card.md#moving-a-conversation-to-another-cli): the path of the handoff note it was sent after. Absent otherwise |

Values AFK couldn't know are `null`, never zero.

One-shot runs (`-p`) are not recorded.

## Following a run

A run in AFK, a [background run](background.md) and each side of an [`afk race`](race.md) also keep what they do as they do it: a line for the run starting, the route each attempt runs on, the session the CLI names, each tool call and file change its CLI reports, the tokens and context it reports, and how the run ended.

```
afk runs follow r-7f3c     # live, until the run ends
afk runs events r-7f3c     # all at once, for a run that is over
afk runs events r-7f3c --json
```

```
15:12:04  started (bg)
15:12:04  on claude / opus
15:12:31  ✓ Grep  gateway in internal/config
15:16:52  ✓ edit  internal/config/gateways.go
15:19:02  ✗ Bash  go test ./internal/config/...
15:22:40  done
```

A tool call shows once it ends (✓ or ✗); a file change shows when it happens. `follow` on a background run that is still queued waits for it to start. While a run goes on, the process running it holds a lock on `events/<run>.lock`. If that process was killed before it could write how the run ended, `follow` stops about ten seconds later and exits 1, as it does when a run's events are removed because it keeps no record.

The events are in `~/.local/state/afk/events/<id>.ndjson`, one JSON object a line (schema `afk-event/1`, see [JSON output](../reference/json.md#run-events-afk-event1)), readable only by you. They hold what the CLI's stream said each step was about (the command, the path, the query), cut to one line, with keys hidden as everywhere else AFK passes a CLI's output on. They never hold the task or the answer. A file stops growing at 4 MB, keeping the run's end, and goes 30 days after its last change; the run record stays.

A session AFK hands the terminal to (the route card's open) reports nothing to AFK while it runs, so it has no events. Nor do one-shot runs (`-p`), served calls, MCP runs and ACP turns.

## Task titles

With `runs.titles` on (the default), a run's record keeps the first line of its task, up to 80 characters, so a list of runs says what each was for. It stays in AFK's state folder on this machine, like the rest of the record. Switch it off on the Config tab (Conversations, "Keep each task's first line") or with `afk config set runs.titles false`; records then keep only the hash. A background run's job file keeps its whole prompt either way, as `afk bg show` needs it.

## Planned

- `afk runs` to list and show records. Today `afk runs` follows a run and handles its [worktree](worktrees.md): `follow`, `events`, `diff`, `apply` and `discard`.
