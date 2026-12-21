# The route card

Run `afk` in your project. You can type immediately, even while Esc, AFK’s mascot, climbs into the hammock. Describe the result you want and press Enter. AFK chooses an agent and runs the task here. Press Ctrl+O instead if you want to review the choice and open the agent’s own screen.

For a first task, press `?` on an empty prompt. Choose an example with ↑ or ↓, press Enter to put it in the input bar and change it to fit your project. Press Enter again to send it. Esc cancels. After an answer, the guide offers follow-up examples and the command menu puts conversation controls first.

Rows marked **AFK** in the guide open a view directly. You can also type a short phrase in the normal prompt. **Tab** accepts the suggestion shown below the prompt. **Enter** sends the original words as a task, including pasted text. AFK matches whole phrases locally and ignores case and ending punctuation.

| Try typing | Press Tab to |
| --- | --- |
| `why this agent?` | Explain the last answer in this chat using the recorded choice, without rerouting or asking a model. A new choice can show the task, benchmark basis and largest score adjustment. A follow-up can explain why the conversation stayed together. |
| `show evidence` or `how much context is left?` | Inspect reported activity or context. |
| `show tests` or `run tests` | Open the project test list. Running a check still needs confirmation. |
| `where was I?` | Open the project recap when available. |
| `check again` | Draft a follow-up when the current conversation supports it. Review it before sending. |
| `start over`, `read only` or `second opinion` | Put the command in the prompt. Enter confirms and Esc clears it. A second opinion shares the latest task, any answer and available changes with another vendor, even if the task failed. |

While a task runs, the status follows the activity the CLI reports. The live display can skip events if output arrives quickly. A step count tells you how much activity appeared, not how much work remains. Esc stops the turn.

You can start a request with a number. To open the dashboard, type `/2` through `/9` and press Enter. Press Ctrl+G to check installed agents while keeping your draft. Esc returns to your request. The tab strip appears inside the dashboard. If you forget a command, press `/` and search by action. Try `/start over`, `/save my progress` (native CLI conversations only), `/read only` or `/compare models`. Enter puts a matching command in the prompt so you can check or edit it before pressing Enter again. Esc clears a suggestion. The slash menu also matches partial phrases.

