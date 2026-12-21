package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

func TestRunModelShowsTheTurnAndStops(t *testing.T) {
	release := make(chan struct{})
	var cancelled bool
	m := NewRun(true, false, func(ctx context.Context, ev func(RunEvent)) {
		ev(RunEvent{Note: "claude/opus failed (pool); trying codex / sol"})
		ev(RunEvent{Label: "codex / sol · medium"})
		select {
		case <-ctx.Done():
			cancelled = true
		case <-release:
		}
	})
	start := time.Unix(1795000000, 0)
	m.now = func() time.Time { return start.Add(12 * time.Second) }
	m.started = start
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "Routing") || !strings.Contains(s, "esc stop") {
		t.Errorf("before a route is known: %q", s)
	}
	// News reaches the frame as the work reports it.
	m.report(RunEvent{Note: " a note "})
	m.report(RunEvent{Label: "codex / sol · medium"})
	m.Update(runEventMsg{<-m.events, true})
	m.Update(runEventMsg{<-m.events, true})
	s := ansi.Strip(m.Render())
	if !strings.Contains(s, "  a note") || !strings.Contains(s, "Running  codex / sol · medium · 12s") {
		t.Errorf("running: %q", s)
	}
	// esc stops the turn; the program ends only when the work returns.
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.Stopped || cmd != nil || m.ctx.Err() == nil {
		t.Fatalf("esc: stopped %v", m.Stopped)
	}
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "Stopping") || strings.Contains(s, "esc stop") {
		t.Errorf("stopping: %q", s)
	}
	_, cmd = m.Update(runDoneMsg{})
	if cmd == nil || m.Render() != "" || len(m.Notes()) != 1 {
		t.Errorf("done leaves nothing on screen and keeps the notes: %q %v", m.Render(), m.Notes())
	}
	close(release)
	_ = cancelled
}

func TestCleanOutputAndRouteLabel(t *testing.T) {
	if got := CleanOutput("ok\x1b[2Jgone\r\nnext\tcol\x07\u009b"); got != "ok[2Jgone\nnext\tcol" {
		t.Errorf("%q", got)
	}
	if got := RouteLabel(engine.Route{Harness: "codex", Model: "sol", Effort: "high"}); got != "codex / sol · high" {
		t.Error(got)
	}
}

