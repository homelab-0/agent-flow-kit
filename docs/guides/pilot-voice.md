# Pilot voice

`afk pilot voice` turns one short recording into text on your own computer. It runs on Linux, in a terminal, on the CPU. You get a transcript to read and copy. AFK never sends it, runs it or treats it as an approval.

To search the web by voice, see the [voice panel](pilot.md#search-by-voice-on-sway-or-hyprland) and its [speech setup](#speech-for-the-voice-panel). For a back-and-forth conversation, use [`afk pilot talk`](pilot.md#talk-in-a-linux-terminal) and type `/voice`. You can approve sending the transcript with recent context after you review the text and destination. Typing works without speech software in both `afk pilot talk` and the text companion, `afk pilot --text`.

## Set it up from AFK

On Linux, open `afk`, go to the **Config** tab, select **Voice** and press `↵`. AFK shows what is missing and offers to get it, one thing at a time. Nothing is downloaded or installed without your yes.

- **The speech model** is whisper.cpp's base model for English: 57 MB from huggingface.co, MIT licence. AFK saves it as `ggml-base.en-q5_1.bin` in `~/.local/share/afk/voice` and keeps it only if its size and SHA-256 are right.
- **The programs** come from your system's packages. AFK shows the command and runs it in your terminal, where your system asks for your password.

### Get the programs

AFK needs `whisper-cli` to understand you and `espeak-ng` to read aloud. The package `espeak-ng` has the second one. `whisper-cli` is in `whisper-cpp` on Arch and systems based on it, in `whisper.cpp` on Ubuntu 26.04 and in `whisper.cpp-tools` on later Ubuntu releases and Debian 14.

Older Ubuntu and Debian releases have no package with it, and Fedora's `whisper-cpp` has only the libraries. AFK offers no command on systems whose files are read-only, such as Fedora Silverblue and SteamOS. Without a package, [build whisper.cpp](https://github.com/ggml-org/whisper.cpp#quick-start) and put `whisper-cli` in a folder on your `PATH`. Then open **Voice** again.

## What you need

- **whisper.cpp**, with its `whisper-cli` program on your `PATH`. Pass `--whisper FILE` if it lives elsewhere.
- **A whisper.cpp model file**, from the setup above or one you downloaded yourself.
- **`pw-record` with `--raw` support**, for the microphone. It comes with PipeWire. Releases such as 1.0 and 1.2 lack this option and 1.4 has it. File input doesn't need it.
- **`pw-dump`**, also from PipeWire, for the microphone. AFK uses it to find your default microphone and won't record without it.

AFK downloads the model and installs programs only in the setup above, each after your yes. It never does so while you use voice.

For English, try [`ggml-tiny.en-q5_1.bin`](https://huggingface.co/ggerganov/whisper.cpp/tree/5359861c739e955e79d9a303bcbc70fb988958b1) first. For another language, pick a multilingual model without `.en` in its name and pass `--language`.

In a CPU smoke test on a Ryzen 9 9950X3D with whisper.cpp v1.9.6, Tiny (31 MiB) took a median 0.25 seconds and Base (`ggml-base.en-q5_1.bin`, 57 MiB) took 0.49 seconds. Both returned the same words with different punctuation. These are five runs per model of the file command below on the same [11-second English sample](https://github.com/ggml-org/whisper.cpp/tree/v1.9.6/samples). One clip cannot predict accuracy on your voice. Compare names, numbers and missed words on a representative clip before choosing.

Choose a model directly or let AFK use speech measurements on this machine. Text benchmarks have no effect on transcription. There is no online fallback. To rewrite a transcript, copy the reviewed text into Pilot and check the proposed text route before sending.

## Compare local models

Prepare a trusted folder of 3 to 32 clips. Use distinct recordings that include names, numbers and corrections. For each `name.wav`, write what you said in `name.txt` in UTF-8. Use 16 kHz mono 16-bit PCM WAVs of up to 30 seconds. Include at least three speech clips. For example, the following folder also contains one noise control.

| Audio | Matching reference | File contents |
| --- | --- | --- |
| `stop.wav` | `stop.txt` | `[exact] Stop` |
| `name.wav` | `name.txt` | `[exact] Ask Simone about Tuesday` |
| `note.wav` | `note.txt` | `Please make the reminder a little shorter` |
| `fan.wav` | `fan.txt` | `[noise]` |

Use lowercase extensions and labels. Square brackets are reserved for `[exact]` or `[noise]`. A UTF-8 byte order mark at the beginning is allowed. Each speech reference needs 1–256 words and each reference file must fit in 8 KiB. Use a dedicated folder with at most 1024 entries. Include only files you intend to share with your local helper.

```sh
afk pilot voice bench --samples ~/voice-check \
  --model ~/models/ggml-tiny.en-q5_1.bin --model ~/models/ggml-base.en-q5_1.bin
afk pilot voice scores
afk pilot voice --auto --wav ~/voice-check/note.wav
afk pilot voice --auto
```

Or start **Transcribe speech** in the status panel and enter `bench`, `scores` or `auto` at the English model prompt. Use the CLI for a different language or helper. Pass the same `--language` to each command and the same `--whisper` to calibration and transcription. `--language auto` detects the spoken language and has its own scores. `--auto` chooses a model.

**What wins.** AFK runs one to eight models sequentially on the same clips, three times each. Digital silence is rejected before calling the helper, including on noise trials. AFK lowercases text, splits on whitespace and most punctuation and counts inserted, missing and substituted words across all trials. Symbols and `-%#@&/` are kept. Use the same Unicode spelling in references, since composed and decomposed accents can score differently. This works best for languages with spaces between words. A single missed `[exact]` phrase after normalization, recognized text on a `[noise]` clip, or more than 20% word error excludes that model. Among eligible models, lower word error wins. Ties use lower 95th percentile speech transcription time including helper startup, then model path. Noise checks and strict phrases count only if supplied. With a small set, the 95th percentile can be the slowest trial. Timing excludes microphone time, chat and playback.

**What is kept.** A complete run replaces the language's scores in `voice/<language>.json` under the AFK state directory. Keep this local state private and trusted. AFK checks the format and a checksum for accidental changes. Anyone who can rewrite the file can also update its checksum. It saves aggregate counts, timings, model paths and file identity metadata. Audio, references, sample filenames and transcripts are omitted. A completed run with no qualifying models replaces old results and reports failure. A failed helper or incomplete run leaves previous scores intact. Calibration has its own 15-minute deadline after setup.

**When to rerun.** Scores expire after 30 days. At launch AFK skips missing or changed files using the pinned helper and model's inode, size and timestamps. Rerun after hardware changes or moving models. If nothing qualifies, AFK stops. To override the choice use `--model FILE`. Recording or file transcription runs just the selected model. Calibration and viewing scores never start the recorder.

## Speech for the voice panel

The [voice panel](pilot.md#search-by-voice-on-sway-or-hyprland) uses the same `whisper-cli`, `pw-record` and `pw-dump` programs. It listens continuously during a session you start, in English only, and has no model or `--whisper` option. `whisper-cli` must be on your `PATH`. The panel looks for a model in this order.

1. **Your measured choice.** The best eligible English model from your last `afk pilot voice bench`, wherever that file is stored. Its scores must be less than 30 days old, and the model and `whisper-cli` must be unchanged. The panel labels it **Measured**.
2. **An installed model.** `ggml-tiny.en-q5_1.bin`, then `ggml-base.en-q5_1.bin`, in `~/.local/share/afk/voice`. If you set `XDG_DATA_HOME`, the folder is `$XDG_DATA_HOME/afk/voice`. The panel labels it **Unmeasured**. It skips a file that appears to match a model that failed your benchmark.

To reuse a model you already have and trust, put a copy under one of those names in that folder. No benchmark is needed, and nobody has checked how well it hears you. Running `afk pilot voice bench` is a separate step that you start yourself. It tests models on your own labeled clips and saves the scores. The panel never runs a benchmark or downloads a model. If it finds no usable model, it tells you and the session ends.

The panel offers your default microphone and shows its name before you choose **Start**. To use another one, change the default in your sound settings while no session is running and check the name again. Pilot checks the default each time it opens the microphone, including after **Unmute**, and ends the session if it has changed.

## Record

```sh
afk pilot voice
```

1. Enter the path to the model, for example `~/models/ggml-tiny.en-q5_1.bin`. You can skip this question with `afk pilot voice --model ~/models/ggml-tiny.en-q5_1.bin`. Check the mic finder (`pw-dump`), recorder, transcriber and model shown. AFK runs none of these programs until you approve. Type the four digits to open the microphone. Press Enter instead to cancel. The code is new each time.
2. Wait for **● RECORDING**, then speak. Press Enter to finish. Recording stops by itself after 30 seconds and what you said so far is transcribed.
3. Read the transcript. Copy the parts you want.

Ctrl+C or Ctrl+Z cancels at any point and discards the recording. Entering text and pressing Enter while recording also discards it. Typing without pressing Enter does not cancel automatic transcription at the time limit. **○ Microphone off** appears once the recorder has exited. Use a terminal with standard line input and signal keys.

AFK looks up your default microphone when recording starts, and asks PipeWire to record that one only. Changing the default while you speak doesn't move the recording, and AFK doesn't switch to another microphone. Finding the microphone and starting the recorder can take up to 5 seconds each. Both count towards the 30 seconds.

If the recorder stops by itself, as it normally does when the microphone is unplugged, or stops delivering audio for 2 seconds, the recording ends with an error and what you said is discarded. Silence from a connected microphone is still audio, so you can pause as long as you like within the 30 seconds.

Recording doesn't start if there is no default microphone, if the default is a speaker's monitor or a device that is input and output in one, or if AFK can't tell which source is meant, for example because two have the same name. Choose a microphone in your sound settings. AFK ignores `PIPEWIRE_NODE`.

Recording needs a real terminal for input and output, so the transcript can't be piped straight into another command.

## Transcribe a file

```sh
afk pilot voice --model ~/models/ggml-tiny.en-q5_1.bin --wav note.wav
```

This never opens the microphone and asks for no code. The file must be a 16 kHz mono 16-bit PCM WAV of up to 30 seconds. The transcript goes to standard output and everything else to standard error, which suits scripts and comparisons between models.

## Options

| Option | Meaning |
| --- | --- |
| `--model FILE` | whisper.cpp model, repeatable for `bench` |
| `--auto` | select a measured model instead of passing `--model` |
| `--whisper FILE` | whisper.cpp CLI, default `whisper-cli` on `PATH` |
| `--language CODE` | spoken language such as `en` or `de`, or `auto`. Default `en` |
| `--wav FILE` | transcribe this file instead of recording |

## Privacy and limits

- AFK opens no network connection for voice and calls no provider, except to download the speech model in the setup, after your yes. It starts `pw-dump`, `pw-record` and `whisper-cli` directly, without a shell, and leaves API keys out of their environment. AFK does not sandbox them, so use builds you trust.
- On Linux, AFK holds open the selected helpers and model before asking to record. Replacing a path or retargeting a symlink cannot switch them during capture. Use trusted files and directories. This does not prevent changes to the contents of an open file or its dependencies.
- PipeWire and its session manager carry out the choice of microphone, so AFK depends on them and on your PipeWire configuration. A virtual microphone can itself carry sound from your speakers or apps, and AFK can't tell.
- AFK sees only whether audio arrives, not what happens to the microphone. If it is lost less than 2 seconds before you press Enter or the time limit passes, you can still get the part recorded until then, so check that the transcript is complete. AFK also can't tell a muted microphone, or one that delivers silence after a fault, from a quiet room.
- AFK passes audio to whisper.cpp through an anonymous memory file and sets the soft core file size limit to zero for the command and its helpers. AFK writes no recording to disk. System swap and privileged crash collectors can still retain memory.
- AFK keeps no transcript or history. The text does stay in your terminal's scrollback.
- These programs are stopped when you cancel or a limit passes. If AFK itself is killed, the kernel stops the program it started. A program that deliberately detaches itself could escape this. Suspending AFK externally with SIGSTOP pauses its timers and can leave the microphone open until AFK resumes. AFK may then report that the microphone stopped delivering audio and discard the recording, even if the microphone is fine. Use Ctrl+C to cancel.
- AFK asks whisper.cpp not to use a GPU (`--no-gpu`). Transcription stops after two minutes.
- Speech models mishear and can invent words. AFK removes terminal control and hidden formatting characters and rejects annotation-only results such as `(cough)`. This can suppress speech written entirely in parentheses, brackets or asterisks. Check names, numbers and commands before you use them.

## If it doesn't work

| Message | Try |
| --- | --- |
| `whisper-cli not found` | [Get the programs](#get-the-programs) or pass `--whisper` |
| `the model is not a readable file` | Check the path given to `--model` |
| `whisper-cli failed` | Run `whisper-cli` yourself with the same model. An old build may not read a newer model |
| `pw-record not found` or `pw-dump not found` | Install PipeWire's command-line tools |
| `could not list microphones` | Check that PipeWire is running. It has 5 seconds to answer, so try again if the computer was busy |
| `could not read PipeWire's device list` | Try again. If it keeps happening, run `pw-dump` yourself and check that it prints a complete JSON list |
| `no default microphone` | Connect a microphone or choose one in your sound settings. A speaker's monitor doesn't count |
| `cannot tell which microphone is the default` | Choose another microphone, or rename one of the sources that share a name |
| `stopped early` | Check that the microphone is still connected and `pw-record --help` lists `--raw`. Record again |
| `the microphone stopped delivering audio` | Check that the microphone is still connected. Record again |
| `the recorder delivered no audio` | Check the default microphone in your sound settings |
| `no speech recognized` | Check that the microphone isn't muted, then speak closer to it |

If your desktop already has dictation that types into text fields, you can use it in the text companion. It is separate software. AFK doesn't start, configure or check it.

[AFK Pilot](pilot.md) covers the text companion and the voice panel.
