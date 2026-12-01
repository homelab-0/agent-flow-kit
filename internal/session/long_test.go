package session

import (
	"fmt"
	"strings"
	"testing"
)

// A long turn: 10,000 tool calls, each a start and an end, as both CLIs
// print them. Every step is kept or counted, once, and the steps a watcher
// shows as the latest are the latest.
func TestALongTurnCountsEachStepOnce(t *testing.T) {
	const n = 10000
	for _, format := range []string{"claude-events", "codex-items"} {
		d, l := NewDecoder(format), &Log{}
		for i := 0; i < n; i++ {
			var lines []string
			if format == "claude-events" {
				lines = []string{
					fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t%d","name":"Edit","input":{"file_path":"f%d.go"}}]}}`, i, i),
					fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t%d"}]}}`, i),
				}
			} else {
				lines = []string{
					fmt.Sprintf(`{"type":"item.started","item":{"id":"i%d","type":"command_execution","command":"ls %d"}}`, i, i),
					fmt.Sprintf(`{"type":"item.completed","item":{"id":"i%d","type":"command_execution","command":"ls %d","exit_code":0}}`, i, i),
				}
			}
			for _, ln := range lines {
				for _, ev := range d.Line([]byte(ln)) {
					l.Add(ev)
				}
			}
		}
		if got := len(l.Steps) + l.More; got != n || len(l.Steps) != maxLogSteps {
			t.Errorf("%s: %d steps kept + %d more = %d, for a turn of %d steps", format, len(l.Steps), l.More, got, n)
		}
		for i, s := range l.Steps {
			want := i
			if i >= logHead {
				want = n - maxLogSteps + i
			}
			detail := fmt.Sprintf("ls %d", want)
			if format == "claude-events" {
				detail = fmt.Sprintf("f%d.go", want)
			}
			if s.Detail != detail {
				t.Fatalf("%s: step %d of the log is %q; it should be the turn's step %d", format, i, s.Detail, want)
			}
			if s.Status != StepDone {
				t.Fatalf("%s: step %d is %s", format, i, s.Status)
			}
		}
		if len(d.open) != 0 || len(l.at) > maxLogSteps {
			t.Errorf("%s: %d calls still open, %d places kept", format, len(d.open), len(l.at))
		}
	}
}

// A call that is still running when it leaves the log was counted when it
// left: its end, and the file change it then reports, are not other steps.
func TestTheEndOfACallNoLongerListedIsNotAnotherStep(t *testing.T) {
	l := &Log{}
	add := func(kind Kind, id, name, op, status string) {
		l.Add(Event{Kind: kind, Step: &Step{ID: id, Name: name, Detail: id + ".go", Op: op, Status: status}})
	}
	for i := 0; i < logHead; i++ {
		add(Tool, fmt.Sprint("h", i), "Read", "", StepDone)
	}
	add(Tool, "slow", "Edit", "edit", StepStarted)
	for i := 0; i < maxLogSteps; i++ {
		add(Tool, fmt.Sprint("x", i), "Read", "", StepDone)
	}
	total := logHead + 1 + maxLogSteps
	if len(l.Steps)+l.More != total {
		t.Fatalf("%d kept + %d more, of %d", len(l.Steps), l.More, total)
	}
	add(Tool, "slow", "Edit", "edit", StepDone)
	add(File, "slow", "Edit", "edit", StepDone)
	if len(l.Steps)+l.More != total {
		t.Errorf("the end of a call left out was counted again: %d kept + %d more, of %d", len(l.Steps), l.More, total)
	}
	if last := l.Steps[len(l.Steps)-1]; last.ID != fmt.Sprint("x", maxLogSteps-1) {
		t.Errorf("the last step is %+v", last)
	}
	if _, ok := l.at["t\x00slow"]; ok {
		t.Error("the place of a call that ended is still kept")
	}
	// A call still listed takes its end as before.
	add(Tool, "late", "Bash", "", StepStarted)
	add(Tool, "late", "Bash", "", StepFailed)
	if last := l.Steps[len(l.Steps)-1]; last.ID != "late" || last.Status != StepFailed || len(l.Steps)+l.More != total+1 {
		t.Errorf("last %+v, %d kept + %d more", last, len(l.Steps), l.More)
	}
	// And a file change a listed call reports is the call, not a step.
	add(Tool, "w", "Write", "write", StepStarted)
	add(Tool, "w", "Write", "write", StepDone)
	add(File, "w", "Write", "write", StepDone)
	if len(l.Steps)+l.More != total+2 {
		t.Errorf("%d kept + %d more, of %d", len(l.Steps), l.More, total+2)
	}
}

