# Racing two routes

`afk race` gives the same task to two routes from different vendors at the same time. Each side works in a [worktree](worktrees.md) of its own. When both are done you see them side by side and keep one, or neither. Your working copy doesn't change until you choose.

```sh
afk race "add a --since flag to afk report"
afk race --check "go test ./..." "fix the flaky retry test"
afk race --harness claude --harness codex "port the parser to the new API"
```

## Adaptive races

Start with one agent when a focused check can tell you whether you need another attempt. This saves a plan start on the first pass. A two-agent run takes longer because the agents work in sequence.

```sh
afk race --adaptive --check "go test ./parser -run TestEscapes" "Fix escaped delimiters"
```

Use a trusted, repeatable check. AFK runs it twice on the original commit and twice with the first patch, alternating the order in fresh copies. Each invocation has its own `--check-timeout`. The command runs with your privileges. A stable nonzero exit can also mean a broken test environment. Check your command before preapproving another start.

| First result | What happens |
|---|---|
| `improved` or `already-passing` | Stop. The latter means the check already passed on the base. |
| `still-failing` or `regressed` after a successful CLI run | Offer a second agent if eligible. Type `yes` and press Enter to approve. Anything else stops. |
| No patch, failed CLI, timeout, unstable result, unavailable check or modified files | Stop and report the result. |

One eligible native subscription is enough to begin. The first `--harness` pins the starter and the second pins the optional challenger. Both follow the native plan restrictions below. The challenger gets the original task on the same commit, in a separate worktree. AFK checks the first patch again before starting it. No transcript or first patch is passed to the challenger.

With `--json` or without a terminal, AFK never asks. Add `--allow-second` to preapprove **at most one** challenger under the same failure conditions. The flag applies only to this invocation.

```sh
afk race --adaptive --allow-second --json --check "go test ./parser" "Fix escaped delimiters"
```

