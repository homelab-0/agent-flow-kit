package session

import (
	"strings"
	"testing"
)

func feed(format string, lines ...string) ([]Event, *Log) {
	d, l := NewDecoder(format), &Log{}
	var evs []Event
	for _, ln := range lines {
		for _, ev := range d.Line([]byte(ln)) {
			evs = append(evs, ev)
			l.Add(ev)
		}
	}
	return evs, l
}

// One Codex patch can change two files whose paths read the same once the
// spaces in them are collapsed for showing. They are two steps.
func TestTwoPathsThatReadTheSameAreTwoSteps(t *testing.T) {
	_, l := feed("codex-items",
		`{"type":"item.completed","item":{"id":"p1","type":"file_change","status":"completed","changes":[{"path":"report draft.go","kind":"update"},{"path":"report  draft.go","kind":"add"},{"path":"report draft.go","kind":"update"}]}}`)
	if len(l.Steps) != 2 {
		t.Fatalf("%d steps for two files: %v", len(l.Steps), lines(l))
	}
	if l.Steps[0].Op != "edit" || l.Steps[1].Op != "add" || l.Steps[0].Detail != l.Steps[1].Detail {
		t.Errorf("steps %+v", l.Steps)
	}
}

// Claude Code's error result can carry a list of errors in place of its
// result text. The failure keeps what they say, and a failure that says
// nothing at all is still one the CLI reported.
func TestAnErrorResultSaysItsErrors(t *testing.T) {
	for name, tc := range map[string]struct{ format, line, said string }{
		"a list of strings":  {"claude-events", `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["resume failed","and more"]}`, "resume failed; and more"},
		"a list of objects":  {"claude-events", `{"type":"result","is_error":true,"errors":[{"message":"no such session"}]}`, "no such session"},
		"its result text":    {"claude-events", `{"type":"result","is_error":true,"result":"limit reached","errors":["x"]}`, "limit reached"},
		"nothing said":       {"claude-events", `{"type":"result","is_error":true}`, ""},
		"codex with no text": {"codex-items", `{"type":"turn.failed","error":{"code":"stream_disconnected"}}`, ""},
	} {
		evs, l := feed(tc.format, tc.line)
		if len(evs) == 0 || evs[len(evs)-1].Kind != Failed || evs[len(evs)-1].Text != tc.said {
			t.Errorf("%s: events %+v, want a failure saying %q", name, evs, tc.said)
		}
		if !l.Errored || l.Failed != tc.said {
			t.Errorf("%s: the log has errored %v, failed %q", name, l.Errored, l.Failed)
		}
	}
	if _, l := feed("claude-events", `{"type":"result","result":"done"}`); l.Errored {
		t.Error("a turn that finished reads as one that failed")
	}
}

// A field that arrives as another JSON type than the decoder expects loses
// only itself: the line's text, session and usage are still read.
func TestALineWithAFieldOfAnotherTypeIsStillRead(t *testing.T) {
	evs, l := feed("claude-events",
		`{"type":"system","subtype":"init","session_id":"3f6c1a52-9d0e-4b7a-8c11-5e2f7a9b0c44","result":{"x":1}}`,
		`{"type":"stream_event","message":"x","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"hello"}}}`,
		`{"type":"result","is_error":true,"error":{"type":"overloaded_error"},"result":["x"],"usage":{"input_tokens":3,"output_tokens":4}}`)
	if l.Session == "" || l.Text() != "hello" || !l.Errored {
		t.Errorf("session %q, text %q, errored %v", l.Session, l.Text(), l.Errored)
	}
	used := false
	for _, ev := range evs {
		used = used || (ev.Kind == Used && ev.Usage.Input == 3 && ev.Usage.Output == 4)
	}
	if !used {
		t.Errorf("no usage in %+v", evs)
	}
	_, l = feed("codex-items",
		`{"type":"item.completed","item":{"id":7,"type":"agent_message","text":"hello","command":["a"]}}`,
		`{"type":"turn.completed","error":"x","usage":{"input_tokens":3,"output_tokens":4}}`)
	if l.Text() != "hello" {
		t.Errorf("codex text %q", l.Text())
	}
	// What is not an event at all is still nothing.
	for _, junk := range []string{`[1,2]`, `"text"`, `7`, `{"type":`, ``} {
		if evs, _ := feed("claude-events", junk); len(evs) != 0 {
			t.Errorf("%q read as %+v", junk, evs)
		}
	}
}

// A message Claude Code wrote itself carries an error field, whatever its
// type, and is not the answer.
func TestAMessageWithAnErrorOfAnyTypeIsNotTheAnswer(t *testing.T) {
	for _, e := range []string{`"rate_limit"`, `{"type":"rate_limit"}`, `true`} {
		_, l := feed("claude-events", `{"type":"assistant","error":`+e+`,"message":{"content":[{"type":"text","text":"You've hit your limit"}]}}`)
		if l.Text() != "" {
			t.Errorf("error %s: the notice was read as the answer %q", e, l.Text())
		}
	}
	for _, e := range []string{`null`, `""`, `false`} {
		_, l := feed("claude-events", `{"type":"assistant","error":`+e+`,"message":{"content":[{"type":"text","text":"the answer"}]}}`)
		if l.Text() != "the answer" {
			t.Errorf("error %s: the answer was dropped (%q)", e, l.Text())
		}
	}
}

// Claude Code documents a subagent's text as whole assistant messages. A
// piece of text marked as a subagent's is no part of the turn's answer
// either, should a version send one.
func TestASubagentsPieceOfTextIsNotTheTurns(t *testing.T) {
	_, l := feed("claude-events",
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"mine. "}},"parent_tool_use_id":null}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"subagent words"}},"parent_tool_use_id":"toolu_03"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"more subagent words"}]},"parent_tool_use_id":"toolu_03"}`)
	if got := l.Text(); got != "mine. " || strings.Contains(got, "subagent") {
		t.Errorf("text %q", got)
	}
}

func TestWords(t *testing.T) {
	for in, want := range map[string]string{
		`"one"`: "one", `["a"," b ",""]`: "a|b", `[{"message":"m"},{"code":1},3]`: "m", `{"message":"m"}`: "", `null`: "", ``: "", `" "`: "",
	} {
		if got := strings.Join(Words([]byte(in)), "|"); got != want {
			t.Errorf("Words(%s) = %q, want %q", in, got, want)
		}
	}
}
