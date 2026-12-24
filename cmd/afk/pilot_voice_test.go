package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestPilotVoiceArgs(t *testing.T) {
	for _, args := range [][]string{
		{"--yes"}, {"--model"}, {"--model", ""}, {"--model", "m", "extra"}, {"--wav", "a.wav"}, {"--model", "m", "--send"},
		{"--model", "m", "--wav="}, {"--model", "m", "--whisper", ""}, {"--language", "en"},
		{"bench"}, {"bench", "--samples", "dir", "--model", "m", "--wav", "audio"},
		{"scores", "--auto"}, {"--auto", "--model", "m"}, {"--auto", "--wav="}, {"--model", "m", "--model", "n"},
	} {
		var errs bytes.Buffer
		if got := pilotCmd(append([]string{"voice"}, args...), io.Discard, &errs); got != 2 || !strings.Contains(errs.String(), "--model FILE") {
			t.Error(args, got)
		}
	}
	var out bytes.Buffer
	if got := pilotCmd([]string{"voice", "--help"}, &out, io.Discard); got != 0 || out.String() != pilotVoiceHelp {
		t.Error(got, out.String())
	}
	if !strings.Contains(pilotHelp, "afk pilot voice") {
		t.Error("voice is missing from afk pilot --help")
	}
}
