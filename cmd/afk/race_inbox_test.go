package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/tui"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

func pendingDesk(t *testing.T, r *raceRig) *raceDesk {
	t.Helper()
	pairs, err := pendingRaces(r.rc.runs, r.rc.root)
	if err != nil || len(pairs) != 1 {
		t.Fatal(pairs, err)
	}
	return &raceDesk{pairs: pairs, runs: r.rc.runs, root: r.rc.root, theme: tui.NewTheme(true), width: 85, height: 21}
}

func TestRaceInbox(t *testing.T) {
	r := blindRig(t)
	for _, args := range [][]string{{"inbox", "--keep", "a"}, {"compare"}, {"compare", "id", "--json", "--diff"}, {"inbox", "--json", "prompt"}} {
		if code, _ := blindReview(t, args...); code != 2 {
			t.Fatal(args)
		}
	}
	check := func(n int) {
		t.Helper()
		code, out := blindReview(t, "inbox", "--json")
		noIdentity(t, out)
		var receipt struct {
			Schema string
			Races  []blindBallot
		}
		if err := json.Unmarshal([]byte(out), &receipt); code != 0 || err != nil || receipt.Schema != "afk-race-inbox/1" || receipt.Races == nil || len(receipt.Races) != n {
			t.Fatal(code, out, err)
		}
	}
	check(0)
	// Neither a standalone adaptive candidate nor a standard race is a pending blind ballot.
	r.race(t, adaptiveOpts(t, "true"), "")
	r.race(t, raceOpts{Prompt: "normal race"}, "")
	check(0)
	code, out, errs := r.race(t, raceOpts{Prompt: "private prompt", Blind: true}, "")
	if code != 0 {
		t.Fatal(code, out, errs)
	}
	id := raceID(t, out)
	check(1)
	if c, s := blindReview(t, "inbox"); c != 0 || !strings.Contains(s, id) || strings.Contains(s, "private prompt") {
		t.Fatal(c, s)
	} else {
		noIdentity(t, s)
	}
	if c, s := blindReview(t, "compare", id, "--json"); c != 0 || !strings.Contains(s, "afk-race-compare/1") {
		t.Fatal(c, s)
	} else {
		noIdentity(t, s)
		var got struct{ Paths worktree.Overlap }
		if err := json.Unmarshal([]byte(s), &got); err != nil || got.Paths != (worktree.Overlap{OnlyA: 1, OnlyB: 1}) {
			t.Fatal(s, err)
		}
	}
	if c, s := blindReview(t, "compare", id, "--diff"); c != 0 || !strings.Contains(s, "-secret.txt") {
		t.Fatal(c, s)
	}
	if c, s := blindReview(t, "keep", id, "none"); c != 0 {
		t.Fatal(c, s)
	}
	check(0)
	if c, _ := blindReview(t, "compare", id); c == 0 {
		t.Fatal("reopened settled race")
	}
}

func deskKey(m *raceDesk, k rune) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: k, Text: string(k)})
	return cmd
}

func writeDeskFrame(t *testing.T, m *raceDesk) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "frame")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := &deskScreen{File: f, desk: m}
	if _, err = out.Write([]byte(m.render())); err != nil {
		t.Fatal(err)
	}
}

func TestDeskCancelsReadOnlyWork(t *testing.T) {
	for _, key := range []tea.KeyPressMsg{{Code: 'q', Text: "q"}, {Code: tea.KeyEscape}, {Code: 'c', Mod: tea.ModCtrl}} {
		// A real operation keeps its cleanup and late result on the
		// normal command path, even after the user asks to quit.
		r := blindRig(t)
		r.race(t, raceOpts{Prompt: "fix parser", Blind: true}, "")
		m := pendingDesk(t, r)
		read := deskKey(m, 'd')
		m.Update(key)
		if !m.quitting {
			t.Fatal("inspection ignored quit", key)
		}
		result := read().(deskResult)
		if result.err == nil {
			t.Fatal("read was not canceled")
		}
		if _, quit := m.Update(result); quit == nil || m.result.err != nil {
			t.Fatal("late result shown")
		}
	}
}

