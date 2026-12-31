package computer

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// everything tries each thing a Computer can do to the screen.
func everything(ctx context.Context, c *Computer) map[string]error {
	_, look := c.Look(ctx)
	return map[string]error{
		"look": look, "move": c.Move(ctx, 1, 1), "click": c.Click(ctx, 1, 1, "left", 1),
		"drag": c.Drag(ctx, 1, 1, 2, 2), "scroll": c.Scroll(ctx, 1, 1, 0, 1),
		"type": c.Type(ctx, "secret"), "press": c.Press(ctx, "enter"),
	}
}

func wantLocked(t *testing.T, results map[string]error) {
	t.Helper()
	for action, err := range results {
		if !errors.Is(err, ErrLocked) {
			t.Errorf("%s on a locked screen: %v", action, err)
		}
	}
}

// saw checks what reached the desktop.
func saw(t *testing.T, s *standIn, moves, keys, buttons int) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.moves != moves || s.keys != keys || s.buttons != buttons || s.held != 0 {
		t.Errorf("desktop saw %d moves, %d keys, %d buttons, %d held; want %d, %d, %d, none", s.moves, s.keys, s.buttons, s.held, moves, keys, buttons)
	}
}

func TestLockedFromTheStart(t *testing.T) {
	s := &standIn{hyprland: true, upright: true, locked: true}
	ctx, c := openStandIn(t, s)
	if !c.DetectsLock() {
		t.Error("lock detection not reported")
	}
	wantLocked(t, everything(ctx, c))
	saw(t, s, 0, 0, 0)
}

func TestLockingAndUnlocking(t *testing.T) {
	s := &standIn{hyprland: true, upright: true}
	ctx, c := openStandIn(t, s)
	if _, err := c.Look(ctx); err != nil {
		t.Fatal(err)
	}
	s.lock(true)
	wantLocked(t, everything(ctx, c))
	saw(t, s, 0, 0, 0)
	s.lock(false)
	if err := c.Click(ctx, 1, 1, "left", 1); err != nil {
		t.Error("after unlocking:", err)
	}
	saw(t, s, 1, 0, 1)
}

func TestLockingDuringTyping(t *testing.T) {
	s := &standIn{hyprland: true, lockAtKey: 3}
	ctx, c := openStandIn(t, s)
	if err := c.Type(ctx, "a long password"); !errors.Is(err, ErrLocked) {
		t.Error("typing went on:", err)
	}
	saw(t, s, 0, 3, 0)
	if c.mapped {
		t.Error("our key map was left in place")
	}
}

func TestLockingDuringDrag(t *testing.T) {
	s := &standIn{hyprland: true, upright: true, lockAtButton: true}
	ctx, c := openStandIn(t, s)
	if _, err := c.Look(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.Drag(ctx, 1, 1, 6, 3); !errors.Is(err, ErrLocked) {
		t.Error("dragging went on:", err)
	}
	saw(t, s, 1, 0, 1)
}

func TestNoLockDetection(t *testing.T) {
	_, c := openStandIn(t, &standIn{})
	if c.DetectsLock() {
		t.Error("claims to detect a lock it is never told about")
	}
}

func TestKeysTravelWithTheirRelease(t *testing.T) {
	s := &standIn{}
	ctx, c := openStandIn(t, s)
	if err := c.Type(ctx, "Ab é\n"); err != nil {
		t.Fatal(err)
	}
	if err := c.Press(ctx, "ctrl+shift+t"); err != nil {
		t.Fatal(err)
	}
	saw(t, s, 0, 8, 0)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.split {
		t.Error("a key went down in a write of its own")
	}
}

func TestSlowCapture(t *testing.T) {
	ctx, c := openStandIn(t, &standIn{silent: true})
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	_, err := c.Look(short)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "permission to capture, or the monitor may be off") {
		t.Error(err)
	}
}

func TestSecondBufferOffer(t *testing.T) {
	ctx, c := openStandIn(t, &standIn{secondOffer: true})
	f, err := c.Look(ctx)
	if err != nil {
		t.Fatal(err)
	}
	redTopLeft(t, f, 8, 4)
}
