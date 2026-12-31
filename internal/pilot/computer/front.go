//go:build linux || windows

package computer

import (
	"context"
	"errors"
	"slices"
	"time"
)

// Which window gets the keys and the wheel on Windows. Nothing here calls Windows,
// so the tests of it also run on Linux.

// errNoWindow is not ErrNoFocus. That one means that the keys go to a launcher,
// which is no window on Linux, and lets them through. On Windows a launcher, the
// Start menu and every panel is a window, and none has the focus only while it goes
// from one to another. The next one is then not known, so nothing may be typed.
var errNoWindow = errors.New("computer: Windows does not say which window has the focus")

var errOther = errors.New("computer: another window has the focus now, so the keys were not sent, or not all of them")

// target is the window that keys go to: the one that was named last, and only while
// it is in front. If none ever was, it is the one in front. The zero W is no window.
func target[W comparable](named *W, front W) (W, error) {
	var none W
	if front == none {
		return none, errNoWindow
	} else if named != nil && *named != front {
		return none, errOther
	}
	return front, nil
}

// switches reports whether a chord may bring up another window, such as the Start menu.
func switches(mods []modifier) bool {
	return slices.ContainsFunc(mods, func(m modifier) bool { return m.real == "Mod4" || m.real == "Mod1" })
}

// settles is how long nothing else is sent after a piece of text. Enter can close a
// window or open one, and then waits as long as Linux does before the first key.
func settles(piece []rune) time.Duration {
	if len(piece) > 0 && piece[len(piece)-1] == '\n' {
		return pressWait
	}
	return 10 * time.Millisecond
}

const pressWait = 60 * time.Millisecond

const turnWait = 300 * time.Millisecond

// turned waits until another window than from is in front, but not for long: many
// chords bring up none. While none is in front, the next one is still to come.
func turned[W comparable](ctx context.Context, from W, front func() W) error {
	var none W
	for end := time.Now().Add(turnWait); time.Now().Before(end); {
		if now := front(); now != none && now != from {
			break
		} else if err := pause(ctx, 10*time.Millisecond); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// wheelToMouse is the setting with which every wheel turns what is under the mouse.
// With the others it can go to the window with the focus.
const wheelToMouse = 2

func wheelReaches[W comparable](setting uint32, under, front W) error {
	if setting == wheelToMouse || under == front {
		return nil
	}
	return errors.New("computer: Windows is set to turn the wheel in the window with the focus, and the mouse is over another one, so nothing was scrolled; click in that window first")
}