- **One agent** gives you a run ID. Inspect with `afk runs diff <run>`. Use `afk runs prove <run> --check "go test ./parser" --apply` to recheck and apply a repeatable improvement. The saved record has `adaptive.reason` and `adaptive.verdict` instead of a pair. Add `--learn` to opt into verification evidence.
- **Two agents** give you the usual randomized [blind review](#blind-patch-review). You choose the winner. Launch order, pinned CLIs and knowing the first patch failed may still let you infer identities.

Adaptive mode exits 0 if a successful CLI produced a patch that passed twice, 1 for no passing patch or setup errors, 5 if no CLI finished successfully, and 130 on interruption. Inspect the [JSON schema](../reference/json.md) and verdicts even on a nonzero exit. No patch is applied automatically.

Give each option its own value. AFK rejects a missing check command before selecting agents. For a prompt starting with a dash, use `--` before the prompt or `--prompt="..."`.

The web Inbox shows the solo verdict. Web Apply requires the recorded patch and a clean checkout at the original commit. It retains the worktree, so you can review the applied changes before discarding that copy. You can choose to apply even a failing patch manually.

## Consensus routing

Use `--consensus` when you repeat the same check across tasks. It turns on adaptive mode and changes only the decision about the challenger. AFK picks the starter as usual.

```sh
afk race --consensus --preview --check "go test ./parser" "Fix escaped delimiters"
afk race --consensus --learn --check "go test ./parser" "Fix escaped delimiters"
```

**Preview** checks current route availability and shows the choices for two possible failures. It runs neither agent, creates no worktrees and never executes the check. Omit `--learn` and `--allow-second` in a preview. Eligibility and available history can change before the real decision.

**A rescue** means the other agent passed twice when the starter failed twice. If the base failed, the other patch must improve it. If the base passed, the other patch must preserve that pass. AFK keeps these cases separate. Two failing patches can look very different in Git. Agreement here concerns the check result alone.

| Past results for an eligible challenger | Decision |
|---|---|
| Fewer than three matching pairs | Keep the normal adaptive order. |
| At least three pairs and zero rescues | Exclude this challenger. Stop after one agent if all are excluded. |
| At least three pairs and more than half rescued | Prefer the highest rescue fraction. Keep normal order on ties. |
| Other mixed results | Keep the normal adaptive order behind preferred challengers. |

For example, after three misses with one challenger, AFK can offer a different eligible plan. If you pinned that challenger with a second `--harness`, AFK stops instead of substituting another CLI. Use plain `--adaptive` to try again without the history rule. A skip leaves the failed patch available and exits 1.

Passing, uncertain and missing patches still stop after one agent. AFK needs your approval or `--allow-second` before launching a challenger, even with a perfect history. In scripts, add `--json --allow-second` to authorize at most one challenger. The [race inbox](#race-inbox) shows the anonymous counts behind a consensus pair. You choose what to apply.

### Teaching AFK

Add `--learn` to checked blind, adaptive or consensus races. Only completed pairs with two successful CLI runs and stable repeated checks can teach consensus. AFK saves the base, patch and check digests, a hash of the working directory, the verdict and repeat count in each side's local `race.trial`. It keeps these separate from the individual improvement and regression signals. No check command or output is saved in the trial. Without `--learn`, consensus can read previous trials but adds none. Older races lack these receipts and start with normal adaptive behavior.

AFK uses up to 12 recent pairs per failure type and challenger from the last 90 days. The check command, checkout directory including subfolder, task class, CLIs and models must match. Within a pair both sides must share a base, task and baseline result. Repeated prompt hashes and identical patch pairs on the same commit count once. Prompts shorter than 16 characters have no task hash and are ignored. Blind labels and your choice of winner do not affect these counts.

Use a reliable, focused check. Historical counts describe past attempts. A broken test environment can make both agents fail, and passing a narrow test does not prove a patch is correct.

## Blind patch review

Use this for a coding task with a clear test. Each race explicitly starts two agents and can consume quota on two subscriptions. AFK requires different vendors and native plans, even when metered routing is enabled. The usual race permissions apply, including the automatic step from `edits` to `auto` on CLIs such as Codex.

```sh
afk race --blind --check "go test ./parser -run TestEscapes" "Fix escaped delimiters"
```

AFK randomizes A and B before launch. Both worktrees must start at the same commit. Once both CLIs finish, AFK runs the same trusted check twice on each patch and twice on its original base using disposable copies. [Proof verdicts](worktrees.md#compare-a-check-before-and-after) distinguish improvements, regressions, unstable checks and checks that modify files. No additional model judges the results. Without a check, patches are marked `unchecked`.

Review the verdicts and file counts, then type `d a` or `d b` to see a patch. Choose `a`, `b` or `none` to reveal both routes. Enter postpones the decision. With `--json` or no terminal, AFK always waits for a later choice. Blind mode refuses a preselected `--keep`.

```sh
afk race review r-3a91 --json
afk race diff r-3a91 a
afk race diff r-3a91 b
afk race keep r-3a91 a
afk race reveal r-3a91
```

The comparison hides identities, filenames, timing, logs and answers. Diffs can still identify their authors. AFK's local run records, hooks, worktrees and other history views retain attribution. This is a way to reduce reviewer bias. It provides no security isolation.

The web Inbox also offers blind review. **Inspect patch** opens a diff in the comparison without taking you to the attributed run history. After you choose, the Inbox reveals the agents and keeps the patches available.

The review command reopens the saved comparison. The diff and keep commands check the patch hashes again. A keep verifies both sides and applies the selected patch on a clean checkout at the original commit. AFK holds the Git index lock during application. Avoid simultaneous file edits or direct changes to Git references. A side with no patch cannot win. If a patch exceeds 64 MiB, has nested repository changes or cannot be verified, inspect `afk worktrees` and review it manually.

Blind decisions, including `none`, retain the worktrees with changes. This preserves any edits made while the decision was being processed. After reviewing them, remove each copy explicitly with `afk runs discard <run>` using the IDs shown at reveal.

Add `--learn` with `--blind --check` to save [verification evidence](routing.md#learn-from-a-verified-fix) for eligible patches. The verdict and your choice are separate signals. A passing test alone never chooses a winner.

## Race inbox

Run `afk race inbox`, or press **i** on the Usage tab. This opens pending blind decisions across your saved checkouts, including adaptive pairs. Solo attempts stay in Run history. The inbox skips incomplete or settled pairs and pairs with a discarded worktree. The initial listing reads local records and worktree metadata. Review starts no agents and runs no test commands.

| Key | Action |
|---|---|
| ← or → | Move between races |
| **c** | Compare changed paths without filenames |
| **a** or **b** | Inspect a patch against the base |
| **d** | Inspect the direct diff from A to B |
| ↑ or ↓, PgUp or PgDown | Scroll a preview |
| **1**, **2** or **0** | Propose A, B or neither. Enter confirms and reveals the agents. Esc cancels. |
| **r**, **q** | Refresh or quit |

You can cancel a slow inspection and quit with **q**, Esc or Ctrl+C. Once you confirm a decision, wait for AFK to finish applying it and saving the result.

Check the destination checkout before confirming. AFK verifies both patches again and uses the same application rules as `afk race keep`. A decision retains the worktrees with changes. You can still inspect them in Run history after the ballot closes.

Without a terminal the inbox prints the pending ballots. Use the following commands for scripts or a full diff.

```sh
afk race inbox --json
afk race compare r-3a91
afk race compare r-3a91 --json
afk race compare r-3a91 --diff
```

**Same** counts paths both sides changed to the same Git entry, including matching deletions. **Different** counts paths both changed with distinct outcomes. **A only** and **B only** count the paths changed by just one agent. A rename counts as a deletion and an addition. Matching files say nothing about whether the solution is correct.

Comparison needs two retained patches from the same base and checkout. AFK uses temporary Git indexes to reconstruct the final trees without staging changes or switching branches. In the direct diff, removed lines belong to A and added lines belong to B. Matching paths drop out. An empty diff means identical trees. Diff contents can identify the agents. The terminal preview is limited to 256 KiB and clips long lines to fit. Use `--diff` for the full comparison or `afk race diff <race> a` for a full individual patch.

## Which two routes

AFK routes the task as usual and takes the best route it has. The other side is the best route from a different vendor: another model maker, on another plan. Claude Code and OpenCode running a Claude model are the same vendor, so they never race each other. The maker comes from the model the route runs (Anthropic, OpenAI, xAI, Google), or from the CLI's vendor when the model's name doesn't say.

A race is between CLIs on their own sign-ins. Gateway and local-model routes don't take part. A CLI that bills an API key is not started for a race while `route.allow_metered` is off, the same as for a served call.

`--harness <cli>` names one side's CLI, and AFK picks the other. A CLI you name runs its best route on its own plan, even when a gateway or local model it can reach scores higher. Give it twice to name both. Two CLIs that draw on the same plan can't race, since a race runs one session on each of two plans.

When only one vendor can take the task, a parallel race runs nothing. Adaptive mode can run that vendor alone.

## While it runs

Both sides start from your checkout's last commit, so uncommitted changes stay out of both worktrees. The worktrees are `~/.local/state/afk/worktrees/<run>`, on the branches `afk/<run>`. Parallel races prepare both before either CLI starts. Adaptive races prepare the second only after approval.

The sides run with `--mode edits` unless you give another mode, or unless the repository's own `permissions.default` (in `.afk/config.json`) is stricter, in which case they run in that and say so; `--mode` wins over it. In `edits`, a CLI that has no `edits` mode but has `auto`, such as Codex, runs that side in `auto` inside its worktree rather than in a read-only sandbox that could change nothing, and the side's lines say so ([why](permissions.md#edits-in-a-runs-own-worktree)). Each worktree is as trusted as your checkout: `afk trust` on the checkout covers it, for `yolo` and for the project settings a CLI only loads in a trusted folder. Neither side fails over to another route. A side that fails is shown as failed.

ctrl+c stops both. Whatever they changed so far stays in their worktrees, and AFK tells you how to choose later. Once both sides are done, ctrl+c at the question ends `afk race` and leaves both worktrees for `afk race keep`. A ctrl+c in the diff pager, or while a side is being kept, is left to them and doesn't end `afk race`.

## The standard race check command

`--check "<command>"` runs the command in each side's worktree once its CLI is done, with `sh -c` (`cmd /C` on Windows). The result is shown for each side: passed, failed with the exit code and the end of what it printed, or stopped when it ran past `--check-timeout` (10 minutes unless you give another). The check runs in a session of its own with no terminal, so a prompt in it (a git password, say) fails at once instead of waiting for the timeout. On Linux and macOS whatever it started (the test binaries of `go test`, a watcher) is stopped with it, on a timeout and when it ends. On Windows a timeout stops the check and everything it started, but something it leaves running after it ends keeps running. AFK compares file contents and modes before and after the check. Its list includes new build output, rewrites of files the CLI already edited and changes the check undid. Only the final changes remain on that side. The check result keeps the final 4 KiB of output.

The check runs code the CLI just wrote, with your permissions. A worktree is not a sandbox.

## What you see in a standard race

For each side, `a` and `b`:

- the CLI, model and effort it ran on
- how long it took, and whether it finished or failed (with the exit code and the error)
- the files it changed, or `unknown` when git couldn't say
- the check's result, when you gave one
- the first lines of its answer

Then AFK asks: `Keep a, b or none?`. `d a` or `d b` shows that side's full diff (through your pager). Enter, with nothing typed, decides later.

`--keep a|b|none` chooses without being asked. `--json` prints one object with both sides, their patches included, and asks nothing. Without a terminal, AFK doesn't ask either: both sides wait, and the output names the command that chooses.

## Keeping a side in a standard race

```sh
afk race keep r-3a91 a       # bring in side a's changes
afk race keep r-3a91 none    # keep neither
```

Keeping a side brings its changes into your checkout as uncommitted changes, then removes both worktrees and their branches. It is all or nothing, the same as [`afk runs apply`](worktrees.md#looking-at-the-changes-and-bringing-them-in): when a file doesn't apply to your checkout as it is now (you changed it meanwhile, say), AFK names the file and why, changes nothing, removes nothing and records nothing, so you can sort it out and choose again. Keeping neither removes both worktrees.

A side that changed no files can still be kept. That records it as the better answer, with nothing to bring in.

The race id is side a's run id. When the two runs' records can't be saved, there is no race id and you choose before `afk race` ends (or with `afk runs` afterwards). `afk worktrees` lists both sides while they wait, and `afk runs diff|apply|discard` works on each of them as on any run. A side you applied or discarded that way can't be kept through `afk race keep` afterwards, and AFK says so. A race kept once can't be kept again, from the question or from `afk race keep`.

## What is recorded

Both sides get a [run record](runs.md) with `where` set to `race`, and a `race` object:

| Field | Meaning |
|---|---|
| `id` | the race id |
| `side` | `a` or `b` |
| `other` | the other side's run id |
| `check` | Exit status for a standard race check that ran successfully or failed normally without changing files. Errors, uncertain file changes and shell exits of 126 or higher earn no check credit. |
| `blind`, `verdict` | Blind review and its comparison result, when applicable |
| `trial`, `consensus` | Optional learned check receipt and anonymous challenger decision, described under [consensus routing](#consensus-routing) |
| `kept` | absent until you choose; then `true` on the side you kept and `false` on the other. Keeping neither sets `false` on both |

Inspect your choices and verification signals with `afk bench mine --json`.

## Not yet

AFK doesn't yet suggest a race when the top two scores are close and a window is about to reset with quota left. See the [roadmap](../roadmap.md#second-opinion-and-race).
