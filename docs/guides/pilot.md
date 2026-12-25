# AFK Pilot

Use Pilot to rewrite a paragraph, explain an error or summarize notes while you work in another app. Each request gets one text answer. You choose the text to share and see who would answer before you send it.

## Try it

1. Run `afk pilot` and keep the terminal open. You can also open **Config → Web UI → Open AFK Pilot** in `afk status`. A launch from the control panel runs independently of the terminal.
2. Choose **Float** to keep Pilot above other windows. The button appears in browsers with [Document Picture-in-Picture](https://developer.mozilla.org/en-US/docs/Web/API/Document_Picture-in-Picture_API). Leave the original tab open. On tiling desktops, placement depends on your compositor’s picture-in-picture rules. Closing the floating window returns your work to that tab. The tab works on its own too.
3. Paste a short error message and choose **Explain**, or type your own question. Enter reviews the route. Shift+Enter adds a line. Use up to 16 KiB of text.
4. Check the message, destination, model and cost. **Edit** takes you back. **Try local** reviews a new route. **Send once** starts the approved task. A review expires after five minutes.
5. **Copy** a useful answer. **New request** starts fresh. **Edit request** reuses your original text without including the answer.

**Stop** or Escape cancels a pending review or run. Stopping a review invalidates the pending approval. Stopping a run cannot recall text already sent to a provider. Use the **×** on Pilot itself or Ctrl+C in the launching terminal to quit. Closing or reloading the original tab ends the browser session. Start Pilot again for a fresh link.

## Talk in a Linux terminal

Run `afk pilot talk` or open **Config → Web UI → Talk with Pilot** in `afk status`. Typing works without speech software. This terminal action is unavailable through the web server. The browser companion stays separate.

1. Start with a short question such as "What is a readiness probe?" Pilot starts in **Local only**. If you have no eligible local route, type `/auto` to include eligible plans, verified free models and gateways. This can check availability online and use plan allowance. Pilot excludes metered and extra usage.
2. Read the quoted message, model, effort, destination and cost. Type the new code to send once or press Enter to decline. AFK checks the route again before launch. If it changed, review again. You can see the answer arrive as it is written when the CLI supports streaming.
3. Try "How does it differ from a liveness probe?" AFK ranks routes using the new question. The reviewed text includes recent successful turns for context. In `/auto`, a different provider might receive those turns. Always check the preview.
4. Use `/clear` for a fresh topic or `/quit` to exit. Ctrl+C ends the session, including active recording or playback. It cannot recall a message already sent.

Pilot keeps at most four complete exchanges and 8 KiB of quoted history in memory. Older exchanges drop out first. If one exchange exceeds the limit, the next turn starts fresh. Declined, interrupted and failed replies stay out of history. Switching between `/auto` and `/local` clears history. AFK keeps route metadata. Terminal scrollback and provider records can remain. The terminal accepts one typed line up to 1,023 bytes and closes after 30 minutes at the question prompt.

### Speak and listen

- Type `/voice` and review the local helpers and model shown, including `pw-dump` as the mic finder. After you type a fresh recording code, speak when **RECORDING** appears. Press Enter to finish within 30 seconds. The recording [stays with your default microphone](pilot-voice.md#record). Read the transcript before deciding whether to send. A transcript cannot approve a send, run a slash command or control an app.
- By default, recognition uses your [local speech benchmarks](pilot-voice.md#compare-local-models). Without scores, run `afk pilot talk --model /path/to/model.bin` to choose a trusted whisper.cpp model. See `afk pilot talk --help` for language and executable options. Recognition is CPU-only. Audio stays with the local helpers. The text route is selected separately.
- Pilot may begin one transcription after 300 ms of digital silence. It checks the recording again after the microphone closes. Later nonzero samples cause a full transcription. A noisy microphone can prevent this optimization.
- Type `/speak` to approve a trusted `espeak-ng` on your PATH. Future completed answers up to 4 KiB are read through your configured audio system, with an eight-minute limit. Press Enter to interrupt playback. Wait for **You** before typing your next question because input during playback is discarded. Type `/speak` again to turn it off. Anyone nearby may hear replies. Text streams independently of readback.

Microphone and readback both start off. There is no continuous listening. Only enable speech with trusted local helpers and audio settings. AFK does not sandbox those programs or download voices or models.

## Speak a note on Linux

Run [`afk pilot voice`](pilot-voice.md) or choose **Config → Web UI → Transcribe speech** in `afk status`. Enter `bench` to compare local English models or `scores` to see past results. To record, enter a model path or `auto` for the best eligible model. Review the recording prompt and type the code. Speak after **RECORDING** appears and press Enter to finish. Review the words and copy only the part you want to use.

Voice and Writer run in your terminal. Neither the browser nor the host can launch them. The audio stays local. A gateway can receive text only if you copy it into a separate request and approve that destination. A spoken “yes” never approves an action.

## Try Writer on Linux

In `afk status`, open **Config → Web UI** and choose **Insert a note in Writer** or **Draft a note for Writer**. You can also start either mode directly from the terminal.

Use an interactive Wayland terminal. This experiment opens **one new, temporary LibreOffice Writer document**. It can insert a short note and show Print Preview. It cannot edit an existing file, save the draft or send it to a printer. The browser companion cannot start Writer.

- **Supply the exact text** with `afk pilot writer`. Press Enter at the model prompt. This skips model discovery and uses no model or plan quota.
- **Describe a note** with `afk pilot writer --compose`. Type `auto` to review one AFK draft request. Try “Write a friendly reminder about Friday’s design review at 10 AM.” You can reject the draft before Writer opens.
- **Use local Ollama** by typing an installed tag such as `qwen3:8b` at either model prompt. This opts into two local planning turns. Each gets a fixed goal and whether the note is present. With `--compose`, one separate local turn drafts the note first. Only this explicit tag workflow requires trusted Ollama at `127.0.0.1:11434` with a GGUF completion model supporting structured output. It has no AFK or remote fallback.

You need a working GlobalShortcuts portal, Bubblewrap with `--ro-bind-fd` and user namespaces, LibreOffice Writer with GTK 3, and Python 3 with LibreOffice UNO bindings. The adapter expects `bwrap`, `soffice` and `python3` in `/usr/bin`. It never installs software or downloads models.

1. Choose a mode above and enter one non-sensitive line of up to 512 bytes. Your input and any generated text appear in terminal scrollback.
2. Type the four digits shown to request a shortcut. Assign one if prompted. **Press it once to prove it works** while Writer is closed. The same shortcut now stops this run, even with another window focused. Your desktop may remember the assignment.
3. With `--compose`, check the destination, model, cost and complete prompt, then enter the terminal code to send it once. Review the draft for accuracy. Press Enter to discard it. The CLI and service may retain your request. Stop cannot recall a request already sent.
4. Enter the new terminal code to open Writer. Its controls are disabled. Check that the document is blank and review the proposed text in the terminal. To approve **insert**, wait for `›` and enter eight digits without spaces. Type the four terminal digits first, then the four from the **AFK Pilot** bar inside Writer. Press Enter alone to cancel.
5. Check the inserted note in Writer. To approve **preview**, repeat with the new pair of codes, terminal first. After Print Preview opens, press Enter to close the temporary window. No file is left behind.

With `auto`, AFK uses its **quick** task ranking for short notes. This favors lighter models and eligible free routes while considering benchmarks and plan headroom. The current quick ranking uses standard coding scores as a proxy. It has no dedicated writing-quality benchmark. Check the proposed effort and cost before you approve.

Discovery can use the network. The request goes to the reviewed CLI only after approval. Plans consume subscription allowance, free remote services still see the prompt and a gateway sees text sent through it. Pilot excludes metered and extra usage, checks the route again at launch and stops on a change or failure. Start a new run for a fresh review. On Linux, Stop also interrupts the CLI’s process group. It cannot stop a process that detached from the group or recall work already accepted by a provider.

Exact text with no model and `auto` both use fixed insert and preview steps. No model sees the document or gets a follow-up request. Even with an Ollama planner, neither your wording nor a generated note goes into planning prompts.

Pilot rejects blank or invisible-only notes. In quoted approvals you may see an escape such as `\ufe0f` for an emoji presentation selector. This makes hidden characters visible for review. Writer receives the approved text unchanged.

Writer can report an open window even when your desktop has hidden it. Pilot cannot check whether you can see it. Bring the window into view to check the document and read each fresh code, or press Enter without a code to decline. Ctrl+C or Ctrl+Z in the terminal cancels the run.

The session stops after three minutes at most once you enter the note, with up to two minutes for the task. Stop prevents future actions. An action already dispatched might finish before the window closes. Pilot never retries an uncertain edit.

Writer gets a fresh profile in a private filesystem and network namespace. It connects to your compositor as a visible Wayland client and can take focus. Pilot does not capture your screen, inspect other windows, paste from your clipboard or simulate input. Use a trusted desktop and system packages. If the shortcut cannot be verified, no Writer window opens. See `afk pilot stop-test` below. A closed window, changed document or lost portal ends the task.

## Inspect a Linux window

Run `afk pilot inspect` in a desktop terminal, or open **Config → Web UI → Inspect a Linux window** in `afk status`. This separate read-only tool checks what Pilot can recognize. Selecting a window here never grants control.

1. Find the app in the list. Each row is a window. The process name and ID are hints, and **active** reflects what the app reported. Two windows can look alike because Pilot never asks for their titles. Press Enter without a number to cancel if unsure.
2. Type the window number and press Enter. Pilot checks that window again and counts supported editable fields, buttons and toggles. A closed window or changed identity requires a new selection. Some apps, including GTK 4 apps, omit the enabled flag. Pilot lists these controls separately under **Enabled state unconfirmed**.
3. Read the results in your terminal. A zero means no matching controls were reported. It does not rule out controls you can see on screen. A shortcut portal marked **advertised** means the service reported a version. No shortcut has been registered or tested.

Pilot uses the existing Linux accessibility bus (AT-SPI). It skips password roles, document trees, terminals and unfamiliar branches. A masked field that an app describes as ordinary text can still count as a field. Pilot requests no labels or field values, takes no screenshots and sends no input. It makes no model call, keeps no inventory file and shares no results with the browser companion. Process hints can remain visible in your terminal scrollback.

If the list is empty or partial, check that you are in the desktop session and that the app exposes accessibility information. Try a simple native app. Pilot uses a local Unix socket from `AT_SPI_BUS_ADDRESS` if set, otherwise `$XDG_RUNTIME_DIR/at-spi/bus`. Other layouts may be unavailable. Large, changing or unresponsive windows can exceed the inspection limits. The command will not start accessibility services, change permissions or fall back to screen capture. The text companion works independently on supported platforms.

## Test a global Stop shortcut

Run `afk pilot stop-test` on Linux or use **Config → Web UI → Test Pilot Stop** in `afk status`. This checks whether your desktop can send a global shortcut to Pilot while another app has focus. It runs a separate test with no app actions, model calls or screen access. The browser companion still uses its own Stop button or Escape.

1. Type `test` and press Enter to start. A blank line cancels before AFK requests a shortcut. Your desktop may remember a shortcut choice for future sessions.
2. If your desktop prompts you, choose an unused shortcut for **Stop AFK Pilot**. Wait for the terminal to say which shortcut to press. If the desktop supplies no key description, use the binding you assigned. Switch to another app and press that shortcut. Pilot receives a shortcut event and does not record your keystrokes.
3. Look for **Stop received**. The test ends after one activation. Ctrl+C cancels and the test times out after 90 seconds, including setup. No active shortcut remains in Pilot. A successful test applies only to that session and grants no control permissions.

This needs a running Linux desktop portal supporting GlobalShortcuts. Some compositors require a manual shortcut assignment. If no shortcut is available, the binding changes, or the portal disconnects, the test cannot verify Stop. AFK never edits your compositor settings. Ordinary launches and `pilot inspect` never request a shortcut.

## What can leave this machine?

- The browser companion takes typed or pasted text. It cannot see the active app, capture the screen, read the clipboard on its own, record audio, edit files or click for you. A new tab starts with an empty draft.
- Review uses AFK's normal model, account and availability checks. It sends no task to a model. A plan route consumes subscription allowance when you send. A free remote route still shares text with its provider. A gateway sees text sent through it. Pilot refuses routes marked metered, extra usage or unknown cost, even when metered routing is enabled elsewhere.
- Pilot requires an identifiable local engine. A loopback address alone cannot establish that inference stays on this computer. For Ollama, Pilot checks the selected tag again just before starting the CLI. A missing response, remote model or loss of tool support stops the send. This relies on a trusted daemon and a stable tag after that last check. See [local models](local-models.md).
- Native Codex requires a confirmed ChatGPT sign-in. Pilot skips native Claude routes with custom endpoint, billing or cloud-provider overrides. Configure a separate gateway for a custom endpoint. Check the CLI’s own subscription and overage settings too. AFK can only check [what the harness reports](pools.md).
- **Local only** limits the model endpoint to a loopback engine. Currently this needs Claude Code as the harness and an eligible [local engine](local-models.md). AFK uses separate local settings without the plan login. The switch stays on across requests in that window. Discovery and the CLI itself can still use the network.
- AFK starts the approved CLI in answer mode in an empty temporary folder, with tools, MCP and skills off. Only compatible CLIs and versions qualify. Each run rechecks the destination and cost. A changed route requires a new review. Failure never sends the same request to a second model.
- Pilot uses your user-level AFK configuration. The folder you launched from supplies no project context or project rules. Use the [composer](route-card.md) for repository work. AFK records route and timing metadata in `afk runs` for launched tasks, without the prompt, answer or a resume ID. Configured run hooks can receive route and outcome metadata. Pilot omits provider diagnostics from hooks and saved routing signals because they may repeat private text. CLI and provider retention policies still apply.

## Connection and troubleshooting

Pilot ships inside the AFK binary. It starts a temporary local listener only when opened, independent of `afk host` and `web.enabled`. Its page has no access to the host settings or queue. The launch link works once for two minutes. Keep it private. The session expires after 30 minutes without a request. If Pilot cannot confirm a shutdown, use Quit again or stop the launching process. Reviews time out after one minute and runs after ten.

- If the browser doesn't open, run `afk pilot --print` and paste the private link into a browser on this computer. Use the same option to choose a different browser for Float.
- If a route is unavailable, check `afk harness` and `afk local engines`. Local only never falls back to a plan. Check the model before approving a new route.
- Pilot is separate from [Autopilot](autopilot.md), which runs verified coding tasks in worktrees.
