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
| `prompt_hash` | for a run in AFK, a session you opened, or a race side, when the task is 16 characters or more: `sha256:` and the first 32 hex digits of the SHA-256 of the task, with white space trimmed at either end. AFK uses it to see the [same task sent again](routing.md#your-runs) on another route. The task itself is not kept |
| `pick`, `passed_over` | for a session you launched from the route card: `pick` is `afk` when you launched AFK's own pick, `yours` when you picked another row; then `passed_over` names AFK's pick (`harness`, and `model`, the canonical model id when there is one). Absent for a run with no card, a card with one row, a pick you pinned (`--harness`, `--model` or `/model`), and AFK's row at an effort you changed |
| `headless` | `true` for a run in AFK that AFK ran itself and read the answer of; its exit status is a [signal](routing.md#your-runs). Absent for a session AFK handed the terminal to, whose exit status is however you left the CLI, and for records written before this field existed, so neither counts |
| `tokens` | the tokens the CLI reported for the run (`input`, `output`), when it reported them. Today served calls record them. Absent otherwise. The [plan report](report.md) adds them up |
| `link`, `rolled_from` | for a conversation AFK [rolled over](route-card.md#starting-afresh-when-the-session-fills) from a full session: its place in the chain (2 for the first fresh session) on each of its runs, and, on its first run, the last run of the session it carries on. Absent otherwise |
| `dir` | the folder the run ran in, which is where its CLI keeps the session |
| `context` | how full the session's context window was when the run ended, as the CLI reported it: `used` (tokens), `window` (`null` when the CLI reported no window size), `source` (`claude stream` or `codex session file`) and `compactions` (how many times the CLI has compacted the session so far). Absent when the CLI reported nothing. See [context and compaction](route-card.md#context-and-compaction) |
| `handoff` | for the first turn of a conversation moved with [`/switch`](route-card.md#moving-a-conversation-to-another-cli): the path of the handoff note it was sent after. Absent otherwise |

Values AFK couldn't know are `null`, never zero.

One-shot runs (`-p`) are not recorded.

## Planned

- `afk runs` to list and show records. Today `afk runs` only handles a run's [worktree](worktrees.md): `diff`, `apply` and `discard`.
- `afk ps` and `afk watch` to see sessions that are running now and follow what the CLI is doing, read from its own transcript.
- `afk attach` to open a running session from another terminal, and background runs.
