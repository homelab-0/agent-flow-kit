package main

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"
)

// keyRecords is s typed on a Windows console: each key goes down and up.
func keyRecords(s string) (all []pilotRecord) {
	for _, c := range utf16.Encode([]rune(s)) {
		all = append(all, pilotRecord{kind: 1, down: 1, repeat: 1, char: c}, pilotRecord{kind: 1, repeat: 1, char: c})
	}
	return all
}

func TestPilotDriveKeys(t *testing.T) {
	if size := unsafe.Sizeof(pilotRecord{}); size != 20 {
		t.Errorf("Windows writes 20 bytes for each, not %d", size)
	}
	mouse, size := pilotRecord{kind: 2, down: 7, repeat: 1, char: 'm'}, pilotRecord{kind: 4, down: 80, char: 's'}
	emoji := keyRecords("😀")
	for want, records := range map[string][]pilotRecord{
		"yes\r":                       keyRecords("yes\r"),
		driveStopKeys + "\x1b[200~ä😀": keyRecords(driveStopKeys + "\x1b[200~ä😀"),
		"xxx":                         {{kind: 1, down: 1, repeat: 3, char: 'x'}},
		"":                            {mouse, size, {kind: 1, down: 1, repeat: 1, key: 0x10}}, // Shift by itself
		"é":                           {{kind: 1, repeat: 1, key: 0x12, char: 'é'}},            // by its number, with Alt
		"\x1b[I\x1b[O":                {{kind: 16, down: 1}, mouse, {kind: 16}},
		"b":                           {emoji[0], keyRecords("b")[0]}, // after half a character
	} {
		var k pilotKeys
		if n, got := k.pending(records), string(k.bytes(records)); n != len(want) || got != want {
			t.Errorf("%q, not %q, and %d wait", got, want, n)
		}
	}
	// Half a character is something, too.
	var k pilotKeys
	if k.pending(emoji[:1]) != 1 || len(k.bytes(emoji[:2])) != 0 || k.pending(nil) != 1 || string(k.bytes(emoji[2:])) != "😀" || k.pending(nil) != 0 {
		t.Error("half a character got lost")
	}
}

// An old console window doesn't tell what is pasted. It all comes at once.
func TestPilotDriveBulk(t *testing.T) {
	g := newDriveRig(t, drivePlan{})
	g.term.redraw(func() { g.term.bulk = 3 })
	g.see(driveStart)
	g.key("yes\r")
	g.see("› yes _") // its Enter does not count
	time.Sleep(2 * driveEscape)
	g.now("\r")
	g.see("A pasted yes does not count")
	time.Sleep(2 * driveEscape)
	for _, key := range []string{"y", "es", "\r"} { // two can come at once from a fast typist
		g.now(key)
	}
	g.see("What should AFK do?")
	g.key("write a long")
	g.now("er\r") // what was too much for one read
	g.see("› write a longer _")
	time.Sleep(2 * driveEscape)
	g.now("\x7f\x7f\x7f\x7f\x7f") // Backspace held down
	g.see("› write a lo_")
	g.now("\x1b[200~ng\r\x1b[201~") // a terminal that does tell
	g.see("› write a long _")
	time.Sleep(2 * driveEscape)
	g.now("abc\x03def") // Ctrl+C counts in the middle of anything
	if err := g.over(); err != nil || len(g.link.seen()) != 0 {
		t.Error(err, g.link.seen())
	}
}

// A stop stops in one read with its Enter, pasted, and in the middle of a question. A
// text that only begins with it does not.
func TestPilotDriveStopHoweverItCame(t *testing.T) {
	for bulk, stops := range map[int][]string{0: {"\x1b[200~ stop\n\x1b[201~"}, 3: {"stop\r", "STOP\r\n"}} {
		for _, stop := range stops {
			g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, "confirm \"send it\"\npress enter at 5 5 \"send\"")
			g.term.redraw(func() { g.term.bulk = bulk })
			g.see(driveStart)
			for _, key := range []string{"y", "es", "\r"} {
				g.key(key)
			}
			g.see("AFK wants your yes")
			g.key("\x1b[200~stop it\r\x1b[201~")
			g.see("› stop it")
			g.now("\x15")
			time.Sleep(2 * driveEscape)
			g.now(stop)
			g.see("You stopped it", "Goal › _")
			if log, _, _, _ := g.desk.state(); strings.Contains(log, "press") {
				t.Errorf("%q: %s", stop, log)
			}
		}
	}
}

// Pilot's tab was pulled out: its terminal has the keyboard, and another window is in front.
func TestPilotDriveMovedToAnotherWindow(t *testing.T) {
	d, desk, _ := newFakeDrive(t, nil)
	d.hands.windowed = true
	press := func(when string, want error) {
		t.Helper()
		if err := d.hands.Press(t.Context(), "enter"); !errors.Is(err, want) {
			t.Error(when, err)
		}
	}
	d.Keyboard(true)
	if err := d.hands.Click(t.Context(), 1, 1, "left", 1); !errors.Is(err, errPilotLost) {
		t.Error("the terminal still has the keyboard", err)
	}
	press("still", errPilotLost)
	time.AfterFunc(pilotMovedWait/4, func() { d.Keyboard(false) })
	if err := d.hands.Click(t.Context(), 1, 1, "left", 1); err != nil {
		t.Error("the terminal was only late", err)
	}
	press("after that", nil)
	d.Keyboard(true)
	desk.to("pilot")
	press("in front", errPilotFocus)
	d.hands.windowed = false
	desk.to("app")
	press("where terminals can say so of a launcher", nil)
}

// Where launchers are windows, a terminal without the keyboard lets no keys in.
func TestPilotDriveWindowed(t *testing.T) {
	for i, focus := range []string{"pilot", "", "pilot", ""} {
		d, desk, _ := newFakeDrive(t, nil)
		d.hands.windowed = true
		opened := d.hands.Click(t.Context(), 1, 1, "left", 1)
		if i > 1 {
			opened = d.hands.Press(t.Context(), "super")
		}
		d.Keyboard(false)
		desk.to(focus)
		if err := d.hands.Type(t.Context(), "a"); opened != nil || !errors.Is(err, errPilotFocus) {
			t.Errorf("%d: %q got keys: %v, %v", i, focus, opened, err)
		}
	}
}
