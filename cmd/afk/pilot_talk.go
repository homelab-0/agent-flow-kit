package main

import (
	"flag"
	"fmt"
	"io"
)

const pilotTalkHelp = `afk pilot talk — keep a conversation in this Linux terminal

  afk pilot talk [--model FILE | --auto] [--whisper FILE] [--language CODE]

Type a message, or enter /voice to review one microphone recording.
Speech uses the best eligible local voice benchmark by default (--auto).
--model selects a trusted whisper.cpp file instead. --language defaults
to en. No speech tools are required to type.

  /local   local answers only (default)
  /auto    review other eligible AFK routes too, including remote providers
  /voice   record for up to 30 seconds after approval, then review text
  /speak   toggle local readback of future answers with espeak-ng
  /clear   forget prior turns in AFK
  /quit    leave the conversation

Review the exact text, destination and cost before each send. History may
travel to a different provider in /auto. Changing modes clears history.
Ctrl+C stops the session. Terminal scrollback and provider logs may remain.
`

func pilotTalk(args []string, out, errs io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(out, pilotTalkHelp)
		return 0
	}
	var o voiceOptions
	fs := flag.NewFlagSet("talk", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.model, "model", "", "")
	fs.StringVar(&o.whisper, "whisper", "", "")
	fs.StringVar(&o.language, "language", "en", "")
	fs.BoolVar(&o.auto, "auto", false, "")
	invalid := fs.Parse(args) != nil || fs.NArg() != 0 || o.auto && o.model != ""
	fs.Visit(func(f *flag.Flag) { invalid = invalid || f.Value.String() == "" || f.Name == "auto" && !o.auto })
	if invalid {
		fmt.Fprint(errs, pilotTalkHelp)
		return 2
	}
	o.auto = o.model == ""
	return runPilotTalk(o, errs)
}