| Key | Does |
|---|---|
| `↵` | route the task and run it here, inside AFK (an empty one opens the route card for a CLI without a prompt) |
| `ctrl+o` | the route card for this task: pick the CLI, model and effort, then open the CLI's own screen |
| `tab` / `shift+tab` | accept a visible phrase suggestion with Tab, otherwise step the task kind through auto, coding, quick, complex, review, architecture, webdev, research, security |
| `/` or `ctrl+p` | the command menu: every command with what it does, narrowed as you type. `↑` `↓` pick, `tab` completes, `↵` runs, `esc` closes it. Once a command that takes a value is complete (`/harness `, `/effort `), the menu lists its values |
| `/harness <cli>`, `/model <id>`, `/effort <level>`, `/prefer balanced\|cheap\|best` | pin a choice (no argument unpins it); `/clear` unpins all |
| `/mode read-only\|ask\|edits\|auto` | the [permission mode](permissions.md) for the rest of this AFK session (no argument: your configured default) |
| `/new` | start a fresh [conversation](#conversations) with the next task |
| `/route` | route the next task again; it stays in the conversation only when the pick is the same CLI, launched the same way |
| `/switch [--summary] <cli>` | carry the conversation on with another CLI, from a [handoff note](#moving-a-conversation-to-another-cli) you see first |
| `/second [cli]` | a [second opinion](#a-second-opinion): the last answer, and what changed, reviewed read-only by a CLI from another vendor |
| `/rate 1\|2\|3` | rate the last run: solved, partly, wrong pick |
| `/update [all\|<cli>\|afk]` | update the agent CLIs: every installed one with something newer (asks once), one of them, or AFK itself. AFK hands the terminal to `afk harness update` (or `afk update`) and comes back when it's done |
| `/exit` | exit AFK |
| `/open [#]` | reopen the last run's session in its CLI's own screen, or the one numbered `#` in `/sessions`; exit the CLI to come back |
| `/sessions` | every session AFK started, numbered for `/open #` ([sessions](sessions.md)) |
| `/checkpoint` | save this turn locally for [Resume from here](resume.md) |
| `/rollover` | carry the conversation on in a fresh session of the same CLI and model, from a note you see first ([starting afresh](#starting-afresh-when-the-session-fills)) |
| `/why` | explain the last agent choice in this chat |
| `/context` | show usage reported by the CLI, what happens as the window fills and the current rollover settings |
| `?` or `/help` | open editable examples and a short guide (`?` on an empty input) |
| `/2`–`/9`, `/harnesses`, `/bench`, `/skills`, `/mcp`, `/usage`, `/config` | open the [control panel](control-panel.md) on that tab |
| `esc` | clear the input |
| `ctrl+c` | clear the input; on an empty input press it twice to exit AFK |
| `ctrl+d` | exit AFK (on an empty input) |

## Running a task here

`↵` is the everyday way to work: AFK routes the task, runs the chosen CLI without its own screen, and prints what it did and its answer under your prompt. Then the input is ready for the next prompt, which [carries on the conversation](#conversations) when the CLI can.

```text
› what does internal/router/select.go do?
▸ codex · gpt-6.1-sol · medium · ran here                run r-401d

It scores every candidate route for a task and …

  ✓ codex exited 0 · 41s · no tools reported · pool 62% → 60% · 0 files changed
```

- **no tools reported** appears when Claude Code or Codex reports a completed turn and AFK saw no tool calls or file steps in that attempt. The answer may use earlier context. If you expected a file inspection, ask for the file to be read and the relevant line quoted. The exit code alone cannot establish accuracy. For plain output or an interrupted stream, AFK leaves this indicator off.
- While it runs, a line says which route is working and for how long. On a terminal at least 70 columns wide with enough vertical room and motion enabled, Esc animates while you wait. Fast tasks can finish before you see a full cycle. With Claude Code and Codex you also see the last few steps as they happen (`Read cmd/afk/report.go`, `edit cmd/afk/report.go`, a command it runs, with `…` while a step is running and `(failed)` after one that failed) and the end of the answer as it is written. Up to twelve steps stay above the answer when the turn is done. Other CLIs print their answer in one piece. `esc` or `ctrl+c` stops the turn. AFK stays open.
- It runs as [`afk -p`](print-mode.md) does: if the CLI can't start or hits a sign-in, quota or rate limit, the next best route answers, and a line says so. `route.failover` limits where a failed turn may go.
- Every turn is saved as a [run](runs.md). `/rate` rates the last one.
- A turn runs the CLI headless: it answers and exits, and nothing is left running or watched in the background. To see what it did, or to carry on in the CLI itself, type `/open`. AFK kept the session id the CLI reported (Codex's `thread_id`, Claude Code's `session_id`) and hands the terminal to `codex resume <id>`, `claude --resume <id>`, `grok --resume <id>` or `agy --resume <id>`. The CLI opens with its own defaults for permissions. When you exit it you are back in AFK. If the CLI reported no session id, `/open` says so; a gateway or local run can't be reopened yet.
- A CLI running this way can't stop to ask you to approve an edit. It runs in your permission mode, and a CLI that can't honour that mode without asking runs in a stricter one and says so. Codex in `ask` keeps its read-only sandbox and sends MCP tool calls to its own reviewer instead of you ([MCP tool calls in Codex](permissions.md#mcp-tool-calls-in-codex)). A long step, such as a shell command, is shown in full in the transcript, wrapped over up to six lines. Use `/mode edits` to let turns edit files, or `ctrl+o` to work in the CLI's own screen when you want to approve steps one by one.

## Explore a project

Open `afk` in a Git project. Start typing your task. **Ctrl+T** opens the project panel without clearing the input. You can also use `/project`. AFK shows the project marker, the proposed command and any setup it knows is missing. Use **↑** and **↓** to look through multiple matches. **Esc** returns to your draft.

| Goal | In the project panel |
| --- | --- |
| Check the current files before asking an agent | Press **r**, review the command, then **y**. Esc stops the check. AFK shows the result here and starts no agent. |
| Test after the next answer | Press **Enter**. Review your draft, then press Enter again to send it. This selects one check with zero repair attempts. It replaces any previous verification choice. |
| Remove a queued check or repair | Press **x**. Your draft stays in the input. |
| Review trust settings | In an untrusted project with a detected check, press **c** for Trusted folders. Opening settings grants no trust. Esc clears the filter, then Esc goes back to chat. Reopen Ctrl+T to refresh. |

For example, test a failing project with **r** then **y**. After seeing the failure, press **Enter** to check again after the next answer. Ask the agent to fix the bug. The first result stays in the panel until you leave it or change suites. The check after an answer appears in `/evidence` and Flight Recorder. AFK never forwards the panel result to the agent. Include any failure details you want it to see in your task.

**Run only trusted code.** Tests execute with your user privileges in a disposable copy. They can reach the network and files outside it. [Trust](permissions.md) also makes the folder eligible for yolo. AFK never grants trust, changes permission mode or starts a check from detection alone.

### What AFK detects

- AFK looks at the launch folder and its parents, up to 16 folders within the Git checkout. The nearest match wins. A marker in a parent folder does not change where AFK starts the command. For instance, `go test ./...` in a subfolder covers that subtree. Open AFK at the module root for the whole module.
- Go uses `go.mod`. For a standalone `go.work`, open a module. Node needs a nonempty `scripts.test` in `package.json`. AFK skips the common “no test specified” placeholder. Rust needs `Cargo.toml` and a neighboring `Cargo.lock` for the locked preset.
- Python uses `pytest.ini`, `conftest.py`, pytest settings in `pyproject.toml`, or pytest-style file names in the folder or its `tests` directory. File names are hints. AFK inspects up to 128 entries per directory and reads no test bodies.
- Discovery reads local markers and up to 128 KiB per supported manifest. It never evaluates scripts or includes manifest contents in the prompt. Opening the panel checks PATH. A runner on PATH does not guarantee dependencies or a runnable suite in the copy. Detected checks require the same convention at the same level in the copy.
- Press **?** in an empty composer for editable examples. If no recognized suite appears, use the [manual presets](#run-an-independent-check) or ask an agent to find the test instructions.

## Continue work

Open `afk` in the same Git checkout and press **Ctrl+R** at the empty prompt, or type `/continue`. AFK builds a recap on demand from [project memory](#project-memory) and the run records still on disk. No model call or extra summary file is needed.

- See Git changes since the last recorded activity when a comparison is available. The latest turn can include its route, observed file and commit counts, explicit rating, and number of linked turns still in memory. Changes seen by Git can include work by other processes.
- AFK distinguishes its own checks from test commands reported by an agent. When a repeated failure passed after an AFK repair, the recap shows both outcomes. A passing command doesn't establish coverage or a test count.
- A saved next step has priority. Otherwise AFK can suggest investigating a failed check, inspecting an interrupted attempt, or verifying changes. Only the latest activity in the current folder can trigger a specific suggestion. A new activity in a different folder leaves you with a general draft. Saved decisions and next steps are shared across folders.
- For a fresh conversation, the preview uses the proposed draft and current routing rules, pins and task selection. It shows the agent, cost class, reported headroom when available and the [chat permission mode](permissions.md) when known. For example, current Codex in chat uses its own MCP reviewer in `ask` mode. An active conversation keeps normal follow-up behavior. Use `/new` for a fresh preview. Finish or cancel a pending handoff first.

Use **↑↓** to read the draft. **Enter** puts it in the composer for editing. **Esc** cancels. Press **Enter again** to send an ordinary task. The preview never pins a route. Edits and changes in availability can change the choice. Queued verification and repair settings remain in effect. “No edits” in a draft is a request. For enforced read-only permissions use `/mode read-only` first.

Press **t** to open the test panel instead. AFK preselects the latest activity’s suite if it still matches and is available. You decide whether to run it. Press **m** for notes and history. A continuation includes your notes and fixed instructions only. For earlier conversation text use a saved checkpoint with `afk resume`.

## Project memory

Start `afk` inside a Git checkout. Type `/memory` or press **Ctrl+T** then **m**. After the first recorded activity, a short reminder appears by the empty prompt. The reminder keeps your notes hidden.

1. Press **d** to record a project decision, such as “Keep the parser independent of the database”. Press **n** to save the next step, such as “Add a missing-field test”. Each is one editable line of up to 300 characters. Enter saves and Esc cancels. Save a blank line to clear a note.
2. Come back later and open `/memory`. Use **↑↓** to scroll. In a trusted checkout with a comparable Git snapshot, AFK flags changes to the branch, commit, index or working files since the last recorded activity. Ignored files are outside that comparison. AFK skips comparison when the index has assume-unchanged or skip-worktree flags. A past pass doesn't guarantee the current files pass. Use Ctrl+T to check again.
3. With the composer empty, press **c** to draft a continuation. If there's no next step and the latest activity here was a failed check, AFK suggests investigating it. Otherwise it can suggest reviewing your changes. Review the draft and the current conversation, permissions and queued checks. **Esc** clears the draft. **Enter** sends it as an ordinary task. Use `/new` first for a fresh conversation. A pending handoff or unsent draft blocks replacement.

Memory keeps the last 40 saved chat turns and standalone check events for this checkout, starting when you use this version. It shows up to five recent AFK checks, including Ctrl+T results, plus the latest available flight command. Standalone checks create no agent run. Model comparisons show the fraction of explicitly rated turns marked solved for each harness and model, highest fraction first. Use `/rate` after a turn. Missing runs and unrated turns don't count. The router groups [checkout ratings](routing.md#checkout-ratings) by task class and counts linked follow-ups once per route. Its counts can differ from the turn totals here. A model's claim that tests passed never supplies a check result.

AFK stores the two notes in plain text, run references, timestamps, check results, an optional [task area](routing.md#task-areas) label, a fingerprint of the `.git` entry for routing and Git snapshots under `project-memory` in its state folder. Keep that folder outside the checkout and avoid secrets in notes. The key uses the resolved checkout path. Subfolders and branches share memory. Separate worktrees have separate memory. Moving a checkout changes its key, and reusing its path can show earlier notes. Checkout ratings require a matching `.git` fingerprint as well. AFK saves no prompts, replies or test output in this file. Opening memory and preparing a draft start no model calls. Sent drafts follow ordinary chat history and checkpoint settings.

If a state move leaves conflicting copies or a journal is damaged, AFK pauses recording here. The same erase controls work on damaged private files and include the checkout’s conflict copies. Press **x** then **y** to erase this checkout’s memory and disable further recording. Press **e** in `/memory` to start again. Runs, checkpoints, existing drafts and previously sent messages are separate.

## Checking an answer

Ask “Read internal/tui/actions.go and tell me how to prefer cheaper models.” If the CLI answers without a matching read, AFK adds **Check again · no matching read observed · /evidence**.

- Type `/evidence` or search for `/show proof` to see the last answer’s run ID, reads, file edits, test commands and Git change count. Missing telemetry is marked. The counts cover only steps AFK could recognize.
- In that conversation, `/recheck` drafts a follow-up asking for source lines, a diff or test results. Inspect or edit the draft. Esc clears it. Enter sends a normal turn with your current permissions and cost settings. “No edits” in the draft is a request to the agent. Use `/mode read-only` first for read-only permissions.
- Review a saved conversation later with `afk runs flight <run>` or `afk runs flight <run> --json`. The optional `evidence` object stores counts, flags and, for a requested check, the preset, verdict and any nonzero exit code. Existing run records still work. Inspecting evidence adds no model requests, launches or automatic test runs.

AFK compares common English claims with activity from the attempt that answered. It can also notice a direct request to read a named file. It looks for completed file steps and simple foreground commands such as `cat parser.go`, `go test ./...`, `pytest` and `npm test`. It flags missing, failed or mixed test results and a file edit reported after the last completed test command. The Git count covers the entire turn and may include changes by another process.

These are review cues. An earlier turn, an unsupported CLI, a custom tool or a compound shell command may leave no matching event. A successful command can skip tests, and a model can still misinterpret a file it read. AFK uses the first 64 KiB of an answer and tracks up to 256 paths per operation for matching. These cues never mark a run verified, change ratings or affect routing.

### Run an independent check

In plain `afk`, type `/verify go`, press Enter, then type your task. AFK checks the working files after the next successful answer, even if the agent says nothing about tests. The check adds no agent turn. Use `/verify off` to cancel before submitting. The selection also clears on `/new`, `/clear` or leaving the composer.

| Choice | Command in the copy |
| --- | --- |
| `/verify go` | `go test ./...` |
| `/verify python` | `python -B -m pytest -p no:cacheprovider` |
| `/verify npm` | `npm test` |
| `/verify rust` | `cargo test --locked` |

**Only use this on code you trust.** AFK requires a Git project listed under Trusted folders in `/config`. Review [what trust allows](permissions.md) first. Tests run as your user, independently of the agent's permission mode. They can run code the agent just wrote, access files outside the copy, use the network and incur costs. A temporary folder provides no security boundary. AFK accepts only the built-in choices.

**For one repair**, enter these lines separately in a trusted Go project.

```text
/mode edits
/verify fix go
Fix the parser so it accepts escaped delimiters. Preserve the existing tests.
```

AFK repeats a failing check on a fresh copy. Two matching exits from 1 to 125 on the same files allow one extra turn in the original session. The agent gets the suite command and exit code. AFK leaves the check log out of the prompt and run record. After a successful repair turn AFK checks once more, even if the agent makes no claims. The agent works in your real checkout. Avoid concurrent edits. AFK checks for changes just before launch but cannot lock out other writers. Review the diff, including the tests. One turn can use many model requests. The ordinary task's failover and context settings still apply. The repair has no failover or automatic retry. The verification choice lasts one task. The separate `/mode edits` setting persists until changed.

- Repair needs edits mode, a saved conversation with follow-ups on, room before the configured rollover threshold, and the same CLI, model and eligible payment route. Native plans and supported non-metered local or gateway sessions qualify. Extra usage, metered routes and CLI pass-through flags block repair.
- AFK uses a fresh temporary home and a copy of Git working files, including uncommitted changes and nonignored new files. It runs from the corresponding subfolder. Ignored dependencies such as `node_modules`, Git history and local caches may be missing. Missing dependencies or an unrelated existing failure can also produce two failures. Use [Autopilot](autopilot.md) for a comparison with the starting commit.
- Ctrl+C stops the check. Each invocation has two minutes. Cancellation, timeout, unavailable commands, inconsistent exits, detected changes during the check and unsupported snapshots such as symlinks or submodules stop automatic repair.
- Use `/evidence` or `afk runs flight <run>` to compare AFK's result with the agent's reported activity. A pass means the command exited zero on that copy. It establishes neither coverage nor what the agent actually ran. Chat checks never change routing scores.

## Conversations

After an answer from Claude Code or Codex, the next prompt you type is a follow-up: it goes to the same CLI, model and effort and carries on the CLI's own session, so it remembers what came before.

```text
› add a --since flag to afk report
▸ claude · sonnet · medium · ran here                    run r-51c2
  Read cmd/afk/report.go
  edit cmd/afk/report.go

Added --since to afk report.

  ✓ claude exited 0 · 38s · pool 62% → 61% · 1 file changed

  ↳ claude / sonnet · medium · same conversation · turn 2
› now add a test for it
▸ claude · sonnet · medium · same conversation · turn 2   run r-51c3
```

- The line above the input says where the next prompt goes. `/new` starts a fresh conversation, so the next task is routed as the first one was. `/route` routes the next task again: if the router picks the same CLI, launched the way the conversation's was (see below), the conversation carries on. If it picks another CLI, or the same one launched another way, a new conversation starts there.
- AFK runs the CLI once per turn and gives it the session id it reported on the turn before (`claude -p --resume <id>`, `codex exec … resume <id>`). Nothing stays running between turns, and AFK reads nothing from the CLI's own transcript files.
- A follow-up is never moved to another route by itself. The other CLI wouldn't have the conversation, so when the CLI fails or hits a limit, AFK says so, keeps the conversation open and puts your prompt back in the input. Send it again, `/switch <cli>` to [carry the conversation on elsewhere](#moving-a-conversation-to-another-cli), or type `/new` to let the router place it. On a limit, AFK names the CLIs `/switch` can take it to. The same goes for a follow-up AFK can't start at all, for example because the CLI was removed or a [route rule](routing.md#route-rules) doesn't allow it for this kind of task. The rules are read again for every turn and hold for the route the conversation is on: a rule against gateways stops a follow-up in a conversation that runs through one. When a pin is what stops it, the note names the pin, since `/new` would take the pin along.
- `/harness` with another CLI wins over the conversation: the next task starts a new one there, and the line above the input says so.
- `/effort` goes with the follow-up, and so does `/model` when the conversation's CLI serves that model. A model only another CLI serves takes the next task to that CLI, as it does outside a conversation, and a new conversation starts there. The line above the input says which of the two it will be.
- A CLI keeps its sessions where it was started, and a gateway or local launch has a folder of its own. So a conversation is carried on only by a route launched the same way: the CLI's own sign-in, the same gateway, or the same local engine. In a conversation that runs through a gateway, `/model` with a model of Claude Code's own plan starts a new conversation on the plan, and the same holds for `/route` when the pick is launched another way.
- Stopping a turn keeps the conversation, once the CLI has named its session. The next prompt carries on from where the CLI was stopped, and the stopped turn is saved as a run like any other, with exit code 130.
- Each turn is saved as its own [run](runs.md), with the conversation it belongs to and its number in it. `/open` reopens the same session in the CLI's own screen, also after a follow-up you stopped before the CLI printed anything. A gateway or local run can't be reopened yet, stopped or not.
- A gateway or a local model runs on Claude Code, so a task answered there is carried on the same way, on the same gateway or local route.
- Grok, Antigravity, OpenCode and Pi can't be carried on this way yet. Each task there starts fresh, and AFK says so once.
- The line above the input ends with how full the session's context window is: `45% of 1M` when the CLI reported both what the session holds and its window, `38k context` when it reported no window size, and `context unknown` when it reported nothing. See [context and compaction](#context-and-compaction).
- `session.follow = false` (the Config tab's Conversations group) turns follow-ups off: every prompt is routed on its own, as before, and its run is saved with no conversation. It applies from the next prompt you send, and the line above the input goes away as soon as you are back from the tabs.

The two continue commands are taken from each CLI's own help and documentation. They have not yet been run against a signed-in Claude Code or Codex. If a CLI exits on a follow-up without reporting anything at all (no session, no step, no text and no error of its own), it may not know the command, so AFK closes that conversation, tells you why, and puts the prompt back so you can send it as a new task. That covers a CLI that exits cleanly with no answer too. A failure the CLI reports itself, such as a limit or a dropped connection, leaves the conversation open, whether it comes with words or not. So does a CLI that could not be started at all.

### Context and compaction

AFK uses reported figures from the CLI and, for local Ollama runs, the engine. It never estimates the context window.

- **What it counts**: what the session's latest model request sent and what it wrote back, which is what the window holds after the turn.
- **Claude Code** reports both in a headless turn: the usage of each message in its stream, and the model's window (`contextWindow`) when the turn ends. A turn you stop has no end, so it keeps the window the same model reported before.
- **Local Ollama** can load a smaller window than Claude Code reports. AFK uses the token count from the CLI and checks the loaded model’s window through Ollama’s local `/api/ps` after each turn. If the model or window is missing, the percentage stays unknown. An explicit `session.rollover_tokens` threshold still works.
- **Codex** reports neither in `codex exec --json` (its usage there is the thread's running total), so AFK reads the usage lines of Codex's own session file for that thread (`~/.codex/sessions/…/rollout-…-<thread>.jsonl`, or under `CODEX_HOME`): `last_token_usage` and `model_context_window`. It reads nothing else in the file.
- After `/open`, what you did in the CLI's own screen isn't in what AFK last read. For Codex, AFK reads its session file again when you come back. For Claude Code the line says `context unknown` until the next turn, and a compaction made in its screen isn't counted.
- `/context` says the figures and where they came from. Each turn's [run record](runs.md) keeps them under `context`.

**Compaction.** A CLI compacts a session when its window fills: it summarises the earlier turns and carries on from the summary, and details from those turns are gone. AFK turns that off where the CLI can do it for one launch, without changing its config:

| CLI | What AFK does |
|---|---|
| Claude Code | sets `DISABLE_AUTO_COMPACT=1` on every session it starts or reopens: headless turns, `/open` and the route card. A `/compact` you type in Claude's own screen still works. Checked on 2.1.334 |
| Codex, Grok, OpenCode, Antigravity | nothing yet: none of them has a switch for one launch. Codex's limit can be raised per launch, and AFK will use that once it starts fresh sessions itself (below) |

When a CLI compacts anyway, AFK says so under the answer (`claude compacted this session during the turn`), and the line above the input counts it (`compacted 2×`). Claude Code reports a compaction in its stream, and Codex in its session file.

`session.no_compact = false` (the Config tab's Context group) lets each CLI compact as its own settings say.

With compaction off, a full session can end in an error from the CLI. AFK checks the reported usage between turns. A single long turn can still fill the window.

### Starting afresh when the session fills

**Local engines and gateways.** When a local Claude Code session or a gateway model classified as free or covered by subscription approaches its limit, keep typing. AFK prepares a private note and starts a fresh session for the next task. The note includes the goal, recent exchanges, earlier context and changed file names as space permits. It is limited to 20 KiB before edits and excludes the repository diff. This path makes no extra model request for a summary.

Before sending the note, AFK checks the original agent, endpoint, model, cost class and applicable route rules. For gateways AFK checks the alias and any reported upstream model and provider. A gateway can still change its internal routing without exposing it. Incomplete LiteLLM refreshes block the handoff. A different endpoint advertising the same model cannot take the handoff. If the check fails, AFK keeps the draft and note. Restore the original route to retry or use `/new` to drop the history. A metered or unknown gateway route gets a warning only. `/checkpoint` still requires a completed native plan turn.

**On supported native routes**, keep typing in the same composer. AFK keeps the turn number counting up across native sessions. Use `/context` to inspect a pending automatic handoff, see what triggered it and find the editable note. Use `/rollover` for an explicit handoff with a preview.

- **When.** After a successful turn, AFK checks `session.rollover_at` (default 70% of a reported window) and `session.rollover_tokens` (default off). With the percentage check enabled it can also act early if repeating the last measured growth would fill the window. This forecast needs two comparable readings. A CLI reporting no figures cannot trigger a threshold. AFK cannot intervene during a long turn or in a vendor's own interactive screen.
- **The native session note.** By default the outgoing session gets one more read-only turn for a summary, charged like the conversation. Set `session.rollover_summary = false` to use only local information. AFK skips that extra turn at 85% of a known window or higher. The bounded note prioritizes the original request and latest exchange, with space for earlier turns, the previous handoff, file names and a diff. Older details can be omitted. Editing the note resets the carried request to the next prompt.
- **Repeated handoffs.** A new session already over the threshold gets room to grow before another rollover. AFK rechecks after growth of a tenth of the remaining window or half the configured token limit, or sooner if the next similar turn could exhaust the window.
- **The fresh native session.** Your next task starts it, on the same CLI, model and effort, after the note. A model you pin with `/model` while the note waits is used instead, and AFK says so. An effort past `high` isn't carried over, so the router picks one again. AFK chose the route, not you, so it isn't started on an API key while `route.allow_metered` is off, as for any route AFK picks. The old session is kept: its runs keep its session id, and the CLI can still open it. The fresh conversation's run records say which link of the chain they are (`link`, 2 for the first fresh session) and the first names the run it came from (`rolled_from`).
- **A full session.** When a follow-up is refused before any reported tool activity because the session is already full (Claude Code's "Prompt is too long", Codex's "ran out of room in the model's context window"), AFK rolls over at once without a summary, since the full session can't take one, and sends the refused task to the fresh session after the note. After tool activity, AFK keeps the draft for review to avoid repeating work. With `session.rollover = "ask"` it only says the session is full and puts the task back in the input: `/rollover`, then send it again.
- **`session.rollover`.** `auto` (the default) keeps routine transitions quiet. `ask` only says the session has passed the threshold; `/rollover` then does it, with the whole note shown first. `off` never rolls over. `/rollover` works in an open native conversation. `/new` drops a waiting note and the conversation with it; `/switch` to the same CLI drops the note and keeps the conversation in its session.

- Every setting is on the Config tab's Context group, and in `config.toml` under `[session]`.

### Moving a conversation to another CLI

`/switch <cli>` moves the open conversation to another CLI, for example when its plan has run out:

```text
› /switch codex
  handoff note for codex, from what passed through AFK (~/.local/state/afk/handoff/20261129T104512Z-claude-to-codex.md):
  ──────────────────────────────────────────────────────────────────────────
# Handoff from claude / sonnet · medium
…
## Conversation so far
### Turn 1
…
## Files changed since the conversation began
- internal/report/total.go
## Diff
…
  ──────────────────────────────────────────────────────────────────────────
  ↳ handoff to codex · the next task goes there after the note (edit it at …; /new drops it)
```

- AFK writes the note itself, from what passed through it: your prompts, the answers it showed you (a turn you stopped included, with what it had said), the files changed since the conversation began and their diff against the commit it began on, with new files shown whole. A file new since the conversation began (untracked, staged or committed) whose name says it may hold secrets (a dotfile such as `.env`, a key or certificate, a name with credential, secret, token or password in it) is named, and its content is left out. A file that was already changed before the conversation began shows your earlier edits too. No model writes it, so it works when the plan is already out. AFK reads nothing from a CLI's own transcript files.
- The note is shown before anything is sent. It is a file (readable only by you, in `~/.local/state/afk/handoff/`), and the next task sends it as it is then, so you can edit it first. `/new` drops it.
- Your next task goes to that CLI after the note, as the first turn of a new conversation there, in the same folder. That run's record names the note (`handoff`). A `/harness` pin moves to that CLI with it, and a `/model` pin on its own is lifted, since either would take the next task elsewhere.
- Until that turn runs, the conversation you're leaving is kept. If the turn fails, or the CLI can't be routed to, the note waits and your task goes back in the input: send it again, `/switch` to another CLI (a new note is written), or `/switch` back to the CLI the conversation is on to drop the note and carry on there, with your pins as they were before the first `/switch`. A `/harness` pin you type while a note waits doesn't redirect it: the note still goes where `/switch` said, and AFK says so.
- A conversation started from a note carries that note as it was sent, your edits and any summary in it, so a second `/switch` hands over the first note and every turn since. What you cut from the first note stays out.
- While a note waits, `ctrl+o` and an empty `↵` don't open the route card, since a CLI opened there wouldn't get the note: type the task and press `↵`, or `/new` to drop the note. `/new` and `/switch` back put your pins back as they were, and a pin you type after that holds.
- `/switch --summary <cli>` first asks the outgoing CLI for a summary, one more turn on its session in read-only mode, and puts it at the top of the note. That turn is billed as the conversation is (its plan, or its key or extra usage, which AFK names before it runs), so it is never the default; ctrl+c skips it.
- `/switch` is your pick, like `/harness`, so it goes wherever you say. When a follow-up fails on a limit, AFK offers it only with `route.failover = "any"` (the default): `none` keeps conversations where they are, and `same-pool` doesn't offer it either, because another CLI draws on another plan.
- A CLI gets its prompt as one command-line argument, which Linux limits to 128 KiB, so the note is kept under 96 KB. Answers are cut at 6 KB each, prompts at 4 KB, the summary at 8 KB and the diff at 48 KB; when a long conversation is still too big, the oldest answers are left out first, then the oldest prompts, then the diff is cut. At most 300 changed files are listed. Each cut says so in the note. A note (with the task) over 120 KB, after your edits, is refused when it would be sent, and the task goes back in the input.

While a turn runs, AFK shows the CLI's latest steps and the end of its answer. A very long turn keeps its first 100 steps and its latest 400 and counts the ones between.

### A second opinion

`/second` sends the last run here to a CLI from another vendor for review, and prints the review under it. It reviews the last run that started a CLI, including one that failed: when that run gave no answer and changed nothing, there is nothing to review, even if an earlier one gave an answer.

- What is sent: the task (up to 8 KB), how the run ended when it failed or was stopped, the answer (up to 48 KB), and, when files changed in the repository since that task started, their list (up to 300) and the diff. The whole prompt is kept under 120 KB, since a CLI gets it as one command-line argument: the diff is cut first (or left out), then the answer, and each cut says so. When the task and the file list alone don't fit, AFK says so and sends nothing. Everything that changed since the task started is in it, including changes you made yourself or in a CLI session you opened afterwards, since AFK can't tell them apart.
- Who reviews: the best route for a review task from another CLI, on its own plan, that can run read-only, whose model comes from a maker that wrote none of the answer. A run that failed over counts every route it tried as an author. The maker is told from the model the route runs, the same way as for a [race](race.md#which-two-routes). When it can't be told from the model (a model whose name doesn't say, on a CLI such as Pi or OpenCode that runs several makers' models), AFK doesn't guess: name the reviewer with `/second <cli>`. A CLI you name runs its best route on its own plan, even when a gateway or local model it reaches scores higher, and is refused when it worked on the run, runs one of the authors' makers' models, can't run read-only or isn't on its own plan. When no other vendor can review, AFK says so and runs nothing.
- How: one run in `read-only` mode, in this folder, outside the conversation. It doesn't carry on any session, and your pins, the conversation and a waiting handoff note stay as they were. The flags you gave with `--pass` are not passed on, since they were for the CLI you started. It is an ordinary run on the reviewer's plan: a CLI on an API key isn't used while `route.allow_metered` is off, and a limit it hits is noted for routing like any run's. ctrl+c stops it, and it stops by itself after 10 minutes.
- The review is advice. AFK changes nothing because of it.
- It gets a [run record](runs.md) with `where` set to `second` and `reviews` naming the run it reviewed. A review you or the timeout stopped is recorded with exit 130. A CLI that couldn't be started leaves no record. The reviewer's effort is the route's own when it is low, medium or high; otherwise the model picks.

## Opening the CLI

`ctrl+o` shows the route card (below) and `↵` there hands the terminal to the CLI. AFK stays open behind it. When the CLI ends, however it ends, AFK prints the receipt, asks for a rating and brings the composer back. Inside the CLI, `ctrl+c` belongs to the CLI: it never closes AFK. Pins set with the slash commands are kept between prompts.

While AFK routes (when it takes more than a moment), Esc gets up and the routing screen lists every candidate CLI: each one ticks off with its model and benchmark score once it is scored, or says it has no usable route for the task.

Run `afk` with a prompt and AFK skips the composer and shows the route card before anything starts:

```sh
afk "make the settings page responsive"
```

<p align="center"><img src="../assets/route-card.png" alt="The route card" width="640"></p>

Above the card is the header: Esc, AFK's mascot, standing in front of its hammock, with the AFK version, the folder and git branch, and a status line. Esc gets up while AFK routes, suggests the router's pick on the card, and needs you when a launch fails. Below 70 columns the header is left out, and with `NO_COLOR` it shows the text without Esc.

The top box is the pick: the CLI, model and effort, the kind of task (and whether AFK guessed it), why this route, and how much of its pool is left in the current window (five hours, or a week when that is what the CLI reports; the reset shows its day when it is more than a day away). Below it is the best route on every other installed CLI, with its model, effort, score, pool headroom and cost, then the model gateway and each [local engine](local-models.md) as rows of their own (a local row's headroom column says `this PC` and its GPU).

Two kinds of line can follow the routes:

- `rule:` names the [route rules](routing.md#route-rules) that shaped the list. The Why panel says what each one removed.
- `!` warns that the selected CLI would start without the [project's instructions](instructions.md), and names the command that fixes it. It follows the selection, so moving to a CLI that has them clears it.

## Keys

| Key | Does |
|---|---|
| `↵` | start the selected route |
| `↑` `↓` or `j` `k` | pick another row |
| `tab` | step through the effort levels that CLI accepts |
| `e` | edit the prompt; `↵` routes it again, `esc` goes back |
| `y` `y` | yolo: the CLI acts without asking (press twice; a red tag shows it is on, `y` again turns it off). Only in a [trusted](permissions.md#yolo-stays-deliberate) git repository; an interactive OpenCode session keeps its own prompts. The box shows the [permission mode](permissions.md) when it isn't `ask`, and a line when the selected CLI runs a stricter one |
| `?` | the Why panel; `?` again closes it |
| `esc` or `ctrl+c` | cancel; nothing is started. From the composer you go back to it with the prompt still in the input; with `afk "prompt"` AFK exits with code 130 |

`w` (where to run) only offers this terminal for now, and says so when pressed.

`-y` or `--yes` skips the card and starts the router's pick. It is the one-shot form: when the CLI ends, AFK exits with the CLI's exit code.

## The Why panel

`?` shows the reasoning behind the selected row:

<p align="center"><img src="../assets/why.png" alt="The Why panel" width="640"></p>

- **task class**: the benchmark class the task is scored on, with the stage and risk it came from
- **benchmark**: the score used and its basis: `measured` (read from a public board), `capped`, `estimate` (a catalog figure) or `stale` (a measurement older than two weeks)
- **pool factor**: how much of the pool's window (5h or weekly) is left, and the pool state
- **pool figure**: how that figure was found: `measured (last -p)`, `measured` or `failed run` (a pool nothing reported says `usage unknown` and has no figure)
- **pacing**: for a measured plan window, where it is heading at the rate so far (left unused at the reset, or running out before it) and what [plan pacing](routing.md#plan-pacing) did to the score; `not applied` when `route.pacing` is off
- **cost class**: subscription, free, local or metered
- **effort**: the effort and, when it was raised, why
- **effective**: the final score the routes are ranked by
- **rules**: each route rule that applied to the task, what it says and how many usable routes it removed

## When a route can't start

If the chosen route can't be launched (for example a gateway route with no key set), the card says why. `r` retries, `↵` starts the next best route when there is one, `esc` cancels. If routing itself fails or times out, `r` routes again.

## During the session

Just before the CLI starts, AFK prints the launch line and Esc's empty hammock ("Esc is afk. claude has the terminal."); nothing is animated here, so the CLI starts at once. The chosen CLI runs as a child of `afk` and owns the terminal: you are in its own interface, with nothing wrapped around it. AFK waits until it exits.

## The receipt

When the CLI exits, Esc shuffles back in from the right and climbs into the hammock (about two seconds, while AFK reads pool usage and git; any key brings it home at once), then the receipt shows. Below 76 columns or with `NO_COLOR` there is no Esc, just the receipt:

<p align="center"><img src="../assets/receipt.png" alt="The receipt" width="640"></p>

- exit status and how long the session took
- the pool's headroom before and after
- files changed and commits, when you were in a git repository

Values AFK can't know show as `n/e`, never as zero. Then it asks how it went: `1` solved, `2` partly, `3` wrong pick, `↵` to skip. The answer is saved with the [run record](runs.md).

## Narrow and plain terminals

Below 40 columns, or with `TERM=dumb`, there is no card: AFK prints one line with its pick and starts it, then a plain receipt and the rating question. Without a terminal at all (a pipe, a redirect or a script), it starts the pick the same way, prints the receipt to stderr, and never waits for a rating; the run is saved without one.

Colour and animation follow your terminal: `NO_COLOR`, `TERM=dumb` or `AFK_MOTION=off` turn animation off, and over SSH the card redraws less often.

## Logos

Each route shows its CLI's logo. A local model's row shows its engine's, and a gateway's row the gateway's.

A gateway AFK can't name shows the logo of the model's family instead, drawn a little smaller with an indigo dot in the corner so it doesn't read as that vendor's own CLI or API. AFK knows these families: Qwen, DeepSeek, Llama, Gemma, Gemini, Mistral, Phi, GLM, Nemotron, MiniMax, Cohere, StepFun, Granite, LFM, Hermes, Kimi, GPT, Claude and Grok. It reads the family from the start of the model's own name, after any `owner/` and any cloud's `vendor.` prefix. A family whose word is also an everyday word has to be followed by a version or a known variant, so `qwen36-27b` is Qwen and `phi-4` is Phi, while `phi-redactor`, `gpt4all-falcon` and `step-12000` are no family. A model of no family AFK knows keeps the `GW` tag. So does every unnamed gateway row in a terminal that draws no images or only pixel marks (`AFK_LOGOS=pixel`), and the text under the image in iTerm2 and Sixel terminals is `GW` too, because there the tag says where the model runs. The "runs on" line of the route card never shows a family: it shows the gateway's own logo or `GW`.

The Local tab's Models view and the web UI's list of local models draw the family's logo, without the dot, beside each model. Where no image is drawn that is the family's two-letter tag, which for Qwen, Claude, Gemini, Kimi and Grok is the same tag their CLIs have.

Logos are drawn the best way the terminal allows:

- **kitty and Ghostty:** small images, sent once with the kitty graphics protocol and drawn with its Unicode placeholders.
- **kitty or Ghostty inside tmux:** the same images, if tmux passes them through. That needs `set -g allow-passthrough on` and 24-bit colour (`set -as terminal-features ',*:RGB'`). If either is missing, AFK says so once and draws brand-coloured tags.
- **iTerm2, WezTerm, Warp, VS Code (and Cursor and the other VS Code forks) and JetBrains IDEs:** the same images, as iTerm2 inline images. Warp doesn't draw kitty's Unicode placeholders, so `AFK_LOGOS=kitty` shows empty boxes there. VS Code draws them once `terminal.integrated.enableImages` is on; until then you see the tags underneath.
- **Terminals that draw Sixel** (foot, Windows Terminal, Konsole, xterm with Sixel, mlterm and others): the same images, as Sixel. AFK asks the terminal when it starts, and uses Sixel only when the terminal says it draws it. The size of a cell comes from the terminal's answer, or else from the window size the terminal reports to the system. xterm draws Sixel only when started as a VT340 (`xterm -ti vt340`, or `XTerm*decTerminalID: vt340`).
- **Terminals that draw no images** (Apple's Terminal, Alacritty, the Linux console, and tmux or screen without kitty or Ghostty outside): a two-letter tag in the CLI's colour. A pixel mark there would only be a couple of coloured blocks.
- **Every other terminal with colour:** AFK asks it at start whether it draws Sixel. Until it answers, and if it doesn't draw Sixel, each logo is its tag.
- **`NO_COLOR`:** a two-letter tag in the CLI's colour (`CL` claude, `CX` codex, `GK` grok, `KM` kimi, `GW` a gateway).

Bubble Tea's renderer can't carry iTerm2 or Sixel images, so AFK writes each logo into the frame as its tag in the logo's own colour and draws the image over it a moment after each frame. Every logo gets an image this way, thin line art such as grok's and kimi's included. AFK finds each logo by its tag, so it keeps every tag distinct, nudging a colour by one step where two would otherwise match. A logo the images can't safely reach, such as one on the bottom row, stays its tag. An iTerm2 image is laid on the terminal's background colour, so the tag stays under it and still reads if the terminal draws nothing, as in VS Code with images off. A Sixel image is drawn only once the terminal has said it draws Sixel, so AFK clears the tag's two cells first and fills the image's own background with the terminal's exact colour; when the terminal didn't say what that colour is, the pixels around the logo are left as the terminal has them.

AFK asks for the cursor position at each new prompt and again after a resize or a return from a full-screen tab. This lets it put logos on the right row even after a long reply. If the terminal never answers, the prompt keeps its two-letter tags. On iTerm2, the launch line also gets an image in scrollback.

Run `afk logos` to see what AFK detected in your terminal, what the terminal answers when asked, and every logo (CLIs, local engines, model families) drawn the way the TUI draws it there.

Set `AFK_LOGOS=text`, `kitty`, `iterm` or `sixel` to choose one yourself. `AFK_LOGOS=pixel` draws each logo as a pixel mark instead: the logo cut down to two cells of block characters in its own colours (logos too thin for a mark keep their tag).
