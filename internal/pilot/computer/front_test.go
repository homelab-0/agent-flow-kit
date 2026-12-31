//go:build linux || windows

package computer

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestKeysOnlyToNamedWindow(t *testing.T) {
	a, none := 1, 0
	for _, c := range []struct {
		named *int
		front int
		want  error
	}{{nil, 2, nil}, {nil, 0, errNoWindow}, {&a, 1, nil}, {&a, 2, errOther}, {&a, 0, errNoWindow}, {&none, 2, errOther}, {&none, 0, errNoWindow}} {
		if got, err := target(c.named, c.front); err != c.want || err == nil && got != c.front {
			t.Errorf("%+v: %d, %v", c, got, err)
		}
	}
}

func TestChordWaitsForWindow(t *testing.T) {
	for s, want := range map[string]bool{"super": true, "alt+tab": true, "ctrl+alt+x": true, "win+r": true, "ctrl+shift+t": false, "enter": false} {
		if mods, _, err := chord(s); err != nil || switches(mods) != want {
			t.Errorf("%q: %v, %v", s, !want, err)
		}
	}
	calls := 0
	begun := time.Now()
	err := turned(context.Background(), 1, func() int { // the old one, none, the new one
		calls++
		return []int{1, 1, 0, 0, 2}[calls-1]
	})
	if err != nil || calls != 5 || time.Since(begun) >= turnWait {
		t.Errorf("a new window: %v after %d looks", err, calls)
	}
	for _, front := range []int{0, 1} {
		begun = time.Now()
		if err := turned(context.Background(), 1, func() int { return front }); err != nil || time.Since(begun) < turnWait {
			t.Errorf("with %d in front it waited %v, %v", front, time.Since(begun), err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := turned(ctx, 1, func() int { cancel(); return 1 }); !errors.Is(err, context.Canceled) {
		t.Error("it went on after the end:", err)
	}
}

func TestWaitsAfterEnter(t *testing.T) {
	for text, want := range map[string]time.Duration{"ok\n": pressWait, "\n": pressWait, "ok": 10 * time.Millisecond, "a\t": 10 * time.Millisecond} {
		if got := settles([]rune(text)); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestWheelReaches(t *testing.T) {
	for setting, always := range []bool{false, false, true} {
		if wheelReaches(uint32(setting), 1, 1) != nil || (wheelReaches(uint32(setting), 1, 2) == nil) != always {
			t.Error("wheel with setting", setting)
		}
	}
}
