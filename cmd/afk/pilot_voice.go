package main

import (
	"flag"
	"fmt"
	"io"
)

const pilotVoiceHelp = `afk pilot voice — turn one short recording into text on this computer (Linux)

  afk pilot voice --model FILE             ask, record up to 30 seconds, transcribe
  afk pilot voice --model FILE --wav FILE  transcribe a file, microphone unused

  --model FILE     a whisper.cpp model you already downloaded (required)
  --whisper FILE   the whisper.cpp CLI (default: whisper-cli on PATH)
  --language CODE  spoken language, or auto (default: en)

Needs whisper.cpp, plus pw-record from PipeWire to use the microphone.
The microphone opens only after you type a fresh code. Enter finishes and
Ctrl+C discards. AFK runs whisper.cpp on the CPU, uploads nothing and saves
neither audio nor text. Check the transcript yourself: AFK never sends it
or acts on it. To type instead, run afk pilot.
`

type voiceOptions struct{ model, whisper, language, wav string }

func pilotVoice(args []string, out, errs io.Writer) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		fmt.Fprint(out, pilotVoiceHelp)
		return 0
	}
	var o voiceOptions
	flags := flag.NewFlagSet("voice", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&o.model, "model", "", "")
	flags.StringVar(&o.whisper, "whisper", "", "")
	flags.StringVar(&o.language, "language", "en", "")
	flags.StringVar(&o.wav, "wav", "", "")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 || o.model == "" {
		fmt.Fprint(errs, pilotVoiceHelp)
		return 2
	}
	return runPilotVoice(o, out, errs)
}
