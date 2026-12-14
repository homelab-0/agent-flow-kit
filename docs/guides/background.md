# Background runs: `afk bg` and `afk queue`

`afk bg "<prompt>"` sends a task off to run on its own and comes back at once, so you can keep working. AFK routes it the way it routes any task, and the CLI runs headless in a git worktree of its own. Your working copy is untouched until you bring the changes in.

```sh
afk bg "update the changelog for the 0.8 release"
afk bg list
afk bg show r-1c04
afk runs apply r-1c04
```

## Starting one

`afk bg [options] "<prompt>"` takes the same choices as a one-shot run:

| Option | |
|---|---|
| `--mode <mode>` | the [permission mode](permissions.md) (default `edits`, or the repository's own `permissions.default` when that is stricter; in `edits`, a CLI that has no `edits` mode but has `auto`, such as Codex, runs in `auto` inside the run's worktree, [why](permissions.md#edits-in-a-runs-own-worktree); other modes never step up) |
| `--task <kind>` | the kind of task, as for `afk --task` |
| `--harness <cli>`, `--model <model>` | run it on this CLI, and this model |
| `--effort <level>` | `low`, `medium` or `high` |

The run starts from your checkout's last commit, in a worktree on `afk/<run>`, as a served edit or a race side does ([worktrees](worktrees.md)). A folder outside a git checkout, or a checkout with no commit yet, is refused at once.

## Watching them

| Command | |
|---|---|
| `afk bg list [--json]` | every background run, newest first: queued, running, done, failed or stopped, its route and how many files it changed, and why a queued one is waiting |
| `afk bg show <run> [--json]` | one run: what you asked, its answer or its error, and the files it changed |
| `afk bg stop <run>` | stop one that is queued or running; it ends as stopped within a second or so |
| `afk bg remove <run>` | forget one that has ended |

`afk runs follow <run>` shows what the run does while it runs, each tool call and file change as its CLI reports it ([following a run](runs.md#following-a-run)). `afk attach <run>` opens the run's session in its CLI's own screen, in its worktree, once it ends ([sessions](sessions.md)).

Its changes wait on its branch. `afk runs diff <run>` shows them, `afk runs apply <run>` brings them into your checkout as uncommitted changes, and `afk runs discard <run>` removes them. Removing a run from `afk bg` leaves its branch as it is.

## Recover a patch

If a job runs out of quota halfway through a fix, review its work with `afk runs diff r-1c04`. Press **R** on that background run in the Runs panel, or use `afk runs recover r-1c04` in a terminal. Choose a CLI, enter a new instruction and confirm. AFK keeps both worktrees so you can compare the results. Apply only the final patch you want. It includes the original changes.

For scripts, preview first. This step uses Git and makes no model calls.

```sh
afk runs recover r-1c04 --harness codex --auto --json
```

After reviewing the patch, use the full `patch_sha256` from that preview.

```sh
afk runs recover r-1c04 --harness codex --auto --start "$PATCH_SHA256" \
  --prompt "Finish the parser fix and run the escaping tests"
```

- The original job must have started and ended, with its background entry, run history and worktree still present. AFK accepts done, failed and stopped jobs. A lost supervisor alone cannot confirm a stop.
- AFK copies the Git patch from the original base commit, including committed edits, deletions and non-ignored new files. It leaves behind ignored files, staging state and session history. The checkout must still be at that base. Empty patches, nested repository changes and patches over 64 MiB are refused.
- The destination CLI can read the repository and patch, including any secrets or instructions in those files. Check them before confirming. A worktree provides no sandbox. AFK supplies the fresh prompt without forwarding the old conversation, answer or login.
- The default ceiling is `edits`, or the source's stricter requested mode. Codex needs `--auto` to write. That option explicitly allows automatic execution for this copy when the original job requested at least `edits`. Project settings can tighten permissions. Recovery never requests `yolo`.
- AFK queues one CLI under normal plan limits and verifies the copied patch again before launch. It requires a route classified as that CLI's own subscription. API keys, extra usage, gateway routes and local models are excluded. If AFK reports an older supervisor, let its work finish and restart any persistent AFK host on the updated version.

Use `afk bg show <new-run>` to check progress, then `afk runs task <new-run>` for the chain and `afk runs prove <new-run> --check "your trusted check"` for the combined patch.

## Plan limits

Every background run, from `afk bg` or `afk queue`, keeps to one set of limits for each plan. They are in `config.toml` under `[limits.plan]`, and on the Config tab under Background runs:

| Setting | Default | |
|---|---|---|
| `limits.plan.concurrent` | 1 | how many background runs go on one plan at once |
| `limits.plan.per_hour` | 30 | how many start on one plan in an hour |
| `limits.plan.reserve` | 30 | the share of each of the plan's windows, in percent, left for you |

0 turns a limit off. Only your own `config.toml` sets them, never a repository's `.afk/config.json`.

Before a run starts, the supervisor checks every plan. A plan that has no room is left out of the run's route, so the run goes to the next best plan, a gateway or a local model. When nothing is left, the run waits, and `afk bg list`, `afk bg show` and `afk queue` say why:

```text
r-1c05  queued   claude  write the release notes for v2
  waiting: no plan has room: claude has 1 background run running (limits.plan.concurrent is 1)
```

A run pinned with `--harness` and `--model` to a plan that has no room waits for that plan. Once a run starts it stays on the plan it was counted against: a retry after a failure may take another model on that plan, or a gateway or local model, but never another plan.

The reserve is checked against the figure each plan's own CLI reported, the one the Usage tab shows. AFK never estimates one. When a plan's CLI reports no figure, AFK can't tell how full it is, so only the other two limits hold for it. A window that has reset since its figure was read doesn't count.

## Shared plan limits

To apply the same concurrency and hourly start ceilings across AFK's headless clients on one machine, enable **Share plan limits** in the Config tab or use:

```sh
afk config set limits.plan.shared true
afk queue slots
```

The default is off. All participating processes must use this version, the same owner configuration and the same local state directory. Finish current jobs and restart long-running AFK processes after upgrading. Admission begins with the first attempt under this setting. It cannot count older runs retroactively.

- Each plan has its own shared counters. They cover AFK's headless CLI launches from the composer, print, background queue, race sides, MCP, ACP and the model API. Two separate clients cannot reserve the last slot together. A retry is a new attempt. A CLI that never starts gives its reservation back.
- A queue check, and the routing of any unpinned run (composer, print, MCP, the model API), leaves a busy plan out before picking a route, so the run takes another plan when one has room. A run pinned to one CLI keeps its pick. Capacity is checked again at dispatch. If another client took the last slot, that attempt stops with a local refusal. AFK does not mark the vendor down or send the task to a different account. A served request refused before streaming returns HTTP 429.
- Background jobs still use their own queue limits, including `limits.plan.reserve`. That percentage does **not** apply to other clients. API key and MCP limits still apply independently. These counters measure starts and simultaneous processes, not usage inside a CLI. Direct `afk/agent` calls, local models, gateways, vendor sessions opened directly and other machines are outside this shared plan count.
- `plan-attempts.json` under AFK's state directory holds IDs, plan pools, start times, AFK owner PIDs and each owner's process start time. Its lock protects updates; a finished attempt keeps trying to record itself for up to 45 seconds, past the point where a lock left by a killed writer counts as stale. Unreadable history blocks new plan starts. Closed attempts expire after one hour, and a start stamped more than five minutes in the future (a clock that ran ahead) no longer counts toward the hour. Active ones remain until settled, even after a crash.

If a slot appears stuck, inspect `afk queue slots --json`. A dead AFK owner does not prove its child CLI has stopped. Once you have checked both, use `afk queue release <id> --confirmed-stopped` with the exact slot ID. This refuses a live owner and preserves the hourly charge. AFK compares the owner's process start time, so a PID reused after a reboot reads as "owner gone" and can be released. It never stops a process or retries work.

## Queuing a task: `afk queue`

`afk queue add "<prompt>"` queues a task as a background run, with `afk bg`'s options. It starts as soon as a plan has room for it.

`afk queue add --when reset "<prompt>"` waits for a plan's window that is about to reset with quota unused, and runs there, so quota that would go to waste does some work. "About to reset" is `alerts.unused_within` before a reset the plan's CLI reported (6 hours by default; for a window the CLI names, never more than its last quarter, so 75 minutes of a 5-hour window). The plan must still have room under the limits. A plan whose CLI doesn't report when its window resets is never taken to be about to reset.

`afk queue` (or `afk queue list [--json]`, schema `afk-queue/1`) lists the runs still waiting to start, and why each one waits. A queued task is a background run like any other: `afk bg show`, `stop` and `remove` work on it.

## How it works

`afk bg` makes the run's worktree and writes the job to `~/.local/state/afk/bg/<run>.json`, then starts the supervisor when none is running. The supervisor is a small `afk` process, detached from your terminal, that runs each job and writes how it went. Closing AFK or the terminal doesn't stop it. When it has nothing left to do it ends, and the next `afk bg` starts it again. Only one runs at a time: it holds a lock the system lets go of when it ends, however it ends. Its own log, of AFK's notes and never the runs' output, is `~/.local/state/afk/bg/supervisor.log`. While [`afk host`](host.md) runs, it is the supervisor: it stays, takes each job the moment it is queued, and runs with the environment it was started with.

- Runs start as soon as the supervisor sees them and a plan has room for them (above). A waiting run is checked again when another run ends, and every 30 seconds; the supervisor stays while one waits.
- The supervisor runs with the environment of the `afk bg` command that started it (`afk bg list` and `show` start it too when a run is waiting): its `PATH`, and any API key or `AFK_*` setting set there. A run queued from another shell while it is running gets that same environment, not the new shell's.
- While a run is queued or running, `afk runs apply` and `discard` leave its worktree alone.

- Each run is recorded like any other ([run records](runs.md)), with `where: "bg"`, and fires the `run.start` and `run.end` [hooks](hooks.md).
- A run may go on for two hours. One that passes it is stopped and shown as failed.
- If the supervisor itself is killed, its runs are shown as failed: AFK doesn't guess how far they got. Their worktrees are left as they are, since a CLI can outlive a supervisor that was killed and still be working there; `afk runs diff` and `discard` deal with them once you know it has stopped. A run stopped before it started leaves no worktree and no record.
- The job file holds your prompt and the run's answer, so you can read them later. It is private to you (mode 0600) and stays until you `afk bg remove` the run.

A worktree keeps changes out of your working copy. It is not a sandbox: the CLI in it can still read and write anything you can.

## Not there yet

These are on the [roadmap](../roadmap.md#background-runs):

- The Runs view and `ctrl+b` in AFK's own screen.
- A run that waits as "needs you" for a permission. Today each CLI runs headless in a mode it can honour without asking, as in `afk -p`.
