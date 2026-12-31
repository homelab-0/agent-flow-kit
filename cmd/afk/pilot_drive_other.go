//go:build !linux && !windows

package main

import (
	"errors"
	"fmt"
	"io"
)

func pilotDriveOn(_, _ string, _, _ bool, errs io.Writer) int {
	fmt.Fprintln(errs, "afk pilot drive needs a Linux Wayland desktop.")
	return 1
}

func stopPilot() error { return stopNativePilot() }

func askPilot(byte) (byte, error) { return 0, errPilotNone }

// findModel finds nothing, as speech can't be turned into words on this system yet.
func findModel(func() error, []string) (nativeRecognizer, string, error) {
	return nil, "", errors.New("AFK can't turn speech into words on this system yet")
}
