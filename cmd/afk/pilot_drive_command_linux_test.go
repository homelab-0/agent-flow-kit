package main

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	if err := mutePilot(); !errors.Is(err, errPilotNone) || pilotCmd([]string{"mute"}, io.Discard, io.Discard) != 1 {
		t.Error("muted nothing", err)
	}
	presses, hears := make(chan bool, 9), true
	hang := make(chan bool, 1)
	mute := func(time.Time) bool { hang <- true; <-hang; return hears }
	first, err := listenPilot(pilotAsked(func() { presses <- true }, mute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := listenPilot(nil); err == nil || !strings.Contains(err.Error(), "another afk pilot drive") {
		t.Error(err)
	}
	if len(presses) != 0 {
		t.Error("a second start stopped the first")
	}
	if err := stopPilot(); err != nil || len(presses) != 1 {
		t.Error(err, len(presses))
	}
	if err := mutePilot(); err != nil {
		t.Error(err)
	}
	if hears = false; mutePilot() != errPilotDeaf {
		t.Error("said that it muted without a microphone")
	}
	hang <- true // so it hangs, and a stop still works
	if err := mutePilot(); err != errPilotUnmuted || stopPilot() != nil || len(presses) != 2 {
		t.Error(err, len(presses))
	}
	if answer, err := askPilot(9); err != errPilotUnsure || len(presses) != 2 {
		t.Error("an unknown byte did something", answer, err)
	}
	<-hang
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
	again, err := listenPilot(nil)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
	os.Chmod(dir, 0o755)
	if _, err := listenPilot(nil); err == nil {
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

// afk pilot stop and mute come before all that a start of afk does or trips over.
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
	l, err := listenPilot(pilotAsked(func() { stops <- true }, func(time.Time) bool { stops <- false; return true }))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if code := start([]string{"pilot", "stop"}); code != 0 || len(stops) != 1 {
		t.Error(code, len(stops))
	}
	if code := start([]string{"pilot", "mute"}); code != 0 || len(stops) != 2 {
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
