//go:build linux || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/computer"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// pilotTerminal is this terminal, ready for a session. Each system has its own
// openPilotTerminal, and beside it what else differs: findPilotDesktop,
// pilotNoDumps, pilotQuit, pilotEndings, listenPilot, askPilot, stopPilot and pilotTidy.
type pilotTerminal struct {
	keys    io.Reader
	left    func() int          // how much was typed that keys has not given out yet
	bulk    int                 // see driveTerminal
	resized func(redraw func()) // calls redraw after each change of the size, and never returns
	restore func()
}

var errPilotUnsure = errors.New("Pilot did not answer, so it is not known whether AFK stopped. Press Ctrl+C in Pilot's window")

// runPilotDrive runs p in this terminal.
func runPilotDrive(p drivePlan, errs io.Writer) int {
	in, out := os.Stdin, os.Stdout
	if !term.IsTerminal(in.Fd()) || !term.IsTerminal(out.Fd()) {
		fmt.Fprintln(errs, "afk pilot drive needs an interactive terminal, because it starts only after you type yes."+pilotTerminalHint)
		return 1
	}
	pilotNoDumps()
	ctx, stop := signal.NotifyContext(context.Background(), pilotEndings...)
	defer stop()
	if p.first != nil {
		err := p.first(ctx, &p)
		if ctx.Err() != nil || errors.Is(err, tea.ErrInterrupted) {
			return 0
		} else if err != nil {
			fmt.Fprintln(errs, "afk pilot drive:", err)
			return 1
		}
	}
	on, err := openPilotTerminal(in, out)
	if err != nil {
		fmt.Fprintln(errs, "afk pilot drive:", err)
		return 1
	}
	t := &driveTerminal{out: out, size: func() (int, int) {
		w, h, _ := term.GetSize(out.Fd())
		return w, h
	}, left: on.left, bulk: on.bulk}
	go on.resized(func() { t.redraw(func() {}) })
	// A screen of its own, no caret, pasted lines do not count as Enter, and the
	// terminal says when it gets or loses the keyboard.
	fmt.Fprint(out, "\x1b[?1049h\x1b[?25l\x1b[?2004h\x1b[?1004h")
	err = t.run(ctx, on.keys, p)
	fmt.Fprint(out, "\x1b[?1004l\x1b[?2004l\x1b[?25h\x1b[?1049l")
	on.restore()
	if t.kept != nil {
		fmt.Fprintln(errs, "afk pilot drive: a key may still be AFK's until your desktop loads its settings again:", t.kept)
	}
	code := 0
	if err != nil {
		fmt.Fprintln(errs, "afk pilot drive:", err)
		code = 1
	} else if !t.unsure() {
		fmt.Fprintln(out, "AFK Pilot has ended.")
	}
	if t.unsure() {
		fmt.Fprintln(out, "AFK Pilot ends now, but the microphone may still be on. Close this window to be sure.")
		pilotQuit(code)
	}
	return code
}

// pilotOwnFolder gives an empty folder at path, without what a dead session left in it,
// or "" if it can't be had. Links in it are removed, not followed.
func pilotOwnFolder(path string) string {
	_ = os.RemoveAll(path)
	if os.Mkdir(path, 0o700) != nil {
		return ""
	}
	return path
}

func pilotDriveOn(goal, monitor string, local, voice bool, errs io.Writer) int {
	windows := runtime.GOOS == "windows" // where findPilotDesktop takes no other desktop
	if windows {                         // not tried on a real one yet
		fmt.Fprintln(errs, "afk pilot drive needs a Linux Wayland desktop for now.")
		return 1
	}
	away := !windows && (os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" || os.Getenv("TERM") == "linux")
	if err := findPilotDesktop(); err != nil {
		fmt.Fprintln(errs, "afk pilot drive:", err)
		return 1
	}
	c := core.New()
	c.NoTerminal = true
	paths := config.PathsFor(c.Home, os.Getenv)
	plan := drivePlan{goal: goal, monitor: monitor, away: away, windowed: windows, desktop: pilotDesktop, first: func(ctx context.Context, p *drivePlan) (err error) {
		if p.keys, p.note, err = pilotFirstKey(ctx, paths, pilotDesktop.taken, tui.RecordKey); err == nil {
			monitor, err = pilotWhichMonitor(ctx, monitor, computer.Monitors, askMonitor)
			p.monitor = monitor
		}
		return err
	}, listen: func(asked func(byte) byte) (io.Closer, error) {
		l, err := listenPilot(asked)
		if err == nil { // no other session is running
			pilotTidy()
		}
		return l, err
	},
		open: func(ctx context.Context) (pilotDesk, error) {
			desk, err := computer.Open(ctx, monitor)
			if err != nil {
				return nil, err
			}
			return pilotComputer{desk}, nil
		},
		link: func(ctx context.Context, allow func(context.Context, pilotSight) error) pilotLink {
			return newPilotRouted(ctx, c, local, allow)
		},
		look: func(ctx context.Context, allow func(context.Context, pilotSight) error) pilotSecond {
			return newPilotLooker(ctx, c, local, allow)
		}}
	if voice {
		plan.sound = findPilotSound
	}
	return runPilotDrive(plan, errs)
}
