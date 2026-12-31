//go:build !linux

package main

import (
	"fmt"
	"io"
)

func runPilotTalk(_ voiceOptions, errs io.Writer) int {
	fmt.Fprintln(errs, "Pilot talk requires Linux. Use afk pilot --text to type in your browser.")
	return 1
}

func runPilotVoice(_ voiceOptions, _, errs io.Writer) int {
	fmt.Fprintln(errs, "Pilot voice requires Linux. Use afk pilot --text to type instead.")
	return 1
}

func runPilotVoiceSetup(_, errs io.Writer) int {
	fmt.Fprintln(errs, "AFK can only set up voice on Linux so far. Nothing was changed.")
	return 1
}
