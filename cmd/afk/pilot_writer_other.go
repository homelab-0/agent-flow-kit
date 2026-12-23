//go:build !linux

package main

import (
	"fmt"
	"io"
)

func pilotWriter(_ io.Writer, errs io.Writer, _ bool) int {
	fmt.Fprintln(errs, "Pilot Writer requires Linux Wayland. Use afk pilot for the text companion.")
	return 1
}
