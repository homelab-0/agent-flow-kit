# Pilot voice

`afk pilot voice` turns one short recording into text on your own computer. It runs on Linux, in a terminal, on the CPU. You get a transcript to read and copy. AFK never sends it, runs it or treats it as an approval.

Voice is optional. The rest of Pilot works without any of the software below, and you can always type into `afk pilot` instead.

## What you need

- **whisper.cpp**, with its `whisper-cli` program on your `PATH`. Pass `--whisper FILE` if it lives elsewhere.
- **A whisper.cpp model file** you downloaded yourself.
- **`pw-record` with `--raw` support**, for the microphone. It comes with PipeWire. Releases such as 1.0 and 1.2 lack this option and 1.4 has it. File input doesn't need it.

AFK doesn't install or download any of these.

`ggml-base.en.bin` is one small model to start with. The [whisper.cpp model list](https://github.com/ggml-org/whisper.cpp/blob/master/models/README.md) gives its size as 142 MiB. It handles English only. For another language, pick a model without `.en` in its name and pass `--language`. AFK hasn't measured the accuracy or speed of any model, so try one on your own voice and hardware.

## Record

```sh
afk pilot voice --model ~/models/ggml-base.en.bin
```

1. Check the recorder, transcriber and model shown. Type the four digits to open the microphone. Press Enter instead to cancel. The code is new each time.
2. Wait for **● RECORDING**, then speak. Press Enter to finish. Recording stops by itself after 30 seconds and what you said so far is transcribed.
3. Read the transcript. Copy the parts you want.

Ctrl+C or Ctrl+Z cancels at any point and discards the recording. Typing anything before Enter while recording discards it too. **○ Microphone off** appears once the recorder has exited.

The recorder uses your default PipeWire source. Recording needs a real terminal for input and output, so the transcript can't be piped straight into another command.

## Transcribe a file

```sh
afk pilot voice --model ~/models/ggml-base.en.bin --wav note.wav
```

This never opens the microphone and asks for no code. The file must be a 16 kHz mono 16-bit PCM WAV of up to 30 seconds. The transcript goes to standard output and everything else to standard error, which suits scripts and comparisons between models.

## Options

| Option | Meaning |
| --- | --- |
| `--model FILE` | whisper.cpp model, required |
| `--whisper FILE` | whisper.cpp CLI, default `whisper-cli` on `PATH` |
| `--language CODE` | spoken language such as `en` or `de`, or `auto`. Default `en` |
| `--wav FILE` | transcribe this file instead of recording |

## Privacy and limits

- AFK opens no network connection for voice and calls no provider. It starts `pw-record` and `whisper-cli` directly, without a shell, and leaves API keys out of their environment. AFK does not sandbox them, so use builds you trust.
- Audio stays in memory. AFK passes it to whisper.cpp through an anonymous memory file, so no recording is written to disk by AFK. The system can still swap memory.
- AFK keeps no transcript or history. The text does stay in your terminal's scrollback.
- Both programs are stopped when you cancel or a limit passes. If AFK itself is killed, the kernel stops the program it started. A program that deliberately detaches itself could escape this.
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
