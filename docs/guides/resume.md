# Resume from here

Use a checkpoint to pick up a conversation after closing AFK or to try a different direction from an earlier turn. You keep the files in your current checkout. The next prompt starts a fresh native session.

## Save one turn

After a successful conversation turn in AFK, type `/checkpoint`. AFK saves a private note locally and prints a command like `afk resume r-3a91`. This uses no model turn.

To save after every eligible turn, enable **Config → Context → Save resume checkpoints** or run

```sh
afk config set session.checkpoints true
```

Automatic saving is off by default because these notes can contain private prompts and answers. Checkpoints require a completed, followable conversation on a native subscription in a Git checkout with a commit. Keep AFK's state folder outside that checkout. Older run records alone cannot reconstruct the original conversation. To open an existing vendor session, see [sessions](sessions.md).

## Come back tomorrow

Return to the original working folder. Run `afk resume` for its newest checkpoint, or pick one from **Usage → Runs**. Press **F** for the [Flight Recorder](autopilot.md#flight-recorder) timeline or **C** to continue from the selected checkpoint.

```sh
afk resume --list
afk resume r-3a91 --preview
afk resume r-3a91
```

The preview checks the checkout without running an agent or displaying the note. The composer waits for your next instruction. For example, type “Finish the parser tests, keeping the API we agreed on.” Use `/new` to cancel the pending resume.

- **History.** Resuming turn four of eight starts a new continuation from turn four. The earlier timeline remains available through turn eight. The new run points back to the selected turn with `resumed_from`. Later answers are excluded from the note, but changes made to files during later turns can still be present.
- **Routing.** By default AFK uses the saved CLI and model. `afk resume r-3a91 --auto` asks the router to choose an eligible native plan for the original goal. AFK identifies the destination and asks before moving the note to another CLI. If the selected route leaves its native subscription, AFK blocks the launch.
- **Changes.** AFK compares the branch, HEAD, staged changes and Git-visible working files including non-ignored untracked files. It asks for confirmation if they changed. It checks again at launch and stops if the checkout or checkpoint changed after review. No checkout, reset, patch application or replay of the old task takes place. Inspect `git status` and `git diff` before continuing if needed.
- **Limits.** Ignored files and external dependencies are outside this comparison. A dirty submodule, special file, more than 500 changed entries or more than 256 MiB of changed file contents can prevent a reliable comparison. A checkpoint cannot guarantee the agent will remember every detail.

## Privacy and removal

AFK stores the note in its state folder under `checkpoints/` in a private file (0600 on Unix). It includes the original request, bounded recent prompts and answers, changed file names and potentially a previous handoff with a diff. It can include sensitive text. Run receipts store a digest. Flight Recorder shows availability without the note. The `runs.titles` setting controls receipt titles separately.

```sh
afk config set session.checkpoints false
afk resume --forget r-3a91
```

Turning automatic saving off leaves existing notes in place. Forget deletes just the selected note. Other checkpoints, handoffs, run records and the vendor's own history remain. A later checkpoint can include earlier conversation text.