// Claude Code writes its own notice (a limit, a sign-in problem) as a whole
// assistant message with nothing before it. That is not the answer.
func TestClaudesOwnNoticeIsNotTheAnswer(t *testing.T) {
	limit := []string{
		`{"type":"system","subtype":"init","session_id":"abcd-1234"}`,
		`{"type":"assistant","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"You've hit your limit · resets 3pm"}]},"parent_tool_use_id":null,"session_id":"abcd-1234","error":"rate_limit"}`,
		`{"type":"result","subtype":"success","is_error":true,"result":"You've hit your limit · resets 3pm","session_id":"abcd-1234"}`,
	}
	for _, drop := range []string{"", `,"error":"rate_limit"`, `"model":"<synthetic>",`} {
		d, l := NewDecoder("claude-events"), &Log{}
		for _, ln := range limit {
			for _, ev := range d.Line([]byte(strings.Replace(ln, drop, "", 1))) {
				l.Add(ev)
			}
		}
		if l.Text() != "" || l.Failed != "You've hit your limit · resets 3pm" || l.Session != "abcd-1234" {
			t.Errorf("without %q: text %q, failed %q, session %q", drop, l.Text(), l.Failed, l.Session)
		}
	}
	// A whole message from the model, with no pieces before it, is the
	// answer for a watcher, and not for a reader that takes pieces only.
	whole := `{"type":"assistant","message":{"model":"claude-sonnet-5","content":[{"type":"text","text":"whole"}]}}`
	if evs := NewDecoder("claude-events").Line([]byte(whole)); len(evs) != 1 || evs[0].Text != "whole" {
		t.Errorf("a watcher: %+v", evs)
	}
	d := NewDecoder("claude-events").PiecesOnly()
	if evs := d.Line([]byte(whole)); len(evs) != 0 {
		t.Errorf("pieces only: %+v", evs)
	}
	// And its first piece then starts the answer, with no gap before it.
	d.Line([]byte(`{"type":"stream_event","event":{"type":"message_start"}}`))
	if evs := d.Line([]byte(`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"a"}}}`)); len(evs) != 1 || evs[0].Text != "a" {
		t.Errorf("pieces only, first piece: %+v", evs)
	}
	// Codex writes each message whole; that is its answer either way.
	if evs := NewDecoder("codex-items").PiecesOnly().Line([]byte(`{"type":"item.completed","item":{"id":"i","type":"agent_message","text":"one"}}`)); len(evs) != 1 || evs[0].Text != "one" {
		t.Errorf("codex: %+v", evs)
	}
}

// A command, a path or a tool's name comes from the model. Nothing in a
// step may move the cursor or change the direction text is drawn in.
func TestAStepKeepsNoControlOrDirectionCharacters(t *testing.T) {
	// Written out here, not taken from the decoder's own list: a
	// character dropped from that list must fail this.
	bad := "\x1b\x00\n\r\u009b" + "\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069"
	for format, lines := range map[string][]string{
		"claude-events": {
			`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Ba\u001b]0;x\u0007sh\u202e","input":{"command":"cat notes\u202egpj.sh \u2066x\u2069 \u200f\u061c"}}]}}`,
		},
		"codex-items": {
			`{"type":"item.completed","item":{"id":"i1","type":"command_execution","command":"cat notes\u202egpj.sh \u2066x\u2069","exit_code":0}}`,
			`{"type":"item.completed","item":{"id":"i2","type":"mcp_tool_call","server":"s\u202e","tool":"t\u2067\u001b[2J"}}`,
			`{"type":"item.completed","item":{"id":"i3","type":"web_search","query":"q\u202d"}}`,
			`{"type":"item.completed","item":{"id":"i4","type":"file_change","changes":[{"path":"a\u202eb","kind":"add"}]}}`,
		},
	} {
		d, n := NewDecoder(format), 0
		for _, ln := range lines {
			for _, ev := range d.Line([]byte(ln)) {
				n++
				if ev.Step == nil || strings.ContainsAny(ev.Step.Name+ev.Step.Detail, bad) {
					t.Errorf("%s: %+q", format, ev.Step)
				}
			}
		}
		if n != len(lines) {
			t.Errorf("%s: %d events from %d lines", format, n, len(lines))
		}
	}
}

// Nothing a CLI prints may make the decoder panic or report a bad id.
func TestDecoderTakesOddInput(t *testing.T) {
	long := strings.Repeat("x", 1<<20)
	for _, f := range []string{"claude-events", "codex-items"} {
		d, l := NewDecoder(f), &Log{}
		for _, ln := range []string{
			"", "\r", "{", `{"type":"assistant"`, `null`, `"x"`, `{"type":"assistant","message":null}`,
			`{"type":"assistant","message":{"content":[null,{"type":"tool_use"},{"type":"tool_use","name":"X","input":null},{"type":"tool_use","name":"X","input":{"command":7}}]}}`,
			`{"type":"user","message":{"content":[null,{"type":"tool_result"},{"type":"tool_result","tool_use_id":"nope"}]}}`,
			`{"type":"stream_event","event":null}`, `{"type":"result"}`, `{"type":"result","usage":null,"is_error":true}`,
			`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Bash","input":{"command":"` + long + `"}}]}}`,
			`{"type":"item.completed","item":null}`, `{"type":"item.completed","item":{"type":"file_change","changes":[null,{"path":""},{"path":"a\u0000b\n","kind":"zap"}]}}`,
			`{"type":"item.completed","item":{"type":"mcp_tool_call"}}`, `{"type":"thread.started","thread_id":7}`,
			`{"type":"turn.completed"}`, `{"type":"turn.failed"}`, `{"type":"error"}`,
			`{"type":"system","subtype":"init","session_id":"-rf"}`,
			`{"type":"thread.started","thread_id":"../x"}`,
		} {
			for _, ev := range d.Line([]byte(ln)) {
				l.Add(ev)
				if ev.Step != nil && (len(ev.Step.Detail) > detailMax+3 || strings.ContainsAny(ev.Step.Detail, "\x00\n\r\x1b")) {
					t.Errorf("%s: detail %.40q", f, ev.Step.Detail)
				}
			}
		}
		if l.Session != "" {
			t.Errorf("%s: session %q", f, l.Session)
		}
	}
}
