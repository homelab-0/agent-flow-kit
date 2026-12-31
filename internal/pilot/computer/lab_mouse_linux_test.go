//go:build lab

package computer

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

const mouseScene = `import QtQuick
Window {
	visible: true; visibility: Window.FullScreen
	MouseArea {
		anchors.fill: parent; acceptedButtons: Qt.AllButtons; hoverEnabled: false
		onPressed: m => console.log("press", m.button, m.x, m.y)
		onReleased: m => console.log("release", m.button, m.x, m.y)
		onWheel: w => console.log("wheel", w.angleDelta.x, w.angleDelta.y, w.x, w.y)
	}
	Component.onCompleted: console.log("ready")
}`

func expect(t *testing.T, line, kind string, values ...float64) {
	t.Helper()
	fields := strings.Fields(line)
	ok := len(fields) == len(values)+1 && fields[0] == kind
	for i := 0; ok && i < len(values); i++ {
		got, err := strconv.ParseFloat(fields[i+1], 64)
		ok = err == nil && math.Abs(got-values[i]) <= 1
	}
	if !ok {
		t.Errorf("window saw %q, want %s %v", line, kind, values)
	}
}

// pointerChecks clicks, drags and scrolls on a picture of width w whose pixels
// are 1/scale of a window unit.
func pointerChecks(t *testing.T, c *Computer, lines chan string, w, h int, scale float64) {
	t.Helper()
	look(t, c)
	unit := func(v int) float64 { return (float64(v) + .5) / scale }
	must(t, c.Click(ctx, 301, 203, "left", 1))
	seen := events(t, lines, 2)
	expect(t, seen[0], "press", 1, unit(301), unit(203))
	expect(t, seen[1], "release", 1, unit(301), unit(203))
	must(t, c.Click(ctx, w-3, h-3, "right", 1))
	expect(t, events(t, lines, 2)[0], "press", 2, unit(w-3), unit(h-3))
	must(t, c.Drag(ctx, 100, 300, 500, 400))
	seen = events(t, lines, 2)
	expect(t, seen[0], "press", 1, unit(100), unit(300))
	expect(t, seen[1], "release", 1, unit(500), unit(400))
	must(t, c.Scroll(ctx, 200, 200, 0, 2))
	for _, line := range events(t, lines, 2) {
		expect(t, line, "wheel", 0, -120, unit(200), unit(200))
	}
	must(t, c.Scroll(ctx, 200, 200, -1, 0))
	expect(t, events(t, lines, 1)[0], "wheel", 120, 0, unit(200), unit(200))
}

func TestLabMouse(t *testing.T) {
	lines := show(t, mouseScene)
	c, err := Open(ctx, "")
	must(t, err)
	defer c.Close()
	if err := c.Move(ctx, 1, 1); err == nil {
		t.Error("moved without a picture")
	}
	screens(t, c, func(t *testing.T, w, h int, scale float64) { pointerChecks(t, c, lines, w, h, scale) })

	look(t, c)
	sway(t, "output HEADLESS-1 scale 2")
	if err := c.Click(ctx, 1, 1, "left", 1); err == nil {
		t.Error("clicked on a picture taken before the scale changed")
	}
	sway(t, "output HEADLESS-1 scale 1")

	// A drag cut off halfway, either way, still lets the button go.
	look(t, c)
	for _, byRelease := range []bool{false, true} {
		stopping, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- c.Drag(stopping, 10, 10, 900, 700) }()
		expect(t, events(t, lines, 1)[0], "press", 1, 10.5, 10.5)
		if byRelease {
			must(t, c.Release())
		} else {
			cancel()
		}
		if err := <-done; !errors.Is(err, context.Canceled) || len(c.buttons) != 0 {
			t.Error("cut off drag:", err, c.buttons)
		}
		cancel()
		if line := events(t, lines, 1)[0]; !strings.HasPrefix(line, "release 1 ") {
			t.Error("after a cut off drag:", line)
		}
		time.Sleep(200 * time.Millisecond)
		if len(lines) != 0 {
			t.Error("input went on after the stop:", <-lines)
		}
	}
	must(t, c.Release())
	must(t, c.Release())
}
