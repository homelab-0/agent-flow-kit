package core

import (
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func ran(h, model string) runrec.Record {
	return runrec.Record{Schema: runrec.Schema, Where: "here", Headless: true, Route: engine.Route{Harness: h, Model: model, TaskClass: "coding_standard"}}
}

func keyOf(h, model string) router.OutcomeKey {
	return router.OutcomeKeyFor(h, "", model, "coding_standard")
}

func intp(n int) *int    { return &n }
func boolp(b bool) *bool { return &b }

func TestSignalRaceKept(t *testing.T) {
	a, b := ran("claude", "opus"), ran("codex", "sol")
	a.Where, b.Where = "race", "race"
	a.Race = &runrec.Race{ID: "r-1", Side: "a", Kept: boolp(true)}
	b.Race = &runrec.Race{ID: "r-1", Side: "b", Kept: boolp(false)}
	unchosen := ran("claude", "opus")
	unchosen.Race = &runrec.Race{ID: "r-2", Side: "a"}
	got := Outcomes([]runrec.Record{a, b, unchosen})
	if st := got[keyOf("claude", "opus")]; st.Kept != 1 || st.NotKept != 0 {
		t.Errorf("kept side: %+v", st)
	}
	if st := got[keyOf("codex", "sol")]; st.Kept != 0 || st.NotKept != 1 {
		t.Errorf("other side: %+v", st)
	}
}

func TestSignalRaceCheck(t *testing.T) {
	a, b := ran("claude", "opus"), ran("claude", "opus")
	a.Race = &runrec.Race{Check: intp(0)}
	b.Race = &runrec.Race{Check: intp(1)}
	none := ran("claude", "opus")
	none.Race = &runrec.Race{} // no check, or it timed out
	st := Outcomes([]runrec.Record{a, b, none})[keyOf("claude", "opus")]
	if st.CheckPass != 1 || st.CheckFail != 1 {
		t.Errorf("checks: %+v", st)
	}
}

func TestSignalExitStatus(t *testing.T) {
	ok, bad, stopped, unknown := ran("grok", "g"), ran("grok", "g"), ran("grok", "g"), ran("grok", "g")
	bad.Exit, stopped.Exit, unknown.Exit = 2, 130, -1
	st := Outcomes([]runrec.Record{ok, bad, stopped, unknown})[keyOf("grok", "g")]
	if st.ExitOK != 1 || st.ExitFailed != 1 || st.Seen != 2 {
		t.Errorf("exit: %+v (a stopped run, and one with no exit status, say nothing)", st)
	}
}

func TestSignalCardPicks(t *testing.T) {
	took := ran("claude", "opus")
	took.Pick = runrec.PickAFK
	pinned := ran("claude", "opus")
	pinned.Pick, pinned.Route.Pinned = runrec.PickAFK, true
	other := ran("codex", "sol")
	other.Pick, other.PassedOver = runrec.PickYours, &runrec.RouteRef{Harness: "claude", Model: "opus"}
	effort := ran("claude", "opus") // the same CLI and model, another effort
	effort.Pick, effort.PassedOver = runrec.PickYours, &runrec.RouteRef{Harness: "claude", Model: "opus"}
	got := Outcomes([]runrec.Record{took, pinned, other, effort})
	if st := got[keyOf("claude", "opus")]; st.Taken != 1 || st.PassedOver != 1 {
		t.Errorf("AFK's pick: %+v (want taken 1, passed over 1)", st)
	}
	if st := got[keyOf("codex", "sol")]; st.Taken != 0 || st.PassedOver != 0 {
		t.Errorf("the row you picked: %+v", st)
	}
}

func TestSignalAskedAgain(t *testing.T) {
	at := func(r runrec.Record, start time.Time) runrec.Record {
		r.StartedAt, r.EndedAt = runrec.Stamp(start), runrec.Stamp(start.Add(time.Minute))
		r.PromptHash = runrec.HashPrompt("fix the flaky test")
		return r
	}
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	first := at(ran("claude", "opus"), t0)
	again := at(ran("codex", "sol"), t0.Add(time.Hour))
	sameRoute := at(ran("grok", "g"), t0)
	sameRoute2 := at(ran("grok", "g"), t0.Add(time.Hour))
	late := at(ran("claude", "fable"), t0)
	lateOther := at(ran("codex", "mini"), t0.Add(26*time.Hour))
	conv := at(ran("pi", "x"), t0)
	conv.Conversation = "r-c"
	conv2 := at(ran("pi", "y"), t0.Add(time.Minute*5))
	conv2.Conversation = "r-c"
	race := at(ran("claude", "haiku"), t0)
	race.Where = "race"
	race2 := at(ran("codex", "nano"), t0.Add(time.Hour))
	race2.Where = "race"
	// The hashes of the pairs must differ from each other's.
	sameRoute.PromptHash, sameRoute2.PromptHash = "sha256:a", "sha256:a"
	late.PromptHash, lateOther.PromptHash = "sha256:b", "sha256:b"
	conv.PromptHash, conv2.PromptHash = "sha256:c", "sha256:c"
	race.PromptHash, race2.PromptHash = "sha256:d", "sha256:d"
	recs := []runrec.Record{race2, conv2, lateOther, sameRoute2, again, race, conv, late, sameRoute, first} // newest first
	got := Outcomes(recs)
	if st := got[keyOf("claude", "opus")]; st.Asked != 1 || st.AskedAgain != 1 {
		t.Errorf("asked again on another route an hour later: %+v", st)
	}
	if st := got[keyOf("codex", "sol")]; st.Asked != 1 || st.AskedAgain != 0 {
		t.Errorf("the second ask: %+v", st)
	}
	for _, k := range []router.OutcomeKey{keyOf("grok", "g"), keyOf("claude", "fable"), keyOf("pi", "x"), keyOf("claude", "haiku")} {
		if st := got[k]; st.AskedAgain != 0 {
			t.Errorf("%v counted as asked again: %+v", k, st)
		}
	}
	if st := got[keyOf("claude", "haiku")]; st.Asked != 0 {
		t.Errorf("a race side counted as a run in AFK: %+v", st)
	}
}

func TestSignalsKeepTheNewestRuns(t *testing.T) {
	var recs []runrec.Record
	for i := 0; i < OutcomesPerRoute+5; i++ {
		r := ran("claude", "opus")
		r.Exit = 1
		r.Race = &runrec.Race{Check: intp(0), Kept: boolp(true)}
		recs = append(recs, r)
	}
	st := Outcomes(recs)[keyOf("claude", "opus")]
	if st.ExitFailed != OutcomesPerRoute || st.CheckPass != OutcomesPerRoute || st.Kept != OutcomesPerRoute {
		t.Errorf("kept more than the newest %d of a signal: %+v", OutcomesPerRoute, st)
	}
}

// Passing a route over is a signal about it, but not a run of it.
func TestPassedOverIsNotARunOfTheRoute(t *testing.T) {
	other := ran("codex", "sol")
	other.Pick, other.PassedOver = runrec.PickYours, &runrec.RouteRef{Harness: "claude", Model: "opus"}
	st := Outcomes([]runrec.Record{other, other})[keyOf("claude", "opus")]
	if st.PassedOver != 2 || st.Seen != 0 {
		t.Errorf("%+v", st)
	}
}

// A follow-up turn ("continue") sent again elsewhere is not the same task
// asked again, and a session you worked in yourself has no exit signal.
func TestFollowUpsAndInteractiveSessions(t *testing.T) {
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	a, b := ran("claude", "opus"), ran("codex", "sol")
	for i, r := range []*runrec.Record{&a, &b} {
		r.StartedAt, r.EndedAt = runrec.Stamp(t0.Add(time.Duration(i)*time.Hour)), runrec.Stamp(t0.Add(time.Duration(i)*time.Hour+time.Minute))
		r.PromptHash, r.Conversation, r.Turn = "sha256:x", "r-c"+string(rune('a'+i)), 2
	}
	if st := Outcomes([]runrec.Record{b, a})[keyOf("claude", "opus")]; st.Asked != 0 || st.AskedAgain != 0 {
		t.Errorf("a follow-up turn: %+v", st)
	}
	open := ran("grok", "g") // a session, or a record from before headless was kept
	open.Exit, open.Headless = 1, false
	if st := Outcomes([]runrec.Record{open})[keyOf("grok", "g")]; st.ExitFailed != 0 || st.Seen != 0 {
		t.Errorf("an interactive session's exit: %+v", st)
	}
}
