# Autopilot

Use Autopilot for a bug you can reproduce with a trusted command. Start with a test that fails on the last commit and passes after a good fix. Uncommitted changes, including a new test you have yet to commit, stay out of the run.

```sh
afk autopilot --preview --max-starts 2 --check "go test ./parser -run TestEscapes" "Fix escaped delimiters"
afk autopilot --max-starts 2 --check "go test ./parser -run TestEscapes" "Fix escaped delimiters"
```

**Preview** shows a possible sequence assuming the base and every distinct patch fail consistently. It checks current route availability and local consensus history. It executes neither the agents nor the check and creates no worktree. Recheck the actual receipt after a run. Plan availability, recorded evidence, and the check results can all change the sequence.

**The budget authorizes the starts.** The default is one. `--max-starts 2` or `--max-starts 3` lets AFK continue automatically within that limit. Press **P** on the Usage tab or run `afk autopilot` in a terminal for guided setup and confirmation. With arguments the command needs no further input. Use [adaptive races](race.md#adaptive-races) if you want to decide whether to proceed after seeing the first result.

The limit counts headless agent processes AFK starts for this task. A failed launch that never starts a process ends the task. A started agent counts even if it fails. A single agent can make many model calls. The limit does not measure tokens, time, requests, subscription headroom or processes the agent or your check starts itself.

## How AFK decides

1. AFK runs your check twice on separate exports of the committed base. Both must fail with the same exit between 1 and 125. A passing, inconsistent, timed out, unavailable or file-changing check stops the task before the first agent.
2. The ordinary router picks an eligible CLI on its native plan. Use `--harness claude` to pin only the starter. Each attempt gets its own worktree at the same commit. There is no hidden failover within an attempt.
3. AFK checks the original and the candidate twice each, alternating order in fresh copies. Both original failures must match the initial baseline. Two passes on the candidate are a verified improvement. AFK stops and leaves the patch for you to review. An unchanged failed patch from a previous attempt stops the task without retesting those bytes.
4. Only a repeatably failing patch from a successful agent justifies another attempt. With budget available, AFK looks for a different CLI, vendor and plan from all prior attempts. [Consensus history](race.md#consensus-routing) against the starter can promote a challenger or rule one out. If all remaining challengers have a history of misses, AFK stops.
5. If no unused vendor is available, AFK can retry the starter once, provided that route is still eligible. The retry gets the original task and a short instruction to rethink the failure. AFK does not append earlier patches, transcripts, test commands or test logs. Include any test details you want the agent to see in the task itself.

An agent error, missing patch, uncertain verification, changed input before launch or interruption ends the sequence. A three-start limit can yield zero, one, two or three starts.

## Review the result

```sh
afk runs task r-3a91
afk runs diff r-3a91
afk runs prove r-3a91 --check "go test ./parser -run TestEscapes" --apply
```

Replace the ID with the verified run. Use the last run ID for history when none passed. History shows the CLI, model, action, verdict and decision through that attempt. A CLI that finished successfully can still leave a failing patch. The run's `done` status describes the CLI. Look for `improved` in the verdict.

Autopilot never applies changes. The separate [prove and apply](worktrees.md#compare-a-check-before-and-after) command rechecks the current candidate and requires a clean checkout at the original commit. Review and discard retained copies individually with `afk runs discard <run>`.

## Flight Recorder

Select a run under **Usage → Runs** and press **F**. From the command line, use the ID printed at the end of Autopilot.

```sh
afk runs flight r-3a91
afk runs flight r-3a91 --json
afk runs flight r-3a91 --diff
```

The timeline ends at the selected run. Choose the last attempt for the whole task. A filled square represents a native agent start. An empty square is a start still unused at this point. Each attempt shows its action, route, CLI status, check verdict and decision. For example, base exits `[1 1]` and patch exits `[0 0]` mean the same check failed twice on the original and passed twice on the patch. Older records may have only the verdict.

**Policy replay** walks the recorded attempts with one, two and three starts and with retries disabled at the original limit. A result is unknown if another start would require evidence beyond this history. Replay keeps the recorded routing choices, never asks an agent, and never reruns your check. A task stopped before any attempt has only its original receipt.

**Compare patches** with **D** or `--diff` to see the changes from the preceding attempt to the selected one. This explicitly displays file names and content. The ordinary timeline shows only counts of identical, different and one-sided paths. AFK verifies the retained worktrees and patch digests against the original base. If a patch changed or was discarded, historical verdicts stay visible and direct comparison is unavailable. Use `afk runs diff <run>` for a single patch against its base.

**Conversations** show the same timeline across turns, switches, rollovers and recovery, with reported context and session compactions when available. A missing window stays unknown. There is no Autopilot start budget for a chat.

## Options and limits

- `--check-timeout` defaults to 10 minutes per invocation and accepts a positive duration up to one hour. A three-start run can execute the check 14 times. This option does not limit the agent's runtime.
- `--task` sets the task class and `--mode` selects [permissions](permissions.md). As in races, the default is edits subject to stricter repository defaults. CLIs without edits mode may use auto in their worktree.
- `--learn` saves eligible individual improvements for routing. Autopilot reads paired history learned from checked blind races. Its own attempts remain separate runs and add no blind votes. Preview rejects `--learn`.
- `--json` returns an [Autopilot receipt](../reference/json.md). Live exit 0 requires a verified improvement. An unsuccessful task, including an already passing baseline, exits 1. Invalid usage exits 2 and an interruption exits 130. A successful forecast exits 0.

Worktrees isolate edits but do not sandbox code. Checks and agents run with your user privileges. Dependencies and environment differences can make a command fail consistently for reasons unrelated to the bug. Passing one check is evidence about that check alone. Review changes to tests and implementation before applying.
