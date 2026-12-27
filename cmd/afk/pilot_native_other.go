//go:build !linux

package main

import (
	"errors"
	"io"
)

var errNativeLinux = errors.New("Pilot's Stop key and desktop panel require Linux. Use afk pilot --text")

func checkNativePilot() error { return pilotAbsent("") }

func openNativePilot(_, errs io.Writer) int {
	_, _ = io.WriteString(errs, errNativeLinux.Error()+".\n")
	return 1
}

func stopNativePilot() error { return errNativeLinux }
