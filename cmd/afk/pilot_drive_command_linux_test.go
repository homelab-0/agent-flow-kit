package main

import (
	"bytes"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
)

func TestPilotDriveStopListener(t *testing.T) {
	dir, err := os.MkdirTemp("", "afk")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("XDG_RUNTIME_DIR", dir)
	if stopPilot() == nil {
		t.Error("stopped nothing")
	}
	presses := make(chan bool, 9)
	first, err := listenPilotStop(func() { presses <- true })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := listenPilotStop(func() {}); err == nil || !strings.Contains(err.Error(), "another afk pilot drive") {
		t.Error(err)
	}
	if len(presses) != 0 {
		t.Error("a second start stopped the first")
	}
	if err := stopPilot(); err != nil || len(presses) != 1 {
		t.Error(err, len(presses))
	}
	first.Close()
	// Without an answer nobody knows, whether it hangs or just goes away.
	for _, hangs := range []bool{true, false} {
		mute, err := net.Listen("unix", filepath.Join(dir, "afk-pilot-drive.sock"))
		if err != nil {
			t.Fatal(err)
		}
		if !hangs {
			go func() {
				if c, err := mute.Accept(); err == nil {
					c.Close()
				}
			}()
		}
		if err := stopPilot(); err == nil || !strings.Contains(err.Error(), "not known whether AFK stopped. Press Ctrl+C in Pilot's window") {
			t.Error(hangs, err)
		}
		mute.Close()
	}
	// What a killed session left is replaced.
	left := filepath.Join(dir, "afk-pilot-drive.sock")
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: left, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	old.Close()
	again, err := listenPilotStop(func() {})
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
	os.Chmod(dir, 0o755)
	if _, err := listenPilotStop(func() {}); err == nil {
		t.Error("anyone could stop it")
	}
	// Over SSH, the one desktop there is gets found.
	t.Setenv("WAYLAND_DISPLAY", "")
	if findPilotDesktop() == nil {
		t.Error("found a desktop in an empty folder")
	}
	os.WriteFile(filepath.Join(dir, "wayland-1"), nil, 0o600)
	os.WriteFile(filepath.Join(dir, "wayland-1.lock"), nil, 0o600)
	if err := findPilotDesktop(); err != nil || os.Getenv("WAYLAND_DISPLAY") != filepath.Join(dir, "wayland-1") {
		t.Error(err, os.Getenv("WAYLAND_DISPLAY"))
	}
}

// afk pilot stop comes before all that a start of afk does or trips over.
func TestPilotDriveStopWaitsForNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	os.Chmod(os.Getenv("XDG_RUNTIME_DIR"), 0o700)
	old := filepath.Join(home, ".local", "state", "agent-flow-kit", "runs", "r.json")
	bad := filepath.Join(home, ".config", "afk", "harnesses", "bad.toml")
	settled := time.Now().Add(-time.Hour)
	for _, file := range []string{old, bad} {
		os.MkdirAll(filepath.Dir(file), 0o700)
		os.WriteFile(file, []byte("= no"), 0o600)
		for p := file; p != home; p = filepath.Dir(p) {
			_ = os.Chtimes(p, settled, settled)
		}
	}
	stops := make(chan bool, 9)
	l, err := listenPilotStop(func() { stops <- true })
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if code := start([]string{"pilot", "stop"}); code != 0 || len(stops) != 1 {
		t.Error(code, len(stops))
	}
	if _, err := os.Stat(old); err != nil {
		t.Error("it moved the old state", err)
	}
	// Any other command does move it, so this test would notice.
	if start([]string{"pilot", "--help"}); !errors.Is(func() error { _, err := os.Stat(old); return err }(), os.ErrNotExist) {
		t.Error("nothing would have moved")
	}
}

// The real link takes the start screen's choice into the first turn.
func TestPilotDriveRouted(t *testing.T) {
	g := newMindRig(t, `end 'done \"d\"'`, "")
	link := pilotRouted{g.pilotMind}
	if err := link.Prepare(t.Context()); err != nil || len(g.shown) != 1 || len(g.lines("claude.in")) != 0 {
		t.Fatal(err, g.shown)
	}
	var got []string
	err := link.Next(t.Context(), drive.Turn{Goal: "go", Frame: drive.Frame{PNG: []byte(mindPNG), Width: 5, Height: 6}, Results: []string{"hit"}}, func(s string) { got = append(got, s) })
	if in := strings.Join(g.lines("claude.in"), ""); err != nil || !slices.Equal(got, []string{`done "d"`}) || len(g.shown) != 1 || !strings.Contains(in, "5 by 6") || !strings.Contains(in, "hit") {
		t.Error(got, err, g.shown)
	}
}

func TestPilotDriveCommand(t *testing.T) {
	for args, want := range map[string]int{"--help": 0, "-h": 0, "help": 0, "--nope": 2, "--monitor": 2} {
		var out, errs bytes.Buffer
		if code := pilotCmd([]string{"drive", args}, &out, &errs); code != want || !strings.Contains(out.String()+errs.String(), "afk pilot drive [--monitor NAME]") {
			t.Error(args, code, out.String(), errs.String())
		}
	}
	for err, want := range map[error]string{
		drive.ErrStopped: "You stopped it.", drive.ErrTurns: "all the steps", drive.ErrTime: "all the time",
		errors.Join(drive.ErrStopped, drive.ErrStuck): "could not get any further", errors.New("odd\x1b"): "odd ",
	} {
		if got := driveWhy(err); !strings.Contains(got, want) || strings.Contains(got, "\x1b") {
			t.Errorf("%v: %q", err, got)
		}
	}
}
