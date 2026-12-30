package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/computer"
	"golang.org/x/sys/unix"
)

func pilotRuntime() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return dir
	}
	return fmt.Sprintf("/run/user/%d", os.Geteuid())
}

// findPilotDesktop points this process at the person's desktop when the
// terminal came from elsewhere, such as SSH, and so names none.
func findPilotDesktop() error {
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		return nil
	}
	found, _ := filepath.Glob(filepath.Join(pilotRuntime(), "wayland-*"))
	found = slices.DeleteFunc(found, func(path string) bool { return strings.HasSuffix(path, ".lock") })
	if len(found) != 1 {
		return fmt.Errorf("found %d Wayland desktops of yours. Start it on the desktop, or set WAYLAND_DISPLAY to the one to use", len(found))
	}
	return os.Setenv("WAYLAND_DISPLAY", found[0])
}

func pilotStopPath() string { return filepath.Join(pilotRuntime(), "afk-pilot-drive.sock") }

// listenPilotStop calls stop for each afk pilot stop, whatever else hangs.
func listenPilotStop(stop func()) (io.Closer, error) {
	dir, err := os.Open(pilotRuntime())
	if err != nil {
		return nil, fmt.Errorf("afk pilot stop could not reach this session: %w", err)
	}
	defer dir.Close()
	if info, err := dir.Stat(); err != nil || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("afk pilot stop needs a runtime directory that only you can use")
	}
	// One at a time looks for a session and takes its place.
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.New("another Pilot is starting. Try again")
	}
	// Connecting without a word only asks whether someone is there.
	if c, err := net.DialTimeout("unix", pilotStopPath(), time.Second); err == nil {
		c.Close()
		return nil, errors.New("another afk pilot drive is running. End it first")
	} else if errors.Is(err, syscall.ECONNREFUSED) {
		_ = os.Remove(pilotStopPath())
	}
	l, err := net.Listen("unix", pilotStopPath())
	if err != nil {
		return nil, fmt.Errorf("afk pilot stop could not reach this session: %w", err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(time.Second))
				if n, _ := c.Read(make([]byte, 1)); n == 1 {
					stop()
					_, _ = c.Write([]byte{1}) // or the other side can't tell
				}
			}()
		}
	}()
	return l, nil
}

// stopPilot stops an afk pilot drive and presses the Stop key of the panel.
func stopPilot() error {
	c, err := net.DialTimeout("unix", pilotStopPath(), time.Second)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return stopNativePilot() // no session is there
	}
	answered := 0
	if err == nil {
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = c.Write([]byte{1})
		answered, _ = c.Read(make([]byte, 1))
	}
	_ = stopNativePilot() // there is usually no panel as well
	if answered == 0 {
		return errors.New("Pilot did not answer, so it is not known whether AFK stopped. Press Ctrl+C in Pilot's window")
	}
	return nil
}

// runPilotDrive runs p in this terminal.
func runPilotDrive(p drivePlan, errs io.Writer) int {
	in, out := os.Stdin, os.Stdout
	if !term.IsTerminal(in.Fd()) || !term.IsTerminal(out.Fd()) {
		fmt.Fprintln(errs, "afk pilot drive needs an interactive terminal, because it starts only after you type yes.")
		return 1
	}
	// A dump of this process could hold pictures.
	_ = unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{})
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGTSTP, syscall.SIGQUIT)
	defer stop()
	before, err := term.MakeRaw(in.Fd())
	if err != nil {
		fmt.Fprintln(errs, "afk pilot drive:", err)
		return 1
	}
	t := &driveTerminal{out: out, size: func() (int, int) {
		w, h, _ := term.GetSize(out.Fd())
		return w, h
	}, left: func() int {
		n, _ := unix.IoctlGetInt(int(in.Fd()), unix.TIOCINQ)
		return n
	}}
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	go func() {
		for range resized {
			t.redraw(func() {})
		}
	}()
	// A screen of its own, no caret, pasted lines do not count as Enter, and the
	// terminal says when it gets or loses the keyboard.
	fmt.Fprint(out, "\x1b[?1049h\x1b[?25l\x1b[?2004h\x1b[?1004h")
	err = t.run(ctx, in, p)
	fmt.Fprint(out, "\x1b[?1004l\x1b[?2004l\x1b[?25h\x1b[?1049l")
	_ = term.Restore(in.Fd(), before)
	if err != nil {
		fmt.Fprintln(errs, "afk pilot drive:", err)
		return 1
	}
	fmt.Fprintln(out, "AFK Pilot has ended.")
	return 0
}

func pilotDriveOn(goal, monitor string, local, voice bool, errs io.Writer) int {
	away := os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" || os.Getenv("TERM") == "linux"
	if err := findPilotDesktop(); err != nil {
		fmt.Fprintln(errs, "afk pilot drive:", err)
		return 1
	}
	c := core.New()
	c.NoTerminal = true
	plan := drivePlan{goal: goal, monitor: monitor, away: away, listen: listenPilotStop,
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
