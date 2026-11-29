# Worktrees

A run that edits files while nobody is watching works in a git worktree of its own. Its changes wait on a branch until you look at them and decide. Your working copy doesn't change in the meantime.

Today that means a call through an [`afk serve`](serve.md) key that has a folder and a mode that edits (`edits`, `auto` or `yolo`). Races and background runs will use the same worktrees when they ship ([roadmap](../roadmap.md)).

A worktree keeps changes out of your working copy. It is not a sandbox. The CLI in it can still read and write anything your user account can, outside the worktree too, and run what its mode allows.

## What happens on a call

1. AFK makes a worktree at `~/.local/state/afk/worktrees/<run>` (or `$XDG_STATE_HOME/afk/worktrees/<run>`). It is on a new branch, `afk/<run>`, and starts from the commit your checkout is on. Changes you haven't committed are not in it.
2. The CLI runs in the worktree's copy of the key's folder. If the key's folder is a subfolder of the repository, the CLI runs in the same subfolder.
3. When the run ends, AFK looks at what changed against the starting commit. That covers commits the CLI made, changes it didn't commit and new files. Files your `.gitignore` leaves out are left out here too.
   - Nothing changed: the worktree and its branch are removed.
   - Something changed: they stay. The response says where, in the `X-AFK-Worktree` header and as `worktree` in the `afk` object (`{"run": "r-1c04", "worktree": "afk/r-1c04", ...}`). The run record gets `worktree` too.

AFK never commits in a worktree and never stages anything there. It reads the changes through an index of its own. Git hooks don't run for AFK's own git commands, and neither does the repository's fsmonitor.

A key whose folder isn't in a git checkout, or is in one with no commit yet, runs in the folder itself, as before. A `read-only` key always runs in its folder, since it changes nothing.

`yolo` in a worktree follows your checkout's trust: if `afk trust` covers the checkout, it covers AFK's worktrees of it.

## Looking at the changes and bringing them in

```sh
afk worktrees                    # runs whose changes are waiting, and how many files
afk runs diff r-1c04             # the changes, as a patch
afk runs apply r-1c04            # bring them into your checkout, uncommitted
afk runs apply r-1c04 --discard  # the same, then remove the worktree and branch
afk runs discard r-1c04          # throw them away
```

Apply is all or nothing. AFK checks the whole patch against your checkout as it is now before writing anything. If one file doesn't apply, because you changed the same lines meanwhile for example, it names the file, says why, and leaves your working copy as it was. You can then open the worktree yourself, or merge its branch, since `afk/<run>` is an ordinary branch.

Binary files apply byte for byte.

The control panel shows the same thing. On the Usage tab's run history (`afk status`, then `]` to the runs), a run whose changes are waiting shows its branch, and three keys act on it: `d` shows the diff, `a` applies it and removes the worktree, and `x` twice discards it.

`afk worktrees --json` prints each worktree with its repository, branch, starting commit and changed files.

## Switching it off

```sh
afk config set serve.worktrees false
```

It is also on the Config tab as `serve.worktrees`. Off, a served call that edits runs in the key's folder directly, as it did before worktrees.
