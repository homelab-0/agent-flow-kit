package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

func records(home string) []runrec.Record {
	return runrec.Load(runrec.DirFor(home, func(string) string { return filepath.Join(home, ".config") }), time.Time{})
}

// A follow-up stopped before the CLI printed its session line is a turn of
// the conversation, whose session AFK holds: its record is the last run,
// and /open on it opens the conversation.
func TestOpenAfterAStoppedFollowUp(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	conv := h.began(t, "claude")
	ran, conv, _, _ := h.send(t, "go on", engine.RouteFlags{}, conv)
	if ran == nil || ran.canOpen() != "" {
		t.Fatalf("an answered follow-up can't be opened: %q", ran.canOpen())
	}
	stubs.stop = func(string, []string) bool { return true }
	stubs.answer = func(string, []string) (string, int) { return "", 130 }
	ran, next, _, out := h.send(t, "and more", engine.RouteFlags{}, conv)
	if ran == nil || next == nil || next.session != stubClaudeSession {
		t.Fatalf("stopped follow-up: ran %v, conversation %+v\n%s", ran != nil, next, out)
	}
	if why := ran.canOpen(); why != "" || ran.rec.Session != stubClaudeSession {
		t.Errorf("/open after a stopped follow-up: %q (the conversation's session is %s, the record's is %q)", why, next.session, ran.rec.Session)
	}
	// A task that leaves the conversation for a CLI that names no
	// session has none of the old conversation's: here a model pinned
	// that only Codex serves.
	stubs.stop = nil
	stubs.answer = func(string, []string) (string, int) {
		return `{"type":"result","is_error":false,"result":"done"}` + "\n", 0
	}
	ran, _, _, out = h.send(t, "elsewhere", engine.RouteFlags{Model: "gpt-6.1-sol"}, next)
	if ran == nil || ran.route.Harness != "codex" || ran.rec.Session != "" {
		t.Errorf("a task that left the conversation has the record session %q\n%s", ran.rec.Session, out)
	}
}

// A failure the CLI reported itself can come with no words (Claude Code's
// error result with "errors" in place of "result", a failed Codex turn
// with only a code). It is still not a refused continue command.
func TestAFailureReportedWithNoTextIsNotARefusal(t *testing.T) {
	for name, line := range map[string]string{
		"claude": `{"type":"result","subtype":"error_during_execution","is_error":true}` + "\n",
		"codex":  `{"type":"turn.failed","error":{"code":"stream_disconnected"}}` + "\n",
	} {
		h, stubs, _ := hereWith(t, "")
		conv := h.began(t, name)
		stubs.answer = func(string, []string) (string, int) { return line, 1 }
		_, next, draft, out := h.send(t, "next", engine.RouteFlags{}, conv)
		if next != conv || draft != "next" || strings.Contains(out, "did not take the follow-up") {
			t.Errorf("%s reported a failure itself and the conversation was closed as a refused continue command:\n%s", name, out)
		}
	}
}

// A CLI whose continue command AFK has only read about, which exits
// cleanly having said nothing: it did not take the follow-up. The
// conversation is closed, nothing is recorded as a turn, and the prompt
// goes back in the input. One that answers is a turn like any other.
func TestAnUncheckedFollowUpThatSaysNothingIsNotATurn(t *testing.T) {
	for _, name := range []string{"claude", "codex"} {
		if core.ContinueChecked(name) {
			continue
		}
		h, stubs, home := hereWith(t, "")
		conv := h.began(t, name)
		for _, quiet := range []string{"", "\n", `{"type":"result","is_error":false,"result":""}` + "\n"} {
			stubs.answer = func(string, []string) (string, int) { return quiet, 0 }
			ran, next, draft, out := h.send(t, "next", engine.RouteFlags{}, conv)
			if ran != nil || next != nil || draft != "next" || !strings.Contains(out, name+" did not take the follow-up") || strings.Contains(out, "same conversation") {
				t.Errorf("%s printed %q and exited 0: ran %v, conversation %+v, draft %q\n%s", name, quiet, ran != nil, next, draft, out)
			}
		}
		// One record, and no run id left reserved for the others.
		dir := runrec.DirFor(home, func(string) string { return filepath.Join(home, ".config") })
		if left, _ := filepath.Glob(filepath.Join(dir, "*.json")); len(records(home)) != 1 || len(left) != 1 {
			t.Errorf("%s: %d records in %v, for one turn that ran", name, len(records(home)), left)
		}
		// An answer is a turn. From Claude Code it can come with nothing
		// else: no session line, no step, no text as it was written.
		answers := []string{said(name, "an answer")}
		if name == "claude" {
			answers = append(answers, `{"type":"result","is_error":false,"result":"an answer"}`+"\n")
		}
		for _, printed := range answers {
			stubs.answer = func(string, []string) (string, int) { return printed, 0 }
			if ran, next, draft, out := h.send(t, "next", engine.RouteFlags{}, conv); ran == nil || next == nil || next.turns != 2 || draft != "" || !strings.Contains(out, "an answer") {
				t.Errorf("%s answered the follow-up with %q: ran %v, conversation %+v\n%s", name, printed, ran != nil, next, out)
			}
		}
	}
}

