package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/desktop"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
	"golang.org/x/sys/unix"
)

// nativeScope is all that Start agrees to, besides the microphone, whose name the panel
// shows with it. Start stays off unless all of it fits on the screen, so keep it short.
const nativeScope = `First test your Stop key. Only then can Pilot go online and use this microphone for up to 30 minutes. Any voice replies and speech recognition stay on this PC. Pilot saves no audio or transcripts.
A new sandboxed Chromium opens Google or a public result only when you ask. You approve each Google search first. Pages may contact other sites.
Mute closes the mic. Stop ends a task. End or your Stop key ends the session.`

// nativeOpened is the only line on stdout.
const nativeOpened = "Pilot opened on your desktop. Keep this terminal open or press Ctrl+C to quit."

func checkNativePilot() error { return nativeCheck(os.Getenv, browser.Available, exec.LookPath) }

// nativeCheck starts nothing and asks the desktop nothing. It returns pilotAbsent only if
// something is simply not there, and nothing looks wrong.
func nativeCheck(getenv func(string) string, available func() error, look func(string) (string, error)) error {
	if getenv("WAYLAND_DISPLAY") == "" {
		return pilotAbsent("")
	}
	var absent []string
	// As companion.Run does. With GODEBUG=execerrdot=0 there is no ErrDot, so look at the
	// path as well.
	path, err := look("quickshell")
	switch {
	case errors.Is(err, exec.ErrDot) || err == nil && !filepath.IsAbs(path):
		return nativeShown{"Quickshell is in a relative folder in PATH, and Pilot does not run it from there. Use the full path of that folder.", err}
	case errors.Is(err, exec.ErrNotFound):
		absent = append(absent, "Quickshell is not on PATH")
	case err != nil:
		return nativeShown{"Pilot can't tell whether Quickshell is installed. Check PATH.", err}
	}
	sway, hyprland := getenv("SWAYSOCK") != "", getenv("HYPRLAND_INSTANCE_SIGNATURE") != ""
	switch {
	case sway && hyprland:
		return errors.New("Pilot can't tell whether this desktop is Sway or Hyprland. Unset SWAYSOCK or HYPRLAND_INSTANCE_SIGNATURE, whichever is left over.")
	case !sway && !hyprland:
		return pilotAbsent("this desktop is not Sway or Hyprland")
	}
	// Only the plain error means that. Others can include it.
	if err := available(); err == browser.ErrNoChromium {
		absent = append(absent, "there is no Chromium or Chrome that Pilot can use (it needs one from outside Snap and Flatpak)")
	} else if err != nil {
		return nativeShown{"Pilot can't use this desktop's settings. Check SWAYSOCK on Sway, or XDG_RUNTIME_DIR and HYPRLAND_INSTANCE_SIGNATURE on Hyprland.", err}
	}
	if len(absent) > 0 {
		return pilotAbsent(strings.Join(absent, ", and "))
	}
	return nil
}

// stopNativePilot presses the Stop key of a session that waits for its test or runs. It
// needs nothing else that Pilot does.
func stopNativePilot() error { return desktop.PressStop() }

func openNativePilot(out, errs io.Writer) int { return runNativePilot(out, errs, nativeOptions()) }

func nativeOptions() nativePanelOptions {
	return nativePanelOptions{scope: nativeScope, panel: companion.Run, input: voice.DefaultInput, run: runNativeSession}
}

// runNativePilot runs the panel until the person quits or a signal ends it, and returns
// once everything is closed. It makes the errors of opts.panel and opts.input fit to show.
func runNativePilot(out, errs io.Writer, opts nativePanelOptions) int {
	// Ctrl+Z too, because a stopped Pilot could not react to the Stop key.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGTSTP, syscall.SIGQUIT)
	defer stop()
	// A core file, also of a helper, could have what was said.
	var core unix.Rlimit
	if unix.Getrlimit(unix.RLIMIT_CORE, &core) != nil || unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{Max: core.Max}) != nil {
		fmt.Fprintln(errs, "afk pilot: Could not disable core files for Pilot.")
		return 1
	}
	defer unix.Setrlimit(unix.RLIMIT_CORE, &core)
	opts.panel, opts.input = nativeWindow(out, opts.panel), nativeInput(opts.input)
	if err := runNativePanel(ctx, opts); err != nil {
		fmt.Fprintln(errs, "afk pilot:", err)
		return 1
	}
	return 0
}

// nativeWindow says on out that the panel is open once it has been drawn, because whoever
// started Pilot can wait for that line. The errors of companion.Run can quote paths and
// the log of Quickshell, so the text says only when the panel failed.
func nativeWindow(out io.Writer, panel func(context.Context, <-chan companion.View, func(string)) error) func(context.Context, <-chan companion.View, func(string)) error {
	return func(ctx context.Context, views <-chan companion.View, action func(string)) error {
		opened := false // actions come one at a time, and never after panel has returned
		err := panel(ctx, views, func(word string) {
			if word == "shown" && !opened {
				opened = true
				fmt.Fprintln(out, nativeOpened)
			}
			action(word)
		})
		switch {
		case err == nil:
			return nil
		case opened:
			return nativeShown{"The Pilot panel closed unexpectedly, so Pilot ended. Run afk pilot to open it again.", err}
		}
		return nativeShown{"The Pilot panel did not open. Check that Quickshell works on this desktop, or run afk pilot --text.", err}
	}
}

// nativeInput shows the reasons of voice.DefaultInput. All of them are fixed texts that
// name no device and no path, and say what to check. The end of ctx stays as it is.
func nativeInput(look func(context.Context) (voice.Input, error)) func(context.Context) (voice.Input, error) {
	return func(ctx context.Context) (voice.Input, error) {
		in, err := look(ctx)
		if err != nil && ctx.Err() == nil {
			err = nativeShown{"Pilot can't use a microphone yet: " + strings.TrimSuffix(err.Error(), ".") + ". Then press Retry.", err}
		}
		return in, err
	}
}
