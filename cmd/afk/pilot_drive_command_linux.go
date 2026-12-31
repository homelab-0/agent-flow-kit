package main

import (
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
	"golang.org/x/sys/unix"
)

const pilotTerminalHint = ""

// pilotTidy does nothing. Most systems empty /tmp themselves, which Windows doesn't.
func pilotTidy() {}

func pilotQuit(code int) { os.Exit(code) }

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

// listenPilot passes on what each afk pilot stop or mute asks for, whatever else hangs.
func listenPilot(asked func(byte) byte) (io.Closer, error) {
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
				said := make([]byte, 1)
				if n, _ := c.Read(said); n == 1 {
					if said[0] = asked(said[0]); said[0] != 0 {
						_, _ = c.Write(said) // or the other side can't tell
					}
				}
			}()
		}
	}()
	return l, nil
}

// stopPilot stops an afk pilot drive and presses the Stop key of the panel.
func stopPilot() error {
	_, err := askPilot(pilotStops)
	if panel := stopNativePilot(); errors.Is(err, errPilotNone) { // there is usually no panel as well
		return panel
	}
	return err
}

// askPilot sends b to the session and waits for the answer.
func askPilot(b byte) (byte, error) {
	c, err := net.DialTimeout("unix", pilotStopPath(), time.Second)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return 0, errPilotNone
	} else if err != nil {
		return 0, errPilotUnsure
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	said := []byte{b}
	_, _ = c.Write(said)
	if n, _ := c.Read(said); n == 0 {
		return 0, errPilotUnsure
	}
	return said[0], nil
}

// pilotNoDumps keeps core dumps from being made, as they could hold pictures.
func pilotNoDumps() { _ = unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}) }

var pilotEndings = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGTSTP, syscall.SIGQUIT}

func openPilotTerminal(in, _ *os.File) (pilotTerminal, error) {
	before, err := term.MakeRaw(in.Fd())
	sizes := make(chan os.Signal, 1)
	signal.Notify(sizes, syscall.SIGWINCH)
	return pilotTerminal{keys: in, left: func() int {
		n, _ := unix.IoctlGetInt(int(in.Fd()), unix.TIOCINQ)
		return n
	}, resized: func(redraw func()) {
		for range sizes {
			redraw()
		}
	}, restore: func() { _ = term.Restore(in.Fd(), before) }}, err
}
