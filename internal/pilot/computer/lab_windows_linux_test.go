//go:build lab

package computer

import (
	"bufio"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

func workspace(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("swaymsg", "-r", "-t", "get_workspaces").Output()
	must(t, err)
	for _, one := range regexp.MustCompile(`(?s)\{[^{]*?"name": *"(\w+)".*?"focused": *(true|false)`).FindAllSubmatch(out, -1) {
		if string(one[2]) == "true" {
			return string(one[1])
		}
	}
	return ""
}

func TestLabWindows(t *testing.T) {
	sway(t, "workspace 1")
	c, err := Open(ctx, "")
	must(t, err)
	defer c.Close()
	if _, err := c.Focused(ctx); !errors.Is(err, ErrNoFocus) {
		t.Error("an empty desktop:", err)
	}
	inA, closeA := namedTerminal(t, "a")
	a, err := c.Focused(ctx)
	must(t, err)
	inB, _ := namedTerminal(t, "b")
	sway(t, "mark bee")

	// back gives A the focus, types, and checks that only A got the text.
	wantA, wantB := "", "bee"
	must(t, c.Type(ctx, wantB))
	back := func(situation, text string) {
		t.Helper()
		must(t, c.Refocus(ctx, a))
		must(t, c.Type(ctx, text))
		wantA += text
		if gotA, gotB := inA(), inB(); gotA != wantA || gotB != wantB {
			t.Errorf("%s: A has %q want %q, B has %q want %q", situation, gotA, wantA, gotB, wantB)
		}
	}
	back("beside each other", "first ")

	sway(t, "move container to workspace 2")
	must(t, c.Type(ctx, " more"))
	wantB += " more"
	back("A on another workspace", "second ")
	if now := workspace(t); now != "2" {
		t.Error("looking at workspace", now)
	}

	sway(t, "workspace 9")
	if _, err := c.Focused(ctx); !errors.Is(err, ErrNoFocus) {
		t.Error("an empty workspace:", err)
	}
	back("from an empty workspace", "third")

	// B takes the focus the moment A gets it, while Refocus is still waiting.
	sway(t, "[con_mark=bee] focus")
	for range 3 {
		events := exec.Command("swaymsg", "-r", "-t", "subscribe", "-m", `["window"]`)
		out, err := events.StdoutPipe()
		must(t, err)
		must(t, events.Start())
		taken := make(chan error, 1)
		go func() {
			for s := bufio.NewScanner(out); s.Scan(); {
				if strings.Contains(s.Text(), `"focus"`) {
					taken <- exec.Command("swaymsg", "[con_mark=bee] focus").Run()
					break
				}
			}
		}()
		time.Sleep(300 * time.Millisecond)
		err = c.Refocus(ctx, a)
		if err == nil || !strings.Contains(err.Error(), "taken from the window") {
			t.Error("focus taken during Refocus:", err)
		}
		must(t, <-taken)
		_ = events.Process.Kill()
		_ = events.Wait()
	}
	back("after the focus was taken", " fourth")

	closeA()
	time.Sleep(500 * time.Millisecond)
	if err := c.Refocus(ctx, a); !errors.Is(err, ErrWindowGone) {
		t.Error("a closed window:", err)
	}
}
