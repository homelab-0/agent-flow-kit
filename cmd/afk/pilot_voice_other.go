//go:build !linux

package main

import (
	"fmt"
	"io"
)

func runPilotVoice(_ voiceOptions, _, errs io.Writer) int {
	fmt.Fprintln(errs, "Pilot voice requires Linux. Use afk pilot to type instead.")
	return 1
}