func TestDeskInspectAndConfirm(t *testing.T) {
	r := blindRig(t)
	o := adaptiveOpts(t, "test -f codex-secret.txt", "--json", "--harness", "claude", "--harness", "codex", "--allow-second")
	if c, out, errs := r.race(t, o, ""); c != 0 {
		t.Fatal(c, out, errs)
	}
	m := pendingDesk(t, r)
	noIdentity(t, ansi.Strip(m.render()))
	rs := m.pairs[0]
	for _, k := range "cabd" {
		cmd := deskKey(m, k)
		if cmd == nil || deskKey(m, '1') != nil || m.choice != "" {
			t.Fatal("accepted input during read")
		}
		m.Update(cmd())
		view := ansi.Strip(m.render())
		if m.result.err != nil || !strings.Contains(view, "keep A") {
			t.Fatal(view)
		}
		if k == 'c' {
			noIdentity(t, view)
			if !strings.Contains(view, "A only 1") {
				t.Fatal(view)
			}
		} else if !strings.Contains(view, "secret.txt") {
			t.Fatal(view)
		}
	}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	deskKey(m, '1')
	m.render()
	if _, cmd := m.Update(enter); cmd != nil {
		t.Fatal("confirmed before the frame reached the terminal")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	deskKey(m, '0')
	writeDeskFrame(t, m)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.choice != "" {
		t.Fatal("Escape did not cancel")
	}
	var key rune
	for i, s := range rs.Sides {
		if s.verdict == "improved" {
			key = '1' + rune(i)
		}
	}
	deskKey(m, key)
	if s := m.render(); !strings.Contains(s, "confirm and reveal") || !strings.Contains(s, "Checkout") {
		t.Fatal(s)
	}
	if _, cmd := m.Update(enter); cmd != nil {
		t.Fatal("reused a previous confirmation")
	}
	writeDeskFrame(t, m)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	// No intervening render. The new frame is identical to the old one.
	if redraw := deskKey(m, key); redraw == nil || redraw() != tea.ClearScreen() {
		t.Fatal("reselecting the same side must force a fresh frame")
	}
	m.render()
	if _, cmd := m.Update(enter); cmd != nil {
		t.Fatal("reselection reused the canceled frame")
	}
	writeDeskFrame(t, m)
	if _, err := os.Stat(filepath.Join(r.repo, "codex-secret.txt")); !os.IsNotExist(err) {
		t.Fatal("early apply")
	}
	_, cmd := m.Update(enter)
	if cmd == nil {
		t.Fatal("no decision")
	}
	if quit := deskKey(m, 'q'); quit != nil || m.quitting {
		t.Fatal("quit interrupted settlement")
	}
	m.Update(cmd())
	if s := m.render(); !m.result.settled || !strings.Contains(s, "codex") || !strings.Contains(s, "claude") {
		t.Fatal(s)
	}
	if _, err := os.Stat(filepath.Join(r.repo, "codex-secret.txt")); err != nil {
		t.Fatal(err)
	}
	m.Update(enter)
	if len(m.pairs) != 0 {
		t.Fatal(m.render())
	}
}

func TestInboxSkipsDiscardedCandidates(t *testing.T) {
	r := blindRig(t)
	r.race(t, raceOpts{Prompt: "fix the parser", Blind: true}, "")
	m := pendingDesk(t, r)
	rs := m.pairs[0]
	if err := worktree.Discard(t.Context(), m.root, *rs.Sides[1].tree); err != nil {
		t.Fatal(err)
	}
	if code, out := blindReview(t, "compare", rs.ID, "--diff"); code == 0 || !strings.Contains(out, "no longer matches") {
		t.Fatal(code, out)
	}
	deskKey(m, 'r')
	if len(m.pairs) != 0 {
		t.Fatal("discarded candidate remained in inbox")
	}
	if _, err := os.Stat(rs.Sides[0].rec.Dir); err != nil {
		t.Fatal("sibling was removed", err)
	}
}

func TestDeskBlocksDrift(t *testing.T) {
	r := blindRig(t)
	r.race(t, raceOpts{Prompt: "fix this bug", Blind: true}, "")
	m := pendingDesk(t, r)
	deskKey(m, '1')
	writeDeskFrame(t, m)
	rs := m.pairs[0]
	writeIn(t, rs.Sides[1].rec.Dir, "other", "drift")
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(cmd())
	if m.result.err == nil || m.result.settled {
		t.Fatal(m.render())
	}
	if c, out := blindReview(t, "compare", rs.ID, "--json"); c == 0 || strings.Contains(out, "afk-race-compare") {
		t.Fatal(c, out)
	}
	if _, err := os.Stat(filepath.Join(r.repo, rs.Sides[0].Route.Harness+"-secret.txt")); !os.IsNotExist(err) {
		t.Fatal("applied despite drift")
	}
	if err := os.Remove(filepath.Join(m.runs, rs.Sides[1].Run+".json")); err != nil {
		t.Fatal(err)
	}
	deskKey(m, 'r')
	if len(m.pairs) != 0 {
		t.Fatal("incomplete pair")
	}
}

func TestDeskIdenticalAndNoPatch(t *testing.T) {
	r := newRaceRig(t)
	r.edit = func(name, dir string) { writeIn(t, dir, "result", "same\n") }
	r.race(t, raceOpts{Prompt: "fix parser", Blind: true}, "")
	m := pendingDesk(t, r)
	m.Update(deskKey(m, 'd')())
	if s := m.render(); !strings.Contains(s, "identical Git trees") {
		t.Fatal(s)
	}
	r.edit = nil
	r.race(t, raceOpts{Prompt: "empty", Blind: true}, "")
	deskKey(m, 'r')
	if len(m.pairs) != 2 {
		t.Fatal(m.pairs)
	}
	old := m.pairs[m.index]
	deskKey(m, 'l')
	if m.pairs[m.index] == old {
		t.Fatal("failed to move")
	}
	if m.pairs[m.index].Sides[0].Branch != "" {
		deskKey(m, 'h')
	}
	deskKey(m, '1')
	if m.choice != "" {
		t.Fatal("allowed empty patch")
	}
	deskKey(m, '0')
	writeDeskFrame(t, m)
	m.Update(tea.WindowSizeMsg{Width: 32, Height: 8})
	m.render()
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd != nil {
		t.Fatal("confirmed clipped decision")
	}
}
