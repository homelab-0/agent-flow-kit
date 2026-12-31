package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"runtime"

	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

const pilotVoiceHelp = `afk pilot voice — turn one short recording into text on this computer (Linux)

  afk pilot voice                          enter a path, bench, scores or auto
  afk pilot voice setup                    see what Pilot needs to hear you, and get it
  afk pilot voice bench --samples DIR --model FILE [--model FILE ...]
  afk pilot voice scores                   show saved speech benchmarks
  afk pilot voice --auto [--wav FILE]      use the best eligible benchmark
  afk pilot voice --model FILE             ask, record up to 30 seconds, transcribe
  afk pilot voice --model FILE --wav FILE  transcribe a file, microphone unused

  --model FILE     a whisper.cpp model you already downloaded
  --samples DIR    3 or more speech clips (name.wav and name.txt pairs)
  --whisper FILE   the whisper.cpp CLI (default: whisper-cli on PATH)
  --language CODE  spoken language, or auto (default: en)

Bench saves local scores and model paths for this language. It never records.
Mark critical references with [exact] and noise clips with [noise].
Needs whisper.cpp, plus pw-record and pw-dump from PipeWire to use the
microphone. A recording stays with the microphone that is the default when it
starts. If AFK can't tell which one that is, or the recorder stops by itself
or stops delivering audio for 2 seconds, AFK reports an error and keeps no
recording. If the microphone is lost less than 2 seconds before you press
Enter or the time runs out, you can still get the part before that. A muted
microphone counts as silence. A speaker's monitor doesn't count.
The microphone opens only after you type a fresh code. Enter finishes and
Ctrl+C discards. AFK runs whisper.cpp on the CPU, uploads nothing and saves
neither audio nor text. Check the transcript yourself: AFK never sends it
or acts on it. To type instead, run afk pilot --text.
`

type voiceOptions struct {
	model, whisper, language, wav, action, samples string
	models                                         []string
	auto                                           bool
}

func pilotVoice(args []string, out, errs io.Writer) int {
	if len(args) == 1 && args[0] == "setup" {
		return runPilotVoiceSetup(out, errs)
	}
	var o voiceOptions
	if len(args) > 0 && (args[0] == "bench" || args[0] == "scores") {
		o.action, args = args[0], args[1:]
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		fmt.Fprint(out, pilotVoiceHelp)
		return 0
	}
	flags := flag.NewFlagSet("voice", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Func("model", "", func(path string) error {
		if path == "" {
			return errors.New("empty model")
		}
		o.models = append(o.models, path)
		o.model = path
		return nil
	})
	flags.StringVar(&o.samples, "samples", "", "")
	flags.BoolVar(&o.auto, "auto", false, "")
	flags.StringVar(&o.whisper, "whisper", "", "")
	flags.StringVar(&o.language, "language", "en", "")
	flags.StringVar(&o.wav, "wav", "", "")
	invalid := flags.Parse(args) != nil || flags.NArg() > 0
	// An empty file argument must never select microphone input or PATH lookup.
	flags.Visit(func(f *flag.Flag) {
		invalid = invalid || (f.Name != "model" && f.Value.String() == "") || (f.Name == "auto" && !o.auto)
	})
	switch o.action {
	case "bench":
		invalid = invalid || o.samples == "" || len(o.models) == 0 || o.wav != "" || o.auto
	case "scores":
		invalid = invalid || o.samples != "" || len(o.models) != 0 || o.wav != "" || o.auto
	default:
		invalid = invalid || o.samples != "" || len(o.models) > 1 || len(args) > 0 && (o.auto == (o.model != ""))
	}
	if invalid {
		fmt.Fprint(errs, pilotVoiceHelp)
		return 2
	}
	return runPilotVoice(o, out, errs)
}

// pilotVoiceRow says whether voice can be set up from the Config tab.
func pilotVoiceRow(system string) bool { return system == "linux" }

// ConfigLate says how far voice is set up, as the first screen of afk pilot drive would.
func (s panelSource) ConfigLate(ctx context.Context) map[string]string {
	late := map[string]string{}
	if pilotVoiceRow(runtime.GOOS) {
		late[tui.PilotVoiceSetupKey] = pilotVoiceState(findPilotSound(ctx))
	}
	return late
}

// pilotVoiceState also closes s.
func pilotVoiceState(s *pilotSound) string {
	defer s.Close()
	if !s.Hears() {
		return "needs setup"
	} else if s.reads == nil {
		return "ready, doesn't read aloud"
	}
	return "ready"
}
