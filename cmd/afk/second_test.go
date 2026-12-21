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
	if len(stubs.ran) != n || !strings.Contains(out, "claude can't review this: it worked on this run") || notice != "the answer stands as it was" {
		t.Fatalf("ran %d, %q %q", len(stubs.ran)-n, out, notice)
	}
	stubs.installed = map[string]bool{"claude": true}
	_, out = printed(t, func() { h.second(tui.Decision{Second: true}, ran) })
	if len(stubs.ran) != n || !strings.Contains(out, "no CLI from a vendor other than anthropic") {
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

// The flags you pass to the CLI you started never reach the reviewer:
// one can be its way past read-only.
func TestSecondDropsPassFlags(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	h.pass = []string{"--yolo"}
	ran, _, _, _ := h.send(t, "add a total", engine.RouteFlags{Harness: "claude"}, nil)
	printed(t, func() { h.second(tui.Decision{Second: true}, ran) })
	argv := stubs.last()
	if filepath.Base(argv[0]) != "codex" || slices.Contains(argv, "--yolo") || !slices.Contains(argv, "read-only") {
		t.Fatalf("reviewer ran %q", argv)
	}
}

// An answer whose model's maker can't be told is not sent to a reviewer
// AFK picks, since it might be the same vendor.
func TestSecondNeedsAKnownAuthor(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	ran, _, _, _ := h.send(t, "add a total", engine.RouteFlags{Harness: "claude"}, nil)
	ran.route = engine.Route{Harness: "copilot", Model: "auto"}
	ran.tried = nil
	n := len(stubs.ran)
	_, out := printed(t, func() { h.second(tui.Decision{Second: true}, ran) })
	if len(stubs.ran) != n || !strings.Contains(out, "name the reviewer") {
		t.Fatalf("ran %d: %q", len(stubs.ran)-n, out)
	}
}

// The review prompt stays under what a CLI can be sent in one argument,
// cutting the diff and saying so.
func TestReviewPromptFits(t *testing.T) {
	var files []string
	for i := 0; i < 2000; i++ {
		files = append(files, "gen/file"+strings.Repeat("x", 20)+string(rune('a'+i%26))+".go")
	}
	p, ok := reviewPrompt(strings.Repeat("t", 40<<10), "claude / opus", "It failed (exit 1), so its changes may be half done.", strings.Repeat("a", 60<<10), files, strings.Repeat("+x\n", 30<<10), false)
	if !ok || len(p) > 120<<10 {
		t.Fatalf("prompt %d bytes, ok %v", len(p), ok)
	}
	for _, want := range []string{"and 1700 more", "(the task is cut here)", "It failed (exit 1)", "the diff is cut"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	p, _ = reviewPrompt("t", "a", "", "x", []string{"f"}, "```\n+a\n", false)
	if !strings.Contains(p, "````diff") {
		t.Errorf("a diff with a fence in it isn't fenced longer:\n%s", p)
	}
}

// After a run that failed, /second reviews that run, and its CLI's vendor
// counts as an author, not the earlier run's alone.
func TestSecondReviewsTheFailedRunNotAnEarlierOne(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	h.send(t, "add a total", engine.RouteFlags{Harness: "claude"}, nil)
	why := h.lastWhy
	stubs.answer = func(name string, _ []string) (string, int) {
		_ = os.WriteFile("half.go", []byte("package report\n"), 0o644)
		return "", 1
	}
	ran, _, _, out := h.send(t, "now the rest", engine.RouteFlags{Harness: "codex"}, nil)
	if !strings.Contains(why, "claude") || h.lastWhy != why {
		t.Fatalf("failed attempt changed /why from %q to %q", why, h.lastWhy)
	}
	if ran != nil || h.last == nil || h.last.prompt != "now the rest" {
		t.Fatalf("last turn %+v / %+v\n%s", ran, h.last, out)
	}
	stubs.answer = func(name string, _ []string) (string, int) { return said(name, "half done"), 0 }
	_, out = printed(t, func() { h.second(tui.Decision{Second: true}, h.last) })
	argv := stubs.last()
	sent := strings.Join(argv, "\x00")
	if filepath.Base(argv[0]) != "claude" || !strings.Contains(sent, "now the rest") || !strings.Contains(sent, "It failed (exit 1)") || !strings.Contains(sent, "- half.go") {
		t.Fatalf("reviewer %q\n%s", argv, out)
	}
	if strings.Contains(sent, "add a total") {
		t.Error("the earlier run was reviewed")
	}
}

// A task and file list too big to send are refused, not cut into a panic.
func TestReviewPromptTooBig(t *testing.T) {
	var files []string
	for i := 0; i < 300; i++ {
		files = append(files, strings.Repeat("d/", 230)+string(rune('a'+i%26)))
	}
	if _, ok := reviewPrompt("t", "a", "", strings.Repeat("a", 4<<10), files, "", false); ok {
		t.Fatal("an oversized prompt was said to fit")
	}
}
