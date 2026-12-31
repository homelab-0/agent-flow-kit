# AFK Pilot

Use Pilot’s text companion to rewrite a paragraph, explain an error or summarize notes while you work in another app. Each request gets one text answer. You choose the text to share and see who would answer before you send it.

| Command | What opens |
| --- | --- |
| `afk pilot --text` | the text companion in your default browser |
| `afk pilot --print` | nothing. It prints a private link to the text companion, which works once within two minutes |
| `afk pilot` | the [voice panel](#search-by-voice-on-sway-or-hyprland) on Sway or Hyprland if Quickshell and a supported Chromium or Chrome are installed. Elsewhere, the text companion |
| `afk pilot drive` | a session in your terminal that [does a goal on your desktop](#let-it-work-on-your-desktop) (Linux with Wayland) |
| `afk pilot talk` | a [conversation in your terminal](#talk-in-a-linux-terminal) on Linux |

**Browser companion** in `afk status` (**Config → Pilot**) always opens the text companion. If you prefer typing, use `afk pilot --text` every time and skip the voice setup.

## Try it

1. Run `afk pilot --text` and keep the terminal open. You can also open **Config → Pilot → Browser companion** in `afk status`. A launch from the control panel runs independently of the terminal.
2. Choose **Float** to keep Pilot above other windows. The button appears in browsers with [Document Picture-in-Picture](https://developer.mozilla.org/en-US/docs/Web/API/Document_Picture-in-Picture_API). Leave the original tab open. On tiling desktops, placement depends on your compositor’s picture-in-picture rules. Closing the floating window returns your work to that tab. The tab works on its own too.
3. Paste a short error message and choose **Explain**, or type your own question. Enter reviews the route. Shift+Enter adds a line. Use up to 16 KiB of text.
4. Check the message, destination, model and cost. **Edit** takes you back. **Try local** reviews a new route. **Send once** starts the approved task. A review expires after five minutes.
5. **Copy** a useful answer. **New request** starts fresh. **Edit request** reuses your original text without including the answer.

**Stop** or Escape cancels a pending review or run. Stopping a review invalidates the pending approval. Stopping a run cannot recall text already sent to a provider. Use the **×** on Pilot itself or Ctrl+C in the launching terminal to quit. Closing or reloading the original tab ends the browser session. Start Pilot again for a fresh link.

## Let it work on your desktop

`afk pilot drive "GOAL"` looks at your screen, uses your mouse and keyboard and looks again until the goal is met. Without a goal it asks for one. It needs a Wayland desktop that lets programs capture the screen, use a virtual mouse and keyboard, and see which window has the focus, such as Sway or Hyprland. If something is missing, it says what and does not start.

1. Run `afk pilot drive`. The first time, it asks for the key that stops AFK from any window. Press `↵` to take the one it suggests. You can change it later in `afk`, **Config → Pilot**.

   AFK can claim keys on Hyprland and Sway. It has them only until the session ends, and changes no file of your desktop. On another Linux desktop, make a shortcut for `afk pilot stop` in its own settings.

   If you once added a line for `afk pilot stop` to your Sway or Hyprland configuration, it still stops AFK. You can remove it and let AFK claim the key, unless you use the [voice panel](#set-up-your-stop-key).

   Leave full screen, or put Pilot's window on another workspace: a program in full screen can hide AFK's questions.
2. If you have more than one monitor, AFK asks which one it may use. It sees and uses only that one. Type its number and press Enter. `--monitor NAME` skips this question.

   Then the first screen shows which monitor AFK sees, which CLI, model and place get the pictures, and what that costs. AFK takes no picture before you type `yes`. `--local` sends pictures only to a model on this computer.

   Try your Stop key here once: AFK should end. If it doesn't, for example because the terminal runs in a container, use Ctrl+C in Pilot's window. Then start again with `afk pilot drive "GOAL"`.
3. Watch it work. The terminal shows what AFK says and each action. Type a line to correct it, or [say it](#talk-while-it-works). After a line AFK waits 5 seconds, in case you go on. After that the keyboard goes back to the program, and what you type goes there. So click into Pilot's window before you type again, or use your Stop key.
4. AFK asks before steps that can't be undone, such as sending or deleting, and shows the exact step. Only `yes` runs it, given after you could read or hear the question. If the focus is in the window that AFK used last, it comes to Pilot's window for your answer. That can also happen if you click into your own window right after AFK did something. From any other window you have to click there, and the question says so. If you type without that, your keys go to the other window, where Enter can press a button. What you type in its first half second, a line you had begun before, or a pasted `yes` does not count. If the model forgets to ask, AFK still does when the step's own words or keys sound like one.
   A second conversation checks every other click, drag, key, very short text or text that presses Enter or Tab before it runs. The arrows, Tab, Escape and the like get none. It gets the same picture with the place marked, and the steps that run just before. It didn't choose the step, so it can notice that an "OK" would delete something. It can only add a question, and you see its reason in quotes. If this check fails, AFK asks you, and after three failures in a row it ends the task.
   If you refuse a step or don't answer, AFK asks again when that step comes back, until you give a correction or a new goal. What you say in answer to the question, such as "no thanks", or as the reason after a no, still refuses that step. After a no, AFK waits up to 20 seconds for you to say why. Press Enter to let it go on sooner.
   A second after your `yes`, AFK puts its own window and the focus back as they were, and compares the screen with the picture the model chose the step on. If more changed than one or two things as small as a cursor or the seconds of a clock, for example because a list moved, it doesn't do the step. It looks again and asks again. The same happens if you type or turn to the window again after your `yes`, or if anything changes near the target, even a timer. Near is an eighth of the screen's longer side up and down, at any place from left to right. A bar along the top or bottom edge, up to a 26th of the longer side high, may change unless the target is in it or right beside it. For a key, the target is where the model says it acts. After three times in a row it ends the task and says why and where, so pause videos and other things that keep moving. A question closes an open menu, so a step in one can't get its yes. AFK then tells the model to use a key or another way.
   **None of this is a guarantee.** The second look is a model too and can be wrong, or be misled by text on the screen. AFK can also miss a tick, a short name or one digit of an amount that isn't near the target. Along the top and bottom edge it can miss even a long name right above the button. Start with things you can undo, and stay at the computer.
5. When AFK says it is done, check the result yourself. Then type the next goal, or `end`.

To stop at once, press your Stop key in any window. Or click into Pilot's window and press Ctrl+C, or type `stop` and press Enter. Without a running task, each of them ends the session, but not within 5 seconds of an earlier stop. If `afk pilot stop` says that it is not known whether AFK stopped, press Ctrl+C in Pilot's window.

If AFK notices that your desktop took a key back, Pilot's window says so. For the Stop key AFK also says it aloud once, if it can speak. Ctrl+C in Pilot's window still stops it.

The model can't press the keys you chose in AFK's settings. It can press a shortcut you made in your desktop's own settings. A command or program it starts could also turn the microphone on or take your key away. AFK asks about the commands it recognizes, but it can't recognize all, for example one that is typed in pieces.

AFK's router picks the model as usual, among those that take pictures. If it has to move to another model or place, AFK asks you first. The same goes for the second look. It costs a second look at the picture for each step it checks, and the first screen says who takes it. Everything on the chosen monitor is in the pictures, so close what the model must not see. AFK keeps no goals or pictures, but your CLI and its provider have their own rules.

Keep the terminal open on the same desktop or use SSH. AFK never sends the model's keys to the window it was started from. It sends keys only to a window that the model clicked in, or that had the focus in the picture it saw. Key combinations that start with Super always go to the desktop, so the model can open a launcher. If AFK loses track of your windows, it ends the task and tells you. Then you have to type the next goal, because that shows AFK which window is its own. When you turn to Pilot's window, the task and its time limit wait until you leave the window. They also go on a second after a `yes` or an empty line, 5 seconds after another line, and 20 seconds after a no, after each line that says why, or if you type nothing. A line you have begun has no limit. After a wait of 2 seconds or more, AFK looks again before its next step. Over SSH it finds your desktop by itself if there is only one. If this desktop can't tell AFK that it is locked, the first screen says so. Then stop AFK before you lock it.

### Talk while it works

You can also say goals, corrections, answers and "stop", in English. AFK reads a goal back and starts only after your `yes`, spoken or typed. Click into Pilot's window before you type it. If something else was said meanwhile, AFK asks once more after your `yes` and needs another one. On loudspeakers its own voice can pass for that. If that happens twice, it asks you to type the `yes`, which always works. If it heard you wrong, just say the goal again. After 20 seconds without an answer it drops the goal.

To set this up, run `afk`, open **Config → Pilot → Voice** and press Enter. It shows what is missing and gets most of it for you, asking before each step. AFK needs:

- a microphone and PipeWire with `pw-record` and `pw-dump`
- `whisper-cli` and a speech model, as in [speech for the voice panel](pilot-voice.md#speech-for-the-voice-panel). `ggml-base.en-q5_1.bin` gets far more goals right than the tiny model, and AFK takes it first
- `espeak-ng` to read aloud. Without it, AFK only writes, and you type every `yes`

If something is missing, the first screen says so and you type. `afk pilot drive --no-voice` neither listens nor speaks.

The first screen names the microphone, and your typed `yes` there turns it on for 30 minutes at most. From then on it also hears other people and videos. Between tasks, AFK can then ask about a goal that nobody meant. During a task, what it hears counts as a correction. Your computer turns the sound into words and doesn't save or send it. AFK also takes in what the computer plays, only to take that out of what it hears. The words go to the model that gets the pictures. Over SSH, it is the microphone of the computer that AFK works on.

A line at the top says if the microphone is listening, muted, or off and why. While AFK takes a picture, it only says that this comes back in a moment. That usually takes less than a second, but can take a few while the screen keeps moving. What you say and what you type count the same. If you do both, the first one counts. A spoken `yes` counts once AFK has read the whole question aloud. To finish, type `end`.

**Ctrl+T** mutes the microphone and turns it on again, but only while Pilot's window has the keyboard. Your key from **Config → Pilot → Talk to Pilot** does the same from any window, and, if it can speak, AFK says whether the microphone is on. It never answers a question or starts a session. Within a second of the last press, or while the microphone is still closing, it only mutes. If that cuts you off in mid-sentence, AFK ends the task, as you may have said "stop". While AFK waits for a yes, mute with AFK's own key, not on the headset or in the sound settings. If AFK's reading voice is muted by itself in the sound settings, AFK thinks that you heard it.

Use a headset if you can. On wireless loudspeakers the sound comes late, and AFK can then take its own voice for yours and act on it as a correction. On any loudspeakers a spoken "stop" can take a few seconds, so type it or press your Stop key.

## Search by voice on Sway or Hyprland

Bare `afk pilot` can open the ESC voice panel. It listens through one microphone, searches Google in its own Chromium window, opens a result you name and quotes short passages from it. It understands a small set of English requests. No AI chat provider is connected to the panel, so it uses no plan quota and can't answer general questions. Use the text companion or [`afk pilot talk`](#talk-in-a-linux-terminal) for those.

### What the panel needs

- **Sway or Hyprland** on Wayland, with **Quickshell** on your `PATH`.
- **Linux 6.5 or later**, normally. The Stop key test needs the `SO_PEERPIDFD` socket option, added in that version, to check the process that sends the press. `afk pilot --text` is available without it.
- **Chromium or Google Chrome** from a system package. Pilot doesn't use Snap or Flatpak versions. It opens a sandboxed window with a new temporary profile. Your everyday browser profile, sign-ins and extensions stay out of it.
- **PipeWire** with `pw-dump`, a `pw-record` that supports `--raw`, and a default microphone.
- **whisper.cpp** with `whisper-cli` on your `PATH` and an English model. See [speech for the voice panel](pilot-voice.md#speech-for-the-voice-panel).
- **`espeak-ng`** is optional. If it is on your `PATH`, Pilot reads replies aloud. The panel has no switch for this. Without `espeak-ng`, replies appear as text only.

AFK installs none of these and edits no desktop, sound or browser settings files. While it runs, it asks your compositor for a temporary rule that keeps the Pilot browser from taking keyboard focus.

If Quickshell, a usable browser or a supported desktop is missing, bare `afk pilot` opens the text companion. If the desktop settings contradict each other, Pilot stops and explains what to check. A missing microphone or speech model is reported in the panel.

### Set up your Stop key

This is only for the voice panel. `afk pilot drive` takes its keys [from the settings](control-panel.md#pilot).

The panel needs a global shortcut that you create yourself. It runs `afk pilot stop` and ends the session from any app.

1. Run `command -v afk` to find the installed program. Use that full path in the shortcut, because your desktop may have a different `PATH` from your terminal.
2. Pick a key combination you don't use yet and add it to your own desktop configuration. Keep your other shortcuts as they are. Replace `/path/to/afk` in these examples. If your desktop version uses another format, follow its own guide.

   ```text
   # Sway
   bindsym Mod4+Shift+Escape exec /path/to/afk pilot stop

   # Hyprland
   bind = SUPER SHIFT, Escape, exec, /path/to/afk pilot stop
   ```

3. Reload your desktop configuration. Make sure you have no Pilot voice session running anywhere, including in another terminal, because this command can end it. Then run `/path/to/afk pilot stop` once. A message that no session is waiting means the path works.

The panel tests the key itself at the start of every session. [`afk pilot stop-test`](#test-a-global-stop-shortcut) checks a different shortcut that your desktop portal provides. Passing that test says nothing about this key.

### Start a session

Use a headset if you can. Speakers can feed Pilot's own replies back into the microphone. Pilot tries to ignore that echo and may ask you to repeat something you did say.

1. Run `afk pilot` in a terminal and keep it open. The panel appears at the bottom right. Use the pointer for its buttons, since it never takes keyboard focus.
2. Read the terms and the microphone name. **Start** accepts them for one session of up to 30 minutes. That covers listening, local speech recognition, spoken replies, the Pilot browser and the pages you ask for. Each search still needs its own approval.
3. Pilot asks to test your Stop key. Choose **Allow once** first, then tap the key once within 90 seconds. This approval covers only the key test and allows no search. Holding the key down can repeat the command and end the session. Pilot doesn't listen or go online until the key works.
4. Wait for **Listening** and keep the Pilot browser window visible. There is no wake word. Pilot tries to understand everything the microphone hears, including other people. Saying "Hey ESC" first is optional.

| You can say | Pilot does |
| --- | --- |
| "Search for desk lamps" | asks you to approve those words, then searches Google |
| "Actually, focus on wireless ones" | asks you to approve a refined version of the last search |
| "Open Google" | opens the Google home page |
| "Open the second result" | opens that result. You can ask for the first to the fifth. Marked ads and duplicate links don’t count |
| "Scroll down" or "Scroll up" | scrolls the results or the open page |
| "Summarize this page" | quotes a short passage |
| "How much does it cost?" or "How long does the battery last?" | quotes a price or battery life if it finds one |
| "Stop" | cancels the current request |

### Approve each search

The panel shows the exact words it would send to Google, with **Allow once** and **Decline**. Read them every time. Speech recognition can mishear a name or number, and it can pick up words meant for someone else. An approval works for one search, even if you repeat the same words. A spoken "yes" never approves anything. Talking while the question is open usually withdraws it.

Opening Google, opening a result, scrolling and reading have no second question. Your spoken request is enough. Look at the result's title and site in the Pilot browser before you ask Pilot to open it.

### Stop, mute or end

| Control | Effect | Afterward |
| --- | --- | --- |
| Say "Stop" | cancels the current request once Pilot has recognized the word | the session and microphone stay on |
| **Stop** in the panel | cancels the current request without waiting for speech recognition | the session and microphone stay on |
| **Mute** | closes the microphone. If it cuts off something you are saying, Pilot also stops the pending work. In a quiet moment, work already started can continue | **Unmute** opens the microphone again |
| **End** | ends the session and closes the microphone and Pilot browser | the panel stays open |
| Your global Stop key | ends the session from any app | the panel stays open |
| **×** or Ctrl+C in the terminal | ends the session and quits Pilot | start again with `afk pilot` |

End the session before you lock the screen or step away. Check **Mic on**, **Muted** or **Mic off** in the panel to see what the microphone is doing. The level bar shows sound arriving. Mute affects Pilot's recording only. Pilot doesn't change your system volume, your microphone settings or the sound of other apps.

No Stop can recall a search or page request that has already been sent. After a Stop, Pilot forgets the last search and may skip the next thing you say. Repeat the whole request if that happens.

### Try a supervised session

Stay at the computer for the whole test and use topics you don't mind sharing with Google. If you need to lock the screen or step away, end the session first. Search results and websites change, so yours will differ. You can decline, stop or end at any step.

Never click through a consent page or sign in during this test. If a page asks for either, choose **End** and try again another time.

First [start a session](#start-a-session), pass the Stop key test and wait for **Listening**. The **Allow once** you chose for the key test approved no search. The five turns below include two Google searches, and each one asks you separately.

1. Say "Hey ESC, open Google and search for the best mechanical keyboards." The question should show exactly "the best mechanical keyboards". Choose **Allow once** if it does or **Decline** if it doesn't. Wait for the results. If Pilot mishears the greeting and no question appears, wait until the panel shows **Listening** again. Then try once without "Hey ESC".
2. Say "Actually, focus on wireless ones." A new question should show exactly "the best wireless mechanical keyboards". Choose **Allow once** only if it does. Wait for the revised results.
3. Look at the revised Google page in the Pilot browser. The panel reports only how many results Pilot found. Pilot skips marked ads and duplicate links, so its numbering can differ from the page. If the second web result is unclear or you don't want to visit its site, choose **End** and finish here. Otherwise, note its title and site, then say "Open the second result." It opens on your voice alone, with no new question. Compare the title and site that open with the result you meant. If they don't match, choose **End**.
4. Say "Can you summarize this for me?" Compare the short quotation with the page.
5. Say "Stop." If Pilot reads replies aloud, say it while the quotation is being read and check whether the voice stops. Pilot can miss a spoken Stop. Use **Stop** in the panel if it does.

Stopping a task leaves the microphone on. Now press your global Stop key to end the session. Check that the panel shows **Mic off** and that the Pilot browser has closed. **End** in the panel also ends a session, but using it here wouldn't check your key. Choose **×** to quit.

If a search was wrong or declined, don't go on to the next turn. The earlier results may still be open, and "the second result" could mean that list. For turn 1, say the whole sentence again. For turn 2, say "Search for the best wireless mechanical keyboards." Check the new question before you allow it.

Page answers are short quotations. They can leave out conditions, corrections or other context, and Pilot may find nothing to quote. Read the page itself before you rely on an answer.

### If Pilot refuses or stops

| What happens | What to do |
| --- | --- |
| **Start** is off | Read the note above the buttons. All the terms must be visible at the same time, so scrolling to the bottom isn't enough if they don't fit. Make more space with a larger screen or a lower display scale |
| **Retry** appears | Connect or choose a default microphone, then press it. Retry only looks for a microphone |
| The Stop key test fails | Check the shortcut and press **Start** again. Choose **Allow once**, then tap the key once within 90 seconds. Pressing it earlier ends the setup |
| You declined a search or it was misheard | Say the complete search again. Pilot sent nothing for the declined one |
| Pilot says it may have heard its own voice | Repeat your request. A headset helps |
| The page needs you | Pilot never answers consent, sign-in or challenge pages, and they may not work in its window. Ask for the search again later or choose **End** |
| The browser window isn't visible | Bring it into view and ask again |
| Pilot couldn't verify a result | Check the browser before you repeat the request, because the first attempt may have reached the site |
| The microphone changed or the computer slept | The session ends. Check the microphone name and press **Start** again |
| Pilot warns that its browser or profile may remain | Quit the panel with **×** and check the Pilot browser before you run `afk pilot` again. The panel refuses to start another session after this warning |
| You would rather type | Quit and run `afk pilot --text` |

### What the voice panel shares

- **Audio.** Local programs record and transcribe your speech. AFK uploads no audio and saves no recording or transcript. PipeWire decides where sound comes from and goes, so check any virtual or network devices you use. People nearby can hear spoken replies. The [local speech limits](pilot-voice.md#privacy-and-limits) apply here too.
- **Search words.** Google gets the words after you choose **Allow once**. Once they are in the search field, nothing can take them back.
- **Websites.** Google, the sites you open and other services those pages load receive ordinary web traffic, including your network address. They can keep logs. Closing Pilot doesn't erase those.
- **Accounts.** The Pilot browser starts signed out, and Pilot doesn't sign in or browse your personal accounts. Don't sign in there yourself. The window is muted and refuses downloads and permission requests. Pilot tries to remove its temporary profile when the session ends and warns you if its browser or browsing data may remain.

## Talk in a Linux terminal

Run `afk pilot talk` or open **Config → Pilot → Talk in the terminal** in `afk status`. Typing works without speech software. This terminal action is unavailable through the web server. The browser companion stays separate.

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

In `afk pilot talk`, microphone and readback both start off and there is no continuous listening. Only enable speech with trusted local helpers and audio settings. AFK does not sandbox those programs or download voices or models.

## Speak a note on Linux

Run [`afk pilot voice`](pilot-voice.md) or choose **Config → Pilot → Transcribe speech** in `afk status`. Enter `bench` to compare local English models or `scores` to see past results. To record, enter a model path or `auto` for the best eligible model. Review the recording prompt and type the code. Speak after **RECORDING** appears and press Enter to finish. Review the words and copy only the part you want to use.

Voice and Writer run in your terminal. Neither the browser nor the host can launch them. The audio stays local. A gateway can receive text only if you copy it into a separate request and approve that destination. A spoken “yes” never approves an action.

## Try Writer on Linux

In `afk status`, open **Config → Pilot** and choose **Writer: insert a note** or **Writer: draft a note**. You can also start either mode directly from the terminal.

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

Run `afk pilot inspect` in a desktop terminal, or open **Config → Pilot → Inspect a window** in `afk status`. This separate read-only tool checks what Pilot can recognize. Selecting a window here never grants control.

1. Find the app in the list. Each row is a window. The process name and ID are hints, and **active** reflects what the app reported. Two windows can look alike because Pilot never asks for their titles. Press Enter without a number to cancel if unsure.
2. Type the window number and press Enter. Pilot checks that window again and counts supported editable fields, buttons and toggles. A closed window or changed identity requires a new selection. Some apps, including GTK 4 apps, omit the enabled flag. Pilot lists these controls separately under **Enabled state unconfirmed**.
3. Read the results in your terminal. A zero means no matching controls were reported. It does not rule out controls you can see on screen. A shortcut portal marked **advertised** means the service reported a version. No shortcut has been registered or tested.

Pilot uses the existing Linux accessibility bus (AT-SPI). It skips password roles, document trees, terminals and unfamiliar branches. A masked field that an app describes as ordinary text can still count as a field. Pilot requests no labels or field values, takes no screenshots and sends no input. It makes no model call, keeps no inventory file and shares no results with the browser companion. Process hints can remain visible in your terminal scrollback.

If the list is empty or partial, check that you are in the desktop session and that the app exposes accessibility information. Try a simple native app. Pilot uses a local Unix socket from `AT_SPI_BUS_ADDRESS` if set, otherwise `$XDG_RUNTIME_DIR/at-spi/bus`. Other layouts may be unavailable. Large, changing or unresponsive windows can exceed the inspection limits. The command will not start accessibility services, change permissions or fall back to screen capture. The text companion works independently on supported platforms.

## Test a global Stop shortcut

Run `afk pilot stop-test` on Linux or use **Config → Pilot → Test a global shortcut** in `afk status`. This checks whether your desktop can send a global shortcut to Pilot while another app has focus. It runs a separate test with no app actions, model calls or screen access. The browser companion still uses its own Stop button or Escape.

1. Type `test` and press Enter to start. A blank line cancels before AFK requests a shortcut. Your desktop may remember a shortcut choice for future sessions.
2. If your desktop prompts you, choose an unused shortcut for **Stop AFK Pilot**. Wait for the terminal to say which shortcut to press. If the desktop supplies no key description, use the binding you assigned. Switch to another app and press that shortcut. Pilot receives a shortcut event and does not record your keystrokes.
3. Look for **Stop received**. The test ends after one activation. Ctrl+C cancels and the test times out after 90 seconds, including setup. No active shortcut remains in Pilot. A successful test applies only to that session and grants no control permissions.

This needs a running Linux desktop portal supporting GlobalShortcuts. Some compositors require a manual shortcut assignment. If no shortcut is available, the binding changes, or the portal disconnects, the test cannot verify Stop. AFK never edits your compositor settings. Opening Pilot and running `pilot inspect` never request a shortcut from the desktop. The voice panel uses a [key you set up yourself](#set-up-your-stop-key) that runs `afk pilot stop`. This test doesn’t check that key.

## What can leave this machine?

- The voice panel has its own [list of what it shares](#what-the-voice-panel-shares). The points below cover the text modes.
- The browser companion takes typed or pasted text. It cannot see the active app, capture the screen, read the clipboard on its own, record audio, edit files or click for you. A new tab starts with an empty draft.
- Review uses AFK's normal model, account and availability checks. It sends no task to a model. A plan route consumes subscription allowance when you send. A free remote route still shares text with its provider. A gateway sees text sent through it. Pilot refuses routes marked metered, extra usage or unknown cost, even when metered routing is enabled elsewhere.
- Pilot requires an identifiable local engine. A loopback address alone cannot establish that inference stays on this computer. For Ollama, Pilot checks the selected tag again just before starting the CLI. A missing response, remote model or loss of tool support stops the send. This relies on a trusted daemon and a stable tag after that last check. See [local models](local-models.md).
- Native Codex requires a confirmed ChatGPT sign-in. Pilot skips native Claude routes with custom endpoint, billing or cloud-provider overrides. Configure a separate gateway for a custom endpoint. Check the CLI’s own subscription and overage settings too. AFK can only check [what the harness reports](pools.md).
- **Local only** limits the model endpoint to a loopback engine. Currently this needs Claude Code as the harness and an eligible [local engine](local-models.md). AFK uses separate local settings without the plan login. The switch stays on across requests in that window. Discovery and the CLI itself can still use the network.
- AFK starts the approved CLI in answer mode in an empty temporary folder, with tools, MCP and skills off. Only compatible CLIs and versions qualify. Each run rechecks the destination and cost. A changed route requires a new review. Failure never sends the same request to a second model.
- Pilot uses your user-level AFK configuration. The folder you launched from supplies no project context or project rules. Use the [composer](route-card.md) for repository work. AFK records route and timing metadata in `afk runs` for launched tasks, without the prompt, answer or a resume ID. Configured run hooks can receive route and outcome metadata. Pilot omits provider diagnostics from hooks and saved routing signals because they may repeat private text. CLI and provider retention policies still apply.

## Connection and troubleshooting

This section covers the text companion. It ships inside the AFK binary and starts a temporary local listener only when opened, independent of `afk host` and `web.enabled`. Its page has no access to the host settings or queue. The launch link works once for two minutes. Keep it private. The session expires after 30 minutes without a request. If Pilot cannot confirm a shutdown, use Quit again or stop the launching process. Reviews time out after one minute and runs after ten.

- If the browser doesn't open, run `afk pilot --print` and paste the private link into a browser on this computer. Use the same option to choose a different browser for Float.
- If a route is unavailable, check `afk harness` and `afk local engines`. Local only never falls back to a plan. Check the model before approving a new route.
- Pilot is separate from [Autopilot](autopilot.md), which runs verified coding tasks in worktrees.
