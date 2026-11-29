# Background runs: `afk bg`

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
| `--mode <mode>` | the [permission mode](permissions.md) (default `edits`) |
| `--task <kind>` | the kind of task, as for `afk --task` |
| `--harness <cli>`, `--model <model>` | run it on this CLI, and this model |
| `--effort <level>` | `low`, `medium` or `high` |

The run starts from your checkout's last commit, in a worktree on `afk/<run>`, as a served edit or a race side does ([worktrees](worktrees.md)). A folder outside a git checkout, or a checkout with no commit yet, is refused at once.

## Watching them

| Command | |
|---|---|
| `afk bg list [--json]` | every background run, newest first: queued, running, done, failed or stopped, its route and how many files it changed |
| `afk bg show <run> [--json]` | one run: what you asked, its answer or its error, and the files it changed |
| `afk bg stop <run>` | stop one that is queued or running; it ends as stopped within a second or so |
| `afk bg remove <run>` | forget one that has ended |

Its changes wait on its branch. `afk runs diff <run>` shows them, `afk runs apply <run>` brings them into your checkout as uncommitted changes, and `afk runs discard <run>` removes them. Removing a run from `afk bg` leaves its branch as it is.

## How it works

`afk bg` makes the run's worktree and writes the job to `~/.local/state/afk/bg/<run>.json`, then starts the supervisor when none is running. The supervisor is a small `afk` process, detached from your terminal, that runs each job and writes how it went. Closing AFK or the terminal doesn't stop it. When it has nothing left to do it ends, and the next `afk bg` starts it again. Only one runs at a time: it holds a lock the system lets go of when it ends, however it ends. Its own log, of AFK's notes and never the runs' output, is `~/.local/state/afk/bg/supervisor.log`.

- Runs start as soon as the supervisor sees them, all at once. Holding them until a plan has room comes with the queue (below).
- The supervisor runs with the environment of the `afk bg` command that started it (`afk bg list` and `show` start it too when a run is waiting): its `PATH`, and any API key or `AFK_*` setting set there. A run queued from another shell while it is running gets that same environment, not the new shell's.
- While a run is queued or running, `afk runs apply` and `discard` leave its worktree alone.

- Each run is recorded like any other ([run records](runs.md)), with `where: "bg"`, and fires the `run.start` and `run.end` [hooks](hooks.md).
- A run may go on for two hours. One that passes it is stopped and shown as failed.
- If the supervisor itself is killed, its runs are shown as failed: AFK doesn't guess how far they got. Their worktrees are left as they are, since a CLI can outlive a supervisor that was killed and still be working there; `afk runs diff` and `discard` deal with them once you know it has stopped. A run stopped before it started leaves no worktree and no record.
- The job file holds your prompt and the run's answer, so you can read them later. It is private to you (mode 0600) and stays until you `afk bg remove` the run.

A worktree keeps changes out of your working copy. It is not a sandbox: the CLI in it can still read and write anything you can.

## Not there yet

These are on the [roadmap](../roadmap.md#background-runs):

- `afk queue add`, which holds a task until a plan has room, and the per-plan limits on unattended runs (`limits.plan.*`).
- The Runs view and `ctrl+b` in AFK's own screen.
- A run that waits as "needs you" for a permission. Today each CLI runs headless in a mode it can honour without asking, as in `afk -p`.
