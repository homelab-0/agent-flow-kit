# Worktrees

A run that edits files while nobody is watching works in a git worktree of its own. Its changes wait on a branch until you look at them and decide. Your working copy doesn't change in the meantime.

That means a call through an [`afk serve`](serve.md) key that has a folder and a mode that edits (`edits`, `auto` or `yolo`), each side of an [`afk race`](race.md), and every [background run](background.md) (`afk bg`, `afk queue`). In a race or a background run, a run in `edits` on a CLI that has no `edits` mode but has `auto` (Codex) runs in `auto` inside the worktree rather than read-only; OpenCode, with neither, still runs `ask` ([why](permissions.md#edits-in-a-runs-own-worktree)).

A worktree keeps changes out of your working copy. It is not a sandbox. The CLI in it can still read and write anything your user account can, outside the worktree too, and run what its mode allows.

## What happens on a call

1. AFK makes a worktree at `~/.local/state/afk/worktrees/<run>` (or `$XDG_STATE_HOME/afk/worktrees/<run>`). It is on a new branch, `afk/<run>`, and starts from the commit your checkout is on. Only what that commit holds is in it: changes you haven't committed are not, and neither are ignored files such as `.env` or `.claude/settings.local.json`.
2. The CLI runs in the worktree's copy of the key's folder. If the key's folder is a subfolder of the repository, the CLI runs in the same subfolder.
3. When the run ends, AFK looks at what changed against the starting commit. That covers commits the CLI made, changes it didn't commit and new files. Files your `.gitignore` leaves out are left out here too.
   - Nothing changed: the worktree and its branch are removed.
   - Something changed: they stay. The response says where, in the `X-AFK-Worktree` header and as `worktree` in the `afk` object (`{"run": "r-1c04", "worktree": "afk/r-1c04", ...}`). A streamed answer has sent its headers before the run ends, so there only the last chunk's `afk` object carries it. A call that fails after changing files keeps its worktree too, and its error message names the branch. The run record gets `worktree` too.

AFK never commits in a worktree and never stages anything there. It reads the changes through an index of its own. Git hooks don't run for AFK's own git commands, and neither does the repository's fsmonitor. The run can change anything in its worktree, the `.git` file too, so AFK never lets git find the repository from inside it: its commands name the worktree's git folder (recorded when the worktree was made) outright. The patch is made with git's plumbing, so your diff settings (no prefix, less context, a textconv driver) don't change it.

A repository the run makes inside the worktree, or a submodule it fills in, holds changes a patch can't carry. AFK keeps such a worktree, and `afk runs apply` refuses it and names the folder, so you can bring that work over yourself.

A key whose folder isn't in a git checkout, or is in one with no commit yet, runs in the folder itself, as before. A `read-only` key always runs in its folder, since it changes nothing. A key whose folder is in a checkout but not in its last commit (a folder you haven't committed yet, or an ignored one) gets an error: the worktree wouldn't have it. So does a repository with a branch named `afk`, since git can't make `afk/<run>` branches beside it. Git failing for any other reason is an error too, never a reason to edit your folder in place.

A worktree follows your checkout's trust: if `afk trust` covers the checkout, it covers AFK's worktrees of it, for `yolo` and for the project settings (hooks, permission rules) a CLI loads only in a trusted folder.

## Looking at the changes and bringing them in

```sh
afk worktrees                    # runs whose changes are waiting, and how many files
afk runs diff r-1c04             # the changes, as a patch
afk runs apply r-1c04            # bring them into your checkout, uncommitted
afk runs apply r-1c04 --discard  # the same, then remove the worktree and branch
afk runs discard r-1c04          # throw them away
```

`afk worktrees` lists a run that is still going as "still running", and `afk runs` leaves it alone until it ends. AFK keeps a live owner busy however old its worktree is. It checks the owner's process start time as well as its PID, so a PID that another process got after a reboot doesn't keep a crashed run busy. A run whose `afk serve` stopped part way counts as ended. If Git refuses to create a worktree, AFK leaves any existing branch and directory alone. An interrupted Git operation may need manual inspection with `git worktree list`.

`afk runs diff` shows the patch through your pager (`$PAGER`, or `less`) when it writes to a terminal.

Apply is all or nothing. AFK checks the whole patch against your checkout as it is now before writing anything. If one file doesn't apply, because you changed the same lines meanwhile for example, it names the file, says why, and leaves your working copy as it was. You can then open the worktree yourself, or merge its branch, since `afk/<run>` is an ordinary branch.

Binary files apply byte for byte, and symlinks as symlinks.

The control panel shows the same thing. On the Usage tab's run history (`afk status`, then `]` to the runs), a run whose changes are waiting shows its branch, and the following keys act on it: `d` shows the diff, `a` applies it and removes the worktree, and `x` twice discards it. Use `v` to compare a check or `V` to compare and conditionally apply.

`afk worktrees --json` prints each worktree with its repository, branch, starting commit and changed files.

## Compare a check before and after

Use `afk runs prove` on a finished background run, race side or served edit with a retained worktree. A run whose AFK process stopped without settling it counts as finished, as it does for `afk runs diff`. Inspect the patch first. Supply a check you trust that reproduces the failure on the original code. Use an existing regression test or an independent assertion against a command’s output.

```sh
afk runs diff r-1c04
afk runs prove r-1c04 --check "go test ./parser -run TestEscapes" --show-output
afk runs prove r-1c04 --check "go test ./parser -run TestEscapes" --apply
afk runs prove r-1c04 --check "go test ./parser -run TestEscapes" --learn
```

Use [verification-driven routing](routing.md#learn-from-a-verified-fix) to count a repeatable improvement or regression in this checkout. Learning is opt-in. With both flags, verification evidence is saved before attempting to apply the patch. A dirty checkout can still prevent application.

The Runs panel prompts for a command with `v` or `V`. Each invocation freezes the run’s current binary patch, including nonignored new files. AFK exports fresh copies of the base commit and of that commit plus the patch. It runs the same shell command in the corresponding project subdirectory. The default is two pairs with the second order reversed. Use `--repeat 1` through `--repeat 5` and a per-command `--timeout` up to one hour (default ten minutes).

| Verdict | Observation |
|---|---|
| `improved` | The original failed and the patched version passed. |
| `already-passing` | Both passed. This check does not demonstrate a fix. |
| `regressed` | Only the original passed. |
| `still-failing` | Both failed. |
| `unstable` | Identical inputs gave different exit codes across repetitions. |
| `check-modified-files` | A check changed tracked files or added nonignored output. |
| `inconclusive` | The comparison could not finish reliably, for example after a timeout, exit code 126 or higher, or patch drift. |

Only the first two return success, and with `--apply` only a successful application does. Usage errors exit 2. `--apply` requires at least two pairs and an improvement. It rechecks the patch digest, original commit and checkout status, then applies the same checked patch for an uncommitted apply. AFK keeps that patch in memory and hands it to Git directly, so nothing a check leaves running can swap it on disk before the apply. Patches over 64 MiB are refused. It leaves the worktree available. Avoid concurrent edits. Manual `afk runs apply` is unchanged.

**Trust and limits.** Checks can run repository code with your permissions, read files outside the temporary folder and use the network. Only use trusted projects and commands. AFK gives each invocation a new home and temporary directory (on Windows also new `LOCALAPPDATA` and `APPDATA` folders inside it), passes through the executable search path, locale, proxy and certificate settings and essential system variables, and provides no Git metadata or inherited API keys. A proxy address that holds a user name and password reaches the check too. The home and scratch copies are removed afterward, even when a tool left read-only folders in them (Go's module cache does), and when you press Ctrl+C, close the terminal or stop afk. Use a self-contained check. Ignored output and writes outside the copy are outside the comparison. A passing exit code alone cannot tell whether the agent weakened tests, a dependency was unavailable on the baseline, or the result meets the full task. Review the diff and failure reason.

`--json` prints the run, base, SHA-256 hashes of the patch and command, per-side exit codes, elapsed milliseconds, change flags, verdict and apply status. No check command or check output is included. `--show-output` displays the last line of the final 2 KiB per command locally. It may include sensitive output. Neither option saves an approval for later.

## Switching it off

```sh
afk config set serve.worktrees false
```

It is also on the Config tab as `serve.worktrees`. Off, a served call that edits runs in the key's folder directly, as it did before worktrees.