// With session.follow off there are no conversations: a run that answered
// and one that was stopped are both on their own. The record still has the
// session the CLI named, which /open reopens.
func TestWithFollowOffARunIsOnItsOwn(t *testing.T) {
	h, stubs, home := hereWith(t, "[session]\nfollow = false\n")
	ran, next, _, out := h.send(t, "add a flag", engine.RouteFlags{Harness: "claude"}, nil)
	if ran == nil || next != nil || ran.rec.Session != stubClaudeSession || ran.canOpen() != "" {
		t.Fatalf("an answered run: ran %v, conversation %+v\n%s", ran != nil, next, out)
	}
	if strings.Contains(out, "starts fresh") || strings.Contains(out, "conversation") {
		t.Errorf("a note about conversations with session.follow off:\n%s", out)
	}
	stubs.stop = func(string, []string) bool { return true }
	stubs.answer = func(string, []string) (string, int) {
		return `{"type":"system","subtype":"init","session_id":"` + stubClaudeSession + `"}` + "\n", 130
	}
	_, next, _, out = h.send(t, "add a flag", engine.RouteFlags{Harness: "claude"}, nil)
	if next != nil || strings.Contains(out, "the conversation is kept") {
		t.Errorf("a stopped run kept a conversation: %+v\n%s", next, out)
	}
	recs := records(home)
	if len(recs) == 0 {
		t.Fatal("no records")
	}
	for _, rec := range recs {
		if rec.Conversation != "" || rec.Turn != 0 {
			t.Errorf("session.follow is off, and run %s was saved as turn %d of conversation %q", rec.ID, rec.Turn, rec.Conversation)
		}
	}
}

// A task the pin stops, in a conversation: /new would change nothing, so
// the note says what is pinned and how to lift it.
func TestAPinThatStopsAFollowUpIsNamed(t *testing.T) {
	h, _, _ := hereWith(t, "")
	conv := h.began(t, "claude")
	ran, next, draft, out := h.send(t, "next", engine.RouteFlags{Model: "no-such-model"}, conv)
	if ran != nil || next != conv || draft != "next" {
		t.Fatalf("ran %v, kept %v, draft %q\n%s", ran != nil, next == conv, draft, out)
	}
	flat := strings.Join(strings.Fields(out), " ")
	if strings.Contains(flat, "/new starts a fresh one") || !strings.Contains(flat, "the model no-such-model is pinned") || !strings.Contains(flat, "/clear lifts it") || !strings.Contains(flat, "still open") {
		t.Errorf("the note:\n%s", out)
	}
}

func TestPinned(t *testing.T) {
	for want, f := range map[string]engine.RouteFlags{
		"":               {Effort: "high", Task: "coding"},
		"grok":           {Harness: "grok"},
		"the model opus": {Model: "opus"},
		"grok / grok-5":  {Harness: "grok", Model: "grok-5"},
	} {
		if got := pinned(f); got != want {
			t.Errorf("%+v: %q, want %q", f, got, want)
		}
	}
}

