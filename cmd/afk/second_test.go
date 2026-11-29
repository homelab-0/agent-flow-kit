package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// /second sends the last answer and its changes to another vendor,
// read-only, shows the review under the answer and records it.
func TestSecondReviewsWithAnotherVendor(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	stubs.answer = func(name string, _ []string) (string, int) {
		if name == "claude" {
			_ = os.WriteFile("report.go", []byte("package report\n\nfunc Total() int { return 42 }\n"), 0o644)
			return said(name, "I added Total."), 0
		}
		return said(name, "Looks fine, but Total has no test."), 0
	}
	ran, _, _, out := h.send(t, "add a total", engine.RouteFlags{Harness: "claude"}, nil)
	if ran == nil || ran.answer != "I added Total." {
		t.Fatalf("run: %+v\n%s", ran, out)
	}
	if why := canSecond(ran); why != "" {
		t.Fatal(why)
	}
	var notice string
	_, out = printed(t, func() { notice = h.second(tui.Decision{Second: true}, ran) })
	argv := stubs.last()
	if filepath.Base(argv[0]) != "codex" {
		t.Fatalf("reviewed by %q\n%s", argv, out)
	}
	if !slices.Contains(argv, "read-only") {
		t.Errorf("the review wasn't read-only: %q", argv)
	}
	sent := strings.Join(argv, "\x00")
	for _, want := range []string{"## The task it was given\n\nadd a total", "I added Total.", "- report.go", "+func Total() int { return 42 }"} {
		if !strings.Contains(sent, want) {
			t.Errorf("the review prompt lacks %q", want)
		}
	}
	if !strings.Contains(out, "Total has no test.") || !strings.Contains(out, "second opinion on "+ran.rec.ID) || !strings.Contains(notice, "second opinion from codex") {
		t.Errorf("transcript %q, notice %q", out, notice)
	}
	dir, _ := runrec.Dir()
	found := false
	for _, r := range runrec.Load(dir, time.Time{}) {
		if r.Where == "second" && r.Reviews == ran.rec.ID && r.Route.Harness == "codex" {
			found = true
		}
	}
	if !found {
		t.Error("no record of the review")
	}
}

// /second never goes to the vendor that wrote the answer.
func TestSecondRefusesTheAuthorsVendor(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	ran, _, _, _ := h.send(t, "add a total", engine.RouteFlags{Harness: "claude"}, nil)
	n := len(stubs.ran)
	var notice string
	_, out := printed(t, func() { notice = h.second(tui.Decision{Second: true, SecondTo: "claude"}, ran) })
	if len(stubs.ran) != n || !strings.Contains(out, "/second goes to another vendor") || notice != "the answer stands as it was" {
		t.Fatalf("ran %d, %q %q", len(stubs.ran)-n, out, notice)
	}
	stubs.installed = map[string]bool{"claude": true}
	_, out = printed(t, func() { h.second(tui.Decision{Second: true}, ran) })
	if len(stubs.ran) != n || !strings.Contains(out, "no CLI from another vendor") {
		t.Fatalf("ran %d, %q", len(stubs.ran)-n, out)
	}
}

func TestCanSecond(t *testing.T) {
	if canSecond(nil) == "" {
		t.Error("nothing to review was reviewable")
	}
	if canSecond(&ranHere{}) == "" {
		t.Error("a run with no answer was reviewable")
	}
}
