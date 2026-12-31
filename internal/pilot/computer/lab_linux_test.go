//go:build lab

// The real checks. testdata/lab.sh runs them inside a private headless Sway.
package computer

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const scene = `import QtQuick
Window {
	visible: true; visibility: Window.FullScreen; color: "#0000ff"
	Rectangle { x: 40; y: 40; width: 100; height: 100; color: "#ff0000" }
	Component.onCompleted: console.log("ready")
}`

var ctx = context.Background()

// These tests click and type. So nothing in this package runs with the lab tag unless
// it is in the lab's sandbox, which has none of this computer's desktop or sound.
func init() {
	refuse := func(why string) {
		fmt.Fprintln(os.Stderr, "FAIL: "+why+", so this is not the lab's sandbox. testdata/lab.sh starts these tests in it.")
		os.Exit(1)
	}
	for _, path := range []string{"/run", "/dev/snd"} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			refuse(path + " is here")
		}
	}
	// The programs that AFK starts don't get all of these. Without them they reach nothing.
	for name, inside := range map[string]string{"XDG_RUNTIME_DIR": "/tmp/rt", "SWAYSOCK": "/tmp/rt/sway-ipc.", "WAYLAND_DISPLAY": "wayland-"} {
		if value := os.Getenv(name); value != "" && (!strings.HasPrefix(value, inside) || strings.Contains(value, "..")) {
			refuse(name + " is " + value)
		}
	}
}

// The last check ends Sway: losing the compositor is an error, not a picture.
func TestMain(m *testing.M) {
	code := m.Run()
	// Opened only now, so the tests start without any keyboard on the seat.
	c, err := Open(ctx, "")
	if err == nil {
		_ = exec.Command("swaymsg", "exit").Run()
		time.Sleep(500 * time.Millisecond)
		if f, err := c.Look(ctx); err == nil || f.PNG != nil {
			println("FAIL: looked at a compositor that is gone")
			code = 1
		} else {
			println("lost compositor:", err.Error())
		}
	}
	os.Exit(code)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func sway(t *testing.T, command string) {
	t.Helper()
	out, err := exec.Command("swaymsg", command).CombinedOutput()
	if err != nil {
		t.Fatalf("swaymsg %s: %s", command, out)
	}
	time.Sleep(500 * time.Millisecond)
}

func look(t *testing.T, c *Computer) (Frame, image.Image) {
	t.Helper()
	f, err := c.Look(ctx)
	must(t, err)
	img, err := png.Decode(bytes.NewReader(f.PNG))
	must(t, err)
	return f, img
}

// show opens the test window and returns what it reports.
func show(t *testing.T, qml string) chan string {
	t.Helper()
	must(t, os.WriteFile("/tmp/scene.qml", []byte(qml), 0o600))
	window := exec.Command("qml6", "/tmp/scene.qml")
	window.Env = append(os.Environ(), "QT_QPA_PLATFORM=wayland", "QT_FORCE_STDERR_LOGGING=1")
	stderr, err := window.StderrPipe()
	must(t, err)
	must(t, window.Start())
	t.Cleanup(func() { _ = window.Process.Kill(); _ = window.Wait() })
	lines := make(chan string, 100)
	go func() {
		for s := bufio.NewScanner(stderr); s.Scan(); {
			if strings.HasPrefix(s.Text(), "qml: ") {
				lines <- s.Text()
			}
		}
	}()
	events(t, lines, 1)
	time.Sleep(time.Second)
	return lines
}

// events reads the next n things the window saw.
func events(t *testing.T, lines chan string, n int) (seen []string) {
	t.Helper()
	for len(seen) < n {
		select {
		case line := <-lines:
			seen = append(seen, strings.TrimPrefix(line, "qml: "))
		case <-time.After(5 * time.Second):
			t.Fatalf("window saw only %q", seen)
		}
	}
	return seen
}

// pictureCheck looks at the window on a picture of width w whose pixels are
// 1/scale of a window unit.
func pictureCheck(t *testing.T, c *Computer, w, h int, scale float64) {
	t.Helper()
	f, img := look(t, c)
	if f.Width != w || f.Height != h {
		t.Fatalf("picture is %dx%d, want %dx%d", f.Width, f.Height, w, h)
	}
	at := func(v int) int { return int(float64(v) * scale) }
	for _, p := range []struct{ x, y, red int }{{42, 42, 255}, {138, 138, 255}, {36, 36, 0}, {144, 90, 0}} {
		r, _, b, _ := img.At(at(p.x), at(p.y)).RGBA()
		if int(r>>8) != p.red || int(b>>8) != 255-p.red {
			t.Errorf("pixel at window %d,%d is red %d blue %d", p.x, p.y, r>>8, b>>8)
		}
	}
}

// screens runs check with the scale and every turn a monitor can have, then
// with a second monitor to the left and above, so the layout starts below zero.
func screens(t *testing.T, c *Computer, check func(t *testing.T, w, h int, scale float64)) {
	t.Run("scale1", func(t *testing.T) { check(t, 1280, 800, 1) })
	sway(t, "output HEADLESS-1 scale 2")
	t.Run("scale2", func(t *testing.T) { check(t, 1280, 800, 2) })
	for _, turn := range []string{"90", "270", "180"} {
		sway(t, "output HEADLESS-1 scale 1 transform "+turn)
		w, h := 800, 1280
		if turn == "180" {
			w, h = 1280, 800
		}
		t.Run("turned"+turn, func(t *testing.T) { check(t, w, h, 1) })
	}
	sway(t, "output HEADLESS-1 transform normal")
	sway(t, "create_output")
	// Sway numbers each new output, so ask for the name it got.
	_, err := c.Look(ctx)
	second := ""
	for _, m := range c.monitors {
		if m.name != "HEADLESS-1" {
			second = m.name
		}
	}
	if err == nil || second == "" || !strings.Contains(err.Error(), second) {
		t.Error("two monitors and no name:", err)
	}
	sway(t, "output "+second+" resolution 2560x1440 position -2560 -300")
	sway(t, "output HEADLESS-1 position 0 0")
	defer func() {
		sway(t, "output "+second+" unplug")
		c.want = ""
	}()
	c.want = "HEADLESS-1"
	t.Run("offset", func(t *testing.T) { check(t, 1280, 800, 1) })
	c.want = second
	if f, _ := look(t, c); f.Width != 1600 || f.Height != 900 {
		t.Errorf("large monitor picture is %dx%d", f.Width, f.Height)
	}
}

func TestLabPicture(t *testing.T) {
	show(t, scene)
	c, err := Open(ctx, "")
	must(t, err)
	defer c.Close()
	screens(t, c, func(t *testing.T, w, h int, scale float64) { pictureCheck(t, c, w, h, scale) })
}