// A record that could not be written leaves no gap in the conversation's
// records: the next one written takes its number, and a conversation whose
// first record was lost is named after the first one that exists.
func TestARecordThatCouldNotBeWrittenLeavesNoGap(t *testing.T) {
	h, _, home := hereWith(t, "")
	dir := runrec.DirFor(home, func(string) string { return filepath.Join(home, ".config") })
	lose := func(conv *conversation, flags engine.RouteFlags) (*ranHere, *conversation, string) {
		t.Helper()
		// The run's id is reserved as an empty file. A folder put in its
		// place, with something in it, is one the record can't replace.
		write, block := h.play, ""
		h.play = func(rm *tui.RunModel) error {
			err := write(rm)
			es, _ := os.ReadDir(dir)
			for _, e := range es {
				if fi, ferr := e.Info(); ferr == nil && fi.Mode().IsRegular() && fi.Size() == 0 && strings.HasSuffix(e.Name(), ".json") {
					block = filepath.Join(dir, e.Name())
				}
			}
			if block == "" {
				t.Fatalf("no reserved record in %s", dir)
			}
			if e := errors.Join(os.Remove(block), os.Mkdir(block, 0o755), os.WriteFile(filepath.Join(block, "x"), nil, 0o644)); e != nil {
				t.Fatal(e)
			}
			return err
		}
		defer func() { h.play = write; _ = os.RemoveAll(block) }()
		ran, next, _, out := h.send(t, "lost", flags, conv)
		return ran, next, out
	}
	// The second turn's record is lost.
	conv := h.began(t, "claude")
	_, conv, out := lose(conv, engine.RouteFlags{})
	if conv == nil || conv.turns != 2 || conv.saved != 1 || !strings.Contains(out, "run not saved") {
		t.Fatalf("a turn whose record was lost: %+v\n%s", conv, out)
	}
	ran, conv, _, out := h.send(t, "third", engine.RouteFlags{}, conv)
	if ran == nil || conv.turns != 3 || conv.saved != 2 || ran.rec.Turn != 2 || !strings.Contains(out, "turn 3") {
		t.Fatalf("the turn after: %+v, record turn %d\n%s", conv, ran.rec.Turn, out)
	}
	// The first turn's record is lost.
	h2, _, home2 := hereWith(t, "")
	h, dir = h2, runrec.DirFor(home2, func(string) string { return filepath.Join(home2, ".config") })
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, conv, out = lose(nil, engine.RouteFlags{Harness: "claude"})
	if conv == nil || conv.saved != 0 {
		t.Fatalf("a first turn whose record was lost: %+v\n%s", conv, out)
	}
	ran, conv, _, _ = h.send(t, "second", engine.RouteFlags{}, conv)
	if ran == nil || ran.rec.Turn != 1 || ran.rec.Conversation != ran.rec.ID || conv.first != ran.rec.ID || conv.turns != 2 {
		t.Fatalf("the turn after: record turn %d of %q (run %s), conversation %+v", ran.rec.Turn, ran.rec.Conversation, ran.rec.ID, conv)
	}
	ran, _, _, _ = h.send(t, "third", engine.RouteFlags{}, conv)
	var turns []int
	ids := map[string]bool{}
	for _, rec := range records(home2) {
		ids[rec.ID] = true
		if rec.Conversation == conv.first {
			turns = append(turns, rec.Turn)
		}
	}
	slices.Sort(turns)
	if !ids[conv.first] || !slices.Equal(turns, []int{1, 2}) || ran.rec.Turn != 2 {
		t.Errorf("conversation %s: a record with that id %v, turns %v", conv.first, ids[conv.first], turns)
	}
}

// The turn's program dies mid-turn, while the CLI is at work and printing
// fast. here.run comes back: the work is cancelled and waited for, and no
// note waits on a frame that is gone.
func TestAProgramKilledMidTurnDoesNotHang(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	var b strings.Builder
	b.WriteString(`{"type":"system","subtype":"init","session_id":"` + stubClaudeSession + `"}` + "\n")
	for i := 0; i < 3000; i++ {
		b.WriteString(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"w "}},"parent_tool_use_id":null}` + "\n")
	}
	// Each turn must get as far as a running CLI and kill its program
	// there: one that came back because nothing ran proves nothing.
	var killed atomic.Int32
	stubs.stop = func(string, []string) bool { stubs.prog.Kill(); killed.Add(1); return true }
	stubs.answer = func(string, []string) (string, int) { return b.String(), 1 }
	for i := 0; i < 5; i++ {
		hung := false
		printed(t, func() {
			done := make(chan struct{})
			go func() {
				defer close(done)
				h.run(tui.Decision{RunHere: true, Prompt: "add a flag", Flags: engine.RouteFlags{Harness: "claude"}}, nil)
			}()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				hung = true
			}
		})
		if hung {
			t.Fatal("here.run did not come back after its program was killed")
		}
		if n := int(killed.Load()); n != i+1 {
			t.Fatalf("turn %d: the program was killed %d times in all, want %d", i+1, n, i+1)
		}
	}
}

// The run file of a follow-up says the follow-up's own task: a security
// question in a coding conversation is read back, and rated, as a
// security run.
func TestAFollowUpsRunFileHasItsOwnTask(t *testing.T) {
	h, _, _ := hereWith(t, "")
	ran, conv, _, out := h.send(t, "add a flag", engine.RouteFlags{Harness: "claude", Task: "coding"}, nil)
	if ran == nil || conv == nil || ran.rec.Route.TaskClass == "" {
		t.Fatalf("no routed conversation:\n%s", out)
	}
	was := ran.rec.Route.TaskClass
	ran, next, _, out := h.send(t, "is this safe", engine.RouteFlags{Task: "security"}, conv)
	if ran == nil || next == nil || next.turns != 2 {
		t.Fatalf("follow-up: %+v\n%s", next, out)
	}
	b, err := os.ReadFile(filepath.Join(ran.dir, ran.rec.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec runrec.Record
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	if r := rec.Route; r.TaskClass != "security" || r.Stage != "review-security" || r.TaskClass == was || rec.Turn != 2 {
		t.Errorf("the run file of the security follow-up says stage %q, risk %q, class %q (turn %d)\n%s", r.Stage, r.Risk, r.TaskClass, rec.Turn, b)
	}
}