// A CLI can print faster than the frame is drawn. What it did may then be
// missing from the frame; AFK's own notes and the start of another attempt
// never are, and every note reaches the transcript.
func TestNotesSurviveACLIThatPrintsFast(t *testing.T) {
	m := NewRun(true, false, func(context.Context, func(RunEvent)) {})
	text := &session.Event{Kind: session.Text, Text: "w "}
	// The frame is behind: the buffer is full of the CLI's text.
	for i := 0; i < 2*cap(m.events); i++ {
		m.report(RunEvent{Event: text})
	}
	if len(m.events) != cap(m.events) {
		t.Fatalf("%d of %d waiting", len(m.events), cap(m.events))
	}
	sent := make(chan struct{})
	go func() {
		m.report(RunEvent{Note: "runs with your own settings only"})
		m.report(RunEvent{Label: "codex / sol", Reset: true})
		m.report(RunEvent{Note: "claude/opus failed (pool); trying codex / sol"})
		close(sent)
	}()
	// They wait for room rather than being dropped.
	select {
	case <-sent:
		t.Fatal("AFK's own news did not wait for the frame")
	case <-time.After(100 * time.Millisecond):
	}
	var got []RunEvent
	for len(got) < cap(m.events)+3 {
		select {
		case e := <-m.events:
			got = append(got, e)
		case <-time.After(5 * time.Second):
			t.Fatalf("%d events read; AFK's own were dropped", len(got))
		}
	}
	<-sent
	tail := got[len(got)-3:]
	if tail[0].Note == "" || !tail[1].Reset || tail[1].Label != "codex / sol" || tail[2].Note == "" {
		t.Errorf("the frame got %+v", tail)
	}
	if n := m.Notes(); len(n) != 2 || n[0] != "runs with your own settings only" {
		t.Errorf("notes for the transcript: %q", n)
	}
	// A turn being stopped is never held up for the frame: the note is
	// still kept for the transcript.
	for i := 0; i < cap(m.events); i++ {
		m.report(RunEvent{Event: text})
	}
	m.Cancel()
	done := make(chan struct{})
	go func() {
		m.report(RunEvent{Note: "stopped"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a note held up a turn that was being stopped")
	}
	if n := m.Notes(); len(n) != 3 || n[2] != "stopped" {
		t.Errorf("notes: %q", n)
	}
}

// The turn's work runs once, in the program. A caller whose program ended
// without starting it can tell, and it then never starts.
func TestAbandonedWorkNeverStarts(t *testing.T) {
	ran := 0
	m := NewRun(true, false, func(context.Context, func(RunEvent)) { ran++ })
	if !m.Abandon() || m.Abandon() {
		t.Fatal("the work of a program that never ran was not there to abandon, or was twice")
	}
	// The program's first command, should it run after all.
	for _, c := range m.Init()().(tea.BatchMsg) {
		if c != nil {
			go c()
		}
	}
	select {
	case _, open := <-m.events:
		if open {
			t.Error("an event from work that was abandoned")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the events were never closed")
	}
	if ran != 0 {
		t.Errorf("abandoned work ran %d times", ran)
	}
	// Work that started is not there to abandon.
	started := make(chan struct{})
	m = NewRun(true, false, func(context.Context, func(RunEvent)) { close(started) })
	for _, c := range m.Init()().(tea.BatchMsg) {
		if c != nil {
			go c()
		}
	}
	<-started
	if m.Abandon() {
		t.Error("work that had started was reported as never started")
	}
}

func TestLiveEscFollowsWorkWithoutDelayingIt(t *testing.T) {
	m := NewRun(true, true, nil)
	defer m.Cancel()
	m.started = time.Unix(1000, 0)
	elapsed := time.Duration(0)
	m.now = func() time.Time { return m.started.Add(elapsed) }
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	frame := func() string { return ansi.Strip(m.Render()) }
	if s := frame(); !strings.Contains(s, "Esc is waking") || !strings.Contains(s, "esc stop") {
		t.Fatal(s)
	}
	elapsed = 600 * time.Millisecond
	if s := frame(); !strings.Contains(s, "stretch") {
		t.Fatal(s)
	}
	elapsed = time.Second
	m.label = "claude / sonnet"
	first, _ := m.workingPose()
	elapsed += escStep
	second, _ := m.workingPose()
	if first.X == second.X || first.Legs == second.Legs || !strings.Contains(frame(), m.label) {
		t.Fatal(first, second, frame())
	}
	for _, size := range []tea.WindowSizeMsg{{Width: 60, Height: 24}, {Width: 80, Height: 10}} {
		m.Update(size)
		if strings.Contains(frame(), "\n") || !strings.Contains(frame(), "esc stop") {
			t.Fatal(frame())
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.motion = false
	if strings.Contains(frame(), "\n") {
		t.Fatal("motion disabled")
	}
	m.motion = true
	m.Update(key("esc"))
	if strings.Contains(frame(), "esc stop") || !strings.Contains(frame(), "Stopping") {
		t.Fatal(frame())
	}
	m.Update(runDoneMsg{})
	if frame() != "" {
		t.Fatal("animation kept finished work on screen")
	}
}

func TestRunStatusFitsLongRoute(t *testing.T) {
	m := NewRun(true, true, nil)
	defer m.Cancel()
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	m.label = "codex / gpt-6.1-sol · medium"
	m.started = time.Unix(1000, 0)
	m.now = func() time.Time { return m.started.Add(2 * time.Second) }
	s := ansi.Strip(m.Render())
	if !strings.Contains(s, "esc stop") || !strings.Contains(s, "2s") || ansi.StringWidth(s) > 39 {
		t.Fatal(s)
	}
}

func TestQuietClockAndShortProgress(t *testing.T) {
	m := NewRun(true, false, nil)
	defer m.Cancel()
	m.started = m.now()
	if _, cmd := m.Update(spinMsg{}); cmd == nil {
		t.Fatal("clock stopped")
	}
	m.Update(runEventMsg{RunEvent{Label: "codex / sol", Event: step("a", "tool", "detail", session.StepStarted)}, true})
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "Using tool") {
		t.Fatal(s)
	}
	m.Update(runEventMsg{RunEvent{Event: &session.Event{Kind: session.Text, Text: strings.Repeat("output\n", 60) + "end"}}, true})
	for _, width := range []int{20, 40, 80} {
		m.Update(teaSize(width, 4))
		s := ansi.Strip(m.Render())
		if strings.Count(s, "\n") >= 4 || !strings.Contains(s, "esc stop") || !strings.Contains(s, "end") {
			t.Fatal(s)
		}
		for _, row := range strings.Split(s, "\n") {
			if ansi.StringWidth(row) >= width {
				t.Fatal(row)
			}
		}
	}
	m.Update(runEventMsg{RunEvent{Reset: true, Label: "claude"}, true})
	if m.phase != "" || strings.Contains(m.Render(), "output") {
		t.Fatal(m.Render())
	}
}

func TestLiveAnswerWrapPreservesLastCell(t *testing.T) {
	m := NewRun(true, false, nil)
	defer m.Cancel()
	m.started = m.now()
	m.Update(teaSize(20, 10))
	m.Update(runEventMsg{RunEvent{Event: &session.Event{Kind: session.Text, Text: "1234567890123456789"}}, true})
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "  12345678901234567\n  89") {
		t.Fatal(s)
	}
}
