//go:build !linux

package main

import (
	"fmt"
	"io"
)

func pilotDriveOn(_, _ string, _, _ bool, errs io.Writer) int {
	fmt.Fprintln(errs, "afk pilot drive needs a Linux Wayland desktop.")
	return 1
}

func stopPilot() error { return stopNativePilot() }
