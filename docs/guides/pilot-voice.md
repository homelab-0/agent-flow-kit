# Pilot voice

`afk pilot voice` turns one short recording into text on your own computer. It runs on Linux, in a terminal, on the CPU. You get a transcript to read and copy. AFK never sends it, runs it or treats it as an approval.

Voice is optional. The rest of Pilot works without any of the software below, and you can always type into `afk pilot` instead.

## What you need

- **whisper.cpp**, with its `whisper-cli` program on your `PATH`. Pass `--whisper FILE` if it lives elsewhere.
- **A whisper.cpp model file** you downloaded yourself.
- **`pw-record` with `--raw` support**, for the microphone. It comes with PipeWire. Releases such as 1.0 and 1.2 lack this option and 1.4 has it. File input doesn't need it.

AFK doesn't install or download any of these.

For English, try [`ggml-tiny.en-q5_1.bin`](https://huggingface.co/ggerganov/whisper.cpp/tree/5359861c739e955e79d9a303bcbc70fb988958b1) first. For another language, pick a multilingual model without `.en` in its name and pass `--language`.

In a CPU smoke test on a Ryzen 9 9950X3D with whisper.cpp v1.9.6, Tiny (31 MiB) took a median 0.25 seconds and Base (`ggml-base.en-q5_1.bin`, 57 MiB) took 0.49 seconds. Both returned the same words with different punctuation. These are five runs per model of the file command below on the same [11-second English sample](https://github.com/ggml-org/whisper.cpp/tree/v1.9.6/samples). One clip cannot predict accuracy on your voice. Compare names, numbers and missed words on a representative clip before choosing.

AFK currently uses the speech model you select. Text benchmark scores say nothing about transcription accuracy. No audio is routed to a gateway and there is no online fallback. If you want help rewriting a transcript, copy the reviewed text into Pilot and check the proposed text route before sending.

## Record

```sh
afk pilot voice
```

1. Enter the path to the model, for example `~/models/ggml-tiny.en-q5_1.bin`. You can skip this question with `afk pilot voice --model ~/models/ggml-tiny.en-q5_1.bin`. Check the recorder, transcriber and model shown. Type the four digits to open the microphone. Press Enter instead to cancel. The code is new each time.
2. Wait for **● RECORDING**, then speak. Press Enter to finish. Recording stops by itself after 30 seconds and what you said so far is transcribed.
3. Read the transcript. Copy the parts you want.

Ctrl+C or Ctrl+Z cancels at any point and discards the recording. Entering text and pressing Enter while recording also discards it. Typing without pressing Enter does not cancel automatic transcription at the time limit. **○ Microphone off** appears once the recorder has exited. Use a terminal with standard line input and signal keys.

The recorder uses your default PipeWire source. Recording needs a real terminal for input and output, so the transcript can't be piped straight into another command.

## Transcribe a file

```sh
afk pilot voice --model ~/models/ggml-tiny.en-q5_1.bin --wav note.wav
```

This never opens the microphone and asks for no code. The file must be a 16 kHz mono 16-bit PCM WAV of up to 30 seconds. The transcript goes to standard output and everything else to standard error, which suits scripts and comparisons between models.

## Options

| Option | Meaning |
| --- | --- |
| `--model FILE` | whisper.cpp model, required when passing options |
| `--whisper FILE` | whisper.cpp CLI, default `whisper-cli` on `PATH` |
| `--language CODE` | spoken language such as `en` or `de`, or `auto`. Default `en` |
| `--wav FILE` | transcribe this file instead of recording |

## Privacy and limits

- AFK opens no network connection for voice and calls no provider. It starts `pw-record` and `whisper-cli` directly, without a shell, and leaves API keys out of their environment. AFK does not sandbox them, so use builds you trust.
- On Linux, AFK holds open the selected helpers and model before asking to record. Replacing a path or retargeting a symlink cannot switch them during capture. Use trusted files and directories. This does not prevent changes to the contents of an open file or its dependencies.
- AFK passes audio to whisper.cpp through an anonymous memory file and sets the soft core file size limit to zero for the command and both helpers. AFK writes no recording to disk. System swap and privileged crash collectors can still retain memory.
- AFK keeps no transcript or history. The text does stay in your terminal's scrollback.
- Both programs are stopped when you cancel or a limit passes. If AFK itself is killed, the kernel stops the program it started. A program that deliberately detaches itself could escape this. Suspending AFK externally with SIGSTOP pauses its timers and can leave the microphone open until AFK resumes. Use Ctrl+C to cancel.
- AFK asks whisper.cpp not to use a GPU (`--no-gpu`). Transcription stops after two minutes.
- Speech models mishear and can invent words. AFK removes terminal control and hidden formatting characters, but it can't tell whether the words are right. Check names, numbers and commands before you use them.

## If it doesn't work

| Message | Try |
| --- | --- |
| `whisper-cli not found` | Install whisper.cpp or pass `--whisper` |
| `the model is not a readable file` | Check the path given to `--model` |
| `whisper-cli failed` | Run `whisper-cli` yourself with the same model. An old build may not read a newer model |
| `pw-record not found` or `stopped early` | Check that PipeWire is running, a microphone is connected and `pw-record --help` lists `--raw` |
| `the recorder delivered no audio` | Choose a default microphone in your sound settings |
| `no speech recognized` | Check that the microphone isn't muted, then speak closer to it |

If your desktop already has dictation that types into text fields, you can use it in the Pilot browser panel. It is separate software. AFK doesn't start, configure or check it.

[AFK Pilot](pilot.md) covers the text companion.
