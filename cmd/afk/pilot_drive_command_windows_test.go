package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestPilotDriveStopPipe(t *testing.T) {
	pilotPipe = `\\.\pipe\afk-pilot-test-` + strings.ReplaceAll(t.TempDir(), `\`, "-") + "-" // no real session is stopped
	name, _, err := pilotPipeName()
	if err != nil {
		t.Fatal(err)
	}
	says := func(err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, not %q", err, want)
		}
	}
	says(stopPilot(), "no afk pilot drive running")
	held, hears, hang := false, true, make(chan bool)
	stop := func() { time.Sleep(100 * time.Millisecond); held = true }
	l, err := listenPilot(pilotAsked(func() { stop() }, func(time.Time) bool { return hears }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = listenPilot(nil)
	says(err, "another afk pilot drive")
	// Who connects and says nothing, or leaves at once, keeps no stop from its turn.
	for _, before := range []time.Duration{-1, 0, 5 * time.Second} {
		if before >= 0 {
			other, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			time.AfterFunc(before, func() { windows.CloseHandle(other) })
		}
		if held = false; stopPilot() != nil || !held {
			t.Error("answered before the stop took hold, or not at all", before)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if held = false; mutePilot() != nil || held {
		t.Error("a mute stopped it, or had no answer")
	}
	hears = false
	says(mutePilot(), errPilotDeaf.Error())
	_, err = askPilot(9)
	says(err, errPilotUnsure.Error())
	stop = func() { <-hang }
	says(stopPilot(), errPilotUnsure.Error())
	close(hang)
	l.Close()
	says(stopPilot(), "no afk pilot drive running")
	// A pipe that was there first.
	first, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX, 0, windows.PIPE_UNLIMITED_INSTANCES, 64, 64, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(first)
	_, err = listenPilot(nil)
	says(err, "took the name")
	says(stopPilot(), errPilotUnsure.Error())
}

func TestPilotDriveTidy(t *testing.T) {
	base := t.TempDir()
	t.Setenv("TMP", base)
	t.Setenv("TEMP", base)
	pilotTidy()
	dir, err := os.MkdirTemp("", "afk-pictures-")
	if err != nil || filepath.Dir(filepath.Dir(dir)) != filepath.Clean(base) {
		t.Fatal(dir, err)
	}
	t.Setenv("TMP", base) // the next session
	if pilotTidy(); os.TempDir() == base {
		t.Error("no folder of its own")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the pictures are still there", err)
	}
}

func TestPilotDriveConsole(t *testing.T) {
	_, _, _ = pilotKernel32.NewProc("AllocConsole").Call() // fails if there is one
	in, noIn := os.OpenFile("CONIN$", os.O_RDWR, 0)
	out, noOut := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err := errors.Join(noIn, noOut); err != nil {
		t.Skip("no console, and none to be had: ", err)
	}
	modes := func() (m [2]uint32) {
		if err := errors.Join(windows.GetConsoleMode(windows.Handle(in.Fd()), &m[0]), windows.GetConsoleMode(windows.Handle(out.Fd()), &m[1])); err != nil {
			t.Error(err)
		}
		return m
	}
	before := modes()
	on, err := openPilotTerminal(in, out)
	if err != nil {
		t.Fatal(err)
	}
	if m := modes(); m[0]&0x5F != 0 || m[0]&windows.ENABLE_VIRTUAL_TERMINAL_INPUT == 0 || m[1]&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING == 0 {
		t.Errorf("modes %#x", m)
	}
	_ = windows.FlushConsoleInputBuffer(windows.Handle(in.Fd()))
	put := func(records ...pilotRecord) {
		var n uint32 // fewer show in what is left
		_, _, _ = pilotKernel32.NewProc("WriteConsoleInputW").Call(in.Fd(), uintptr(unsafe.Pointer(&records[0])), uintptr(len(records)), uintptr(unsafe.Pointer(&n)))
	}
	mouse := pilotRecord{kind: 2, down: 5}
	if put(mouse, pilotRecord{kind: 4, down: 80}, mouse); on.left() != 0 {
		t.Error("the mouse counts as typed")
	}
	const want = "yes\r\x03\x1aä"
	put(append(keyRecords(want), mouse)...)
	got := ""
	for _, room := range []int{0, 5, 99} {
		b := make([]byte, room)
		n, err := on.keys.Read(b)
		if got += string(b[:n]); err != nil || on.left() != len(want)-len(got) {
			t.Errorf("%d are left after %q: %v", on.left(), got, err)
		}
	}
	if on.restore(); got != want || modes() != before {
		t.Errorf("%q, modes %#x, before %#x", got, modes(), before)
	}
}
