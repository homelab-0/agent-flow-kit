package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Lines shaped as Claude Code 2.1.334 printed them on a real run (cut to
// the fields that matter): an assistant message with its usage, a
// subagent's message, a compaction, and the result with modelUsage.
const claudeContextRun = `{"type":"system","subtype":"init","session_id":"ba0f59b3-7302-4603-8e23-ec623666db92","model":"claude-sonnet-5-5"}
{"type":"system","subtype":"compact_boundary","session_id":"ba0f59b3-7302-4603-8e23-ec623666db92","compact_metadata":{"trigger":"auto","pre_tokens":45579,"post_tokens":14339}}
{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-5-5","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":2,"cache_creation_input_tokens":24829,"cache_read_input_tokens":20725,"output_tokens":4}},"parent_tool_use_id":null,"session_id":"ba0f59b3-7302-4603-8e23-ec623666db92"}
{"type":"assistant","message":{"id":"s1","model":"claude-haiku-5-5","content":[{"type":"text","text":"sub"}],"usage":{"input_tokens":900000,"output_tokens":1}},"parent_tool_use_id":"toolu_1","session_id":"ba0f59b3-7302-4603-8e23-ec623666db92"}
{"type":"assistant","message":{"id":"x","model":"<synthetic>","content":[{"type":"text","text":"limit"}],"usage":{"input_tokens":0,"output_tokens":0}},"session_id":"ba0f59b3-7302-4603-8e23-ec623666db92"}
{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"ba0f59b3-7302-4603-8e23-ec623666db92","usage":{"input_tokens":2,"cache_creation_input_tokens":24829,"cache_read_input_tokens":20725,"output_tokens":4},"modelUsage":{"claude-haiku-5-5":{"contextWindow":200000},"claude-sonnet-5-5":{"contextWindow":1000000}}}`

func TestClaudeContext(t *testing.T) {
	d := NewDecoder("claude-events")
	var log Log
	var kinds []Kind
	for _, l := range strings.Split(claudeContextRun, "\n") {
		for _, ev := range d.Line([]byte(l)) {
			log.Add(ev)
			kinds = append(kinds, ev.Kind)
		}
	}
	want := Context{Used: 2 + 24829 + 20725 + 4, Window: 1000000, Source: SourceClaudeStream}
	if got := d.Context(); got == nil || *got != want {
		t.Fatalf("decoder context %+v, want %+v (a subagent's message is not the session's)", got, want)
	}
	if log.Context == nil || *log.Context != want {
		t.Fatalf("log context %+v, want %+v", log.Context, want)
	}
	if d.Compactions() != 1 || log.Compactions != 1 {
		t.Errorf("compactions %d / %d, want 1", d.Compactions(), log.Compactions)
	}
	if p, ok := log.Context.Percent(); !ok || p != 5 {
		t.Errorf("percent %d %v, want 5", p, ok)
	}
	if !strings.Contains(strings.Join(kindsText(kinds), " "), "compacted") {
		t.Errorf("no compacted event: %v", kinds)
	}
}

// A result with several models and none matching the session's own
// messages gives no window: AFK doesn't pick one.
func TestClaudeContextWindowUnclear(t *testing.T) {
	d := NewDecoder("claude-events")
	d.Line([]byte(`{"type":"assistant","message":{"id":"m1","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":10,"output_tokens":5}}}`))
	d.Line([]byte(`{"type":"result","subtype":"success","result":"ok","modelUsage":{"a":{"contextWindow":200000},"b":{"contextWindow":1000000}}}`))
	if c := d.Context(); c == nil || c.Used != 15 || c.Window != 0 {
		t.Fatalf("context %+v, want 15 used and no window", c)
	}
	if _, ok := d.Context().Percent(); ok {
		t.Error("a percent with no window")
	}
	var none *Context
	if _, ok := none.Percent(); ok {
		t.Error("a percent with no context")
	}
}

func kindsText(ks []Kind) []string {
	var out []string
	for _, k := range ks {
		out = append(out, string(k))
	}
	return out
}

// Lines shaped as Codex 0.173.0 wrote them in its session file: usage
// lines, a compaction, and lines of messages AFK skips.
const codexRollout = `{"timestamp":"t","type":"session_meta","payload":{"id":"01a23862-d1e6-7763-ac79-7710bcf76b15"}}
{"timestamp":"t","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"secret prompt with \"token_count\" in it"}]}}
{"timestamp":"t","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":21132,"output_tokens":5},"last_token_usage":{"input_tokens":21132,"cached_input_tokens":8576,"output_tokens":5},"model_context_window":475000}}}
{"timestamp":"t","type":"compacted","payload":{"message":"","replacement_history":[]}}
{"timestamp":"t","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":42303,"output_tokens":11},"last_token_usage":{"input_tokens":21171,"cached_input_tokens":21120,"output_tokens":6},"model_context_window":475000}}}
{"timestamp":"t","type":"event_msg","payload":{"type":"token_count","info":null}}
`

func TestCodexContext(t *testing.T) {
	home := t.TempDir()
	id := "01a23862-d1e6-7763-ac79-7710bcf76b15"
	dir := filepath.Join(home, ".codex", "sessions", "2026", "12", "02")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-12-02T15-12-10-"+id+".jsonl"), []byte(codexRollout), 0o600); err != nil {
		t.Fatal(err)
	}
	// Another thread's file is not read.
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-12-02T15-12-10-other-thread-id.jsonl"), []byte(codexRollout), 0o600); err != nil {
		t.Fatal(err)
	}
	cx, comp, err := CodexContext(home, func(string) string { return "" }, id)
	if err != nil {
		t.Fatal(err)
	}
	want := Context{Used: 21171 + 6, Window: 475000, Source: SourceCodexSession}
	if cx == nil || *cx != want || comp != 1 {
		t.Fatalf("got %+v %d, want %+v and 1 compaction (the last usage line, not the thread's total)", cx, comp, want)
	}

	// CODEX_HOME wins over ~/.codex.
	alt := filepath.Join(t.TempDir(), "cx")
	if err := os.MkdirAll(filepath.Join(alt, "sessions", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(alt, "sessions", "x", "rollout-1-"+id+".jsonl"), []byte(`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":7,"output_tokens":3}}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cx, comp, err = CodexContext(home, func(k string) string {
		if k == "CODEX_HOME" {
			return alt
		}
		return ""
	}, id)
	if err != nil || cx == nil || cx.Used != 10 || cx.Window != 0 || comp != 0 {
		t.Fatalf("CODEX_HOME: %+v %d %v", cx, comp, err)
	}

	for _, bad := range []string{"", "../../etc/passwd", "-rf"} {
		if _, _, err := CodexContext(home, nil, bad); err == nil {
			t.Errorf("id %q was looked up", bad)
		}
	}
	if _, _, err := CodexContext(home, nil, "0000-not-there"); err == nil {
		t.Error("a thread with no file gave no error")
	}
}

// A line longer than Codex's longest kept line is skipped, and the usage
// after it is still read: the figure is the latest, not the one before it.
func TestCodexContextSkipsAHugeLine(t *testing.T) {
	home := t.TempDir()
	id := "01a23862-d1e6-7763-ac79-7710bcf76b15"
	dir := filepath.Join(home, ".codex", "sessions", "2026", "12", "02")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	huge := `{"type":"response_item","payload":{"type":"function_call_output","output":"` + strings.Repeat("x", codexMaxLine+10) + `"}}`
	body := `{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1,"output_tokens":1},"model_context_window":475000}}}` + "\n" +
		huge + "\n" +
		`{"type":"compacted","payload":{}}` + "\n" +
		`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":300,"output_tokens":20},"model_context_window":475000}}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "rollout-1-"+id+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cx, comp, err := CodexContext(home, nil, id)
	if err != nil || cx == nil || cx.Used != 320 || comp != 1 {
		t.Fatalf("got %+v %d %v, want the reading after the long line", cx, comp, err)
	}
	// AFK_CODEX_SESSIONS_DIR wins, as for Codex's usage readings.
	if _, _, err := CodexContext(home, func(k string) string {
		if k == "AFK_CODEX_SESSIONS_DIR" {
			return t.TempDir()
		}
		return ""
	}, id); err == nil {
		t.Error("AFK_CODEX_SESSIONS_DIR was not used")
	}
}

