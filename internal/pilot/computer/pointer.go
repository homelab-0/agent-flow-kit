package computer

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

var errMonitor = errors.New("computer: the monitor changed since the last picture, look again")

// Monitor is what a person needs to tell one monitor from another. Left is where it
// begins on the desktop, and Maker may be empty.
type Monitor struct {
	Name, Maker         string
	Left, Width, Height int
}

// pick finds the wanted monitor. No name will do if there is only one.
func pick(names []string, want string) (int, error) {
	i := slices.Index(names, want)
	switch {
	case len(names) == 0:
		return 0, errors.New("AFK finds no monitor on this desktop")
	case want == "" && len(names) == 1:
		return 0, nil
	case want == "":
		return 0, fmt.Errorf("there are %d monitors now: %s. Start AFK Pilot again to choose one", len(names), strings.Join(names, ", "))
	case i < 0:
		return 0, fmt.Errorf("the monitor %q is not connected, only: %s", want, strings.Join(names, ", "))
	}
	return i, nil
}

// inside refuses a place that is not in the last picture.
func inside(x, y, width, height int) error {
	if width == 0 {
		return errors.New("computer: look at the screen before using the mouse")
	}
	if x < 0 || y < 0 || x >= width || y >= height {
		return fmt.Errorf("computer: %d,%d is outside the %dx%d picture", x, y, width, height)
	}
	return nil
}

// box is a rectangle in the compositor's layout.
type box struct{ x, y, w, h int }

// place finds pixel x,y of a width by height picture of monitor m. The virtual
// mouse counts from the top left of the box around all monitors, here in
// thousandths, so it also returns that box's size.
func place(m box, all []box, x, y, width, height int) (px, py, ex, ey uint32) {
	left, top, right, bottom := m.x, m.y, m.x+m.w, m.y+m.h
	for _, o := range all {
		left, top, right, bottom = min(left, o.x), min(top, o.y), max(right, o.x+o.w), max(bottom, o.y+o.h)
	}
	px = uint32((float64(m.x-left) + (float64(x)+.5)*float64(m.w)/float64(width)) * 1000)
	py = uint32((float64(m.y-top) + (float64(y)+.5)*float64(m.h)/float64(height)) * 1000)
	return px, py, uint32(right-left) * 1000, uint32(bottom-top) * 1000
}
