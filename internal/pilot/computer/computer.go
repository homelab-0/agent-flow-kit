// Package computer sees one monitor and works the mouse and keyboard of a
// Wayland desktop that offers the wlroots capture and virtual input protocols.
package computer

import "errors"

// ErrLocked means nothing was done because the screen is locked.
var ErrLocked = errors.New("computer: the screen is locked")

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