// With one model in the result, its window counts even when its name
// isn't the one on the messages.
func TestClaudeContextOneModel(t *testing.T) {
	d := NewDecoder("claude-events")
	d.Line([]byte(`{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-5-5[1m]","content":[],"usage":{"input_tokens":10,"output_tokens":5}}}`))
	d.Line([]byte(`{"type":"result","subtype":"success","result":"ok","modelUsage":{"claude-sonnet-5-5":{"contextWindow":1000000}}}`))
	if c := d.Context(); c == nil || c.Window != 1000000 {
		t.Fatalf("context %+v", c)
	}
}

func TestNoStaleUsageAfterCompaction(t *testing.T) {
	d := NewDecoder("claude-events")
	var log Log
	for _, line := range []string{
		`{"type":"assistant","message":{"id":"m","model":"sonnet","usage":{"input_tokens":99000,"output_tokens":3}}}`,
		`{"type":"system","subtype":"compact_boundary"}`,
		`{"type":"result","modelUsage":{"sonnet":{"contextWindow":100000}}}`,
	} {
		for _, ev := range d.Line([]byte(line)) {
			log.Add(ev)
		}
	}
	if d.Context() != nil || log.Context != nil || log.Compactions != 1 {
		t.Fatal("pre-compaction reading survived")
	}
}
