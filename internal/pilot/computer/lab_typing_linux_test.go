//go:build lab

package computer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const sample = "é first € \"quoted\" 'x' \\ $HOME 😀 日本語\n\tabcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#%^&*()_+{}|:<>? last é"

func terminal(t *testing.T) func() string {
	typed, _ := namedTerminal(t, "typed")
	return typed
}

// namedTerminal opens a real terminal window and returns what has been typed in
// it, and a way to close it.
func namedTerminal(t *testing.T, name string) (func() string, func()) {
	t.Helper()
	ready, into := "/tmp/ready-"+name, "/tmp/in-"+name
	_ = os.Remove(ready)
	_ = os.Remove(into)
	window := exec.Command("foot", "sh", "-c", "stty -icanon -echo; : >"+ready+"; exec cat >"+into)
	must(t, window.Start())
	closing := func() { _ = window.Process.Kill(); _ = window.Wait() }
	t.Cleanup(closing)
	for i := 0; ; i++ {
		if _, err := os.Stat(ready); err == nil {
			break
		} else if i > 100 {
			t.Fatal("no terminal")
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	return func() string {
		time.Sleep(300 * time.Millisecond)
		data, err := os.ReadFile(into)
		must(t, err)
		return string(data)
	}, closing
}

// inUse is the key map a program on this desktop is being told to use.
func inUse(t *testing.T) []byte {
	t.Helper()
	watcher, err := Open(ctx, "")
	must(t, err)
	defer watcher.Close()
	return watcher.theirs
}

func typingChecks(t *testing.T) {
	typed := terminal(t)
	c, err := Open(ctx, "")
	must(t, err)
	defer c.Close()
	// No keyboard has ever typed here: the first and last characters count.
	must(t, c.Type(ctx, sample))
	if got := typed(); got != sample {
		t.Errorf("first typing: %q\nwant %q", got, sample)
	}

	// The person: a keyboard of their own with a map unlike any we make.
	person, err := Open(ctx, "")
	must(t, err)
	defer person.Close()
	must(t, person.setKeymap([]byte(keymap([]key{{30, "U0416"}}))))
	person.setModifiers(0)
	theirKey := func() {
		must(t, person.tap(ctx, 30))
	}
	start := len(typed())
	theirKey()
	before := inUse(t)
	sway(t, "bindsym Mod4+t exec touch /tmp/super")
	_ = os.Remove("/tmp/super")
	sway(t, "bindsym Mod4+Shift+1 exec touch /tmp/moved")
	_ = os.Remove("/tmp/moved")
	must(t, c.Type(ctx, sample))
	for _, chord := range []string{"shift+q", "shift+1", "shift+;", "ctrl+j", "alt+x", "up", "super+t", "super+shift+1", "enter"} {
		must(t, c.Press(ctx, chord))
	}
	after := inUse(t)
	zhe := bytes.Contains(before, []byte("Cyrillic_ZHE")) || bytes.Contains(before, []byte("0x1000416"))
	if !zhe || !bytes.Equal(before, after) {
		t.Errorf("the person's key map is not back (theirs seen first: %v, %d then %d bytes)", zhe, len(before), len(after))
	}
	theirKey()
	if got, want := typed()[start:], "Ж"+sample+"Q!:\n\x1bx\x1b[A\nЖ"; got != want {
		t.Errorf("terminal got %q\nwant %q", got, want)
	}
	time.Sleep(300 * time.Millisecond)
	for _, shortcut := range []string{"/tmp/super", "/tmp/moved"} {
		if _, err := os.Stat(shortcut); err != nil {
			t.Error("a super shortcut did not reach the desktop:", shortcut)
		}
	}

	// Cancelling and Release both stop typing at once and leave nothing held.
	for name, stop := range map[string]func(context.CancelFunc){
		"cancel":  func(cancel context.CancelFunc) { cancel() },
		"release": func(context.CancelFunc) { must(t, c.Release()) },
	} {
		start := len(typed())
		stopping, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- c.Type(stopping, strings.Repeat("z", 5000)) }()
		time.Sleep(400 * time.Millisecond)
		began := time.Now()
		stop(cancel)
		err := <-done
		cancel()
		if !errors.Is(err, context.Canceled) || time.Since(began) > 500*time.Millisecond {
			t.Errorf("%s: %v after %v", name, err, time.Since(began))
		}
		got := typed()[start:]
		if len(got) == 0 || len(got) >= 5000 || typed()[start:] != got || strings.Trim(got, "z") != "" {
			t.Errorf("%s: %d characters arrived", name, len(got))
		}
		if c.mapped || !bytes.Equal(before, inUse(t)) {
			t.Errorf("%s: something is still held", name)
		}
	}
	must(t, c.Release())
	must(t, c.Release())
}

func TestLabTyping(t *testing.T) {
	t.Run("scale1", typingChecks)
	sway(t, "output HEADLESS-1 scale 2")
	defer sway(t, "output HEADLESS-1 scale 1")
	t.Run("scale2", typingChecks)
}
