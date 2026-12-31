// Package computer sees one monitor and works the mouse and keyboard of Windows, or
// of a Wayland desktop that offers the wlroots capture and virtual input protocols.
package computer

import (
	"errors"
	"fmt"
)

// ErrLocked means nothing was done because the screen is locked.
var ErrLocked = errors.New("computer: the screen is locked")

// ErrAway is ErrLocked on Windows, which shows the lock screen and the question for an
// administrator's permission on a desktop of their own.
var ErrAway = fmt.Errorf("%w, or Windows is asking for an administrator's permission", ErrLocked)

// What Focused and Refocus report when the focus cannot be kept track of.
var (
	ErrNoFocusControl = errors.New("computer: this desktop cannot say or change which window has the focus")
	ErrNoFocus        = errors.New("computer: no window has the focus")
	ErrWindowGone     = errors.New("computer: that window is gone")
)

// Frame is one picture of the monitor. Mouse coordinates are its pixels.
type Frame struct {
	PNG           []byte
	Width, Height int
}
