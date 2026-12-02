package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// saidWithContext is a Claude Code turn whose stream reports the context
// it used and the window, as 2.1.334 does, with a compaction in it when
// compact is set.
func saidWithContext(text string, used int, compact bool) string {
	out := `{"type":"system","subtype":"init","session_id":"` + stubClaudeSession + `"}` + "\n"
	if compact {
		out += `{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"auto","pre_tokens":90000,"post_tokens":20000}}` + "\n"
	}
	return out + `{"type":"assistant","message":{"id":"m","model":"claude-sonnet-5-5","content":[{"type":"text","text":"` + text + `"}],"usage":{"input_tokens":` + strconv.Itoa(used-10) + `,"output_tokens":10}}}` + "\n" +
		`{"type":"result","is_error":false,"result":"` + text + `","session_id":"` + stubClaudeSession + `","modelUsage":{"claude-sonnet-5-5":{"contextWindow":1000000}}}` + "\n"
}

// The conversation carries the context its CLI reported, the record keeps
// it with the folder the run ran in, and a compaction the CLI made anyway
// is said under the answer and counted.
func TestATurnRecordsItsContext(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	used := 45000
	compact := false
	stubs.answer = func(name string, _ []string) (string, int) { return saidWithContext("ok", used, compact), 0 }
	conv := h.began(t, "claude")
	if conv.ctx == nil || conv.ctx.Used != 45000 || conv.ctx.Window != 1000000 || conv.compactions != 0 {
		t.Fatalf("first turn: %+v %d", conv.ctx, conv.compactions)
	}
	used, compact = 120000, true
	ran, next, _, out := h.send(t, "go on", engine.RouteFlags{}, conv)
	if next == nil || next.ctx == nil || next.ctx.Used != 120000 || next.compactions != 1 {
		t.Fatalf("second turn: %+v\n%s", next, out)
	}
	if !strings.Contains(out, "claude compacted this session during the turn") {
		t.Errorf("no word of the compaction:\n%s", out)
	}
	rc := ran.rec.Context
	if rc == nil || rc.Used != 120000 || rc.Window == nil || *rc.Window != 1000000 || rc.Source != "claude stream" || rc.Compactions != 1 {
		t.Errorf("record context %+v", rc)
	}
	wd, _ := os.Getwd()
	if ran.rec.Dir != wd {
		t.Errorf("record dir %q, want %q", ran.rec.Dir, wd)
	}
	if info := next.info(false); info.Context == nil || info.Compactions != 1 {
		t.Errorf("the composer isn't told: %+v", info)
	}
	// A third turn with no compaction keeps the count, and says nothing.
	compact = false
	_, next, _, out = h.send(t, "and again", engine.RouteFlags{}, next)
	if next.compactions != 1 || strings.Contains(out, "compacted") {
		t.Errorf("third turn: %d\n%s", next.compactions, out)
	}
}

// Codex reports its context only in its own session file; a CLI that
// reports nothing leaves the record without one.
func TestACodexTurnReadsItsSessionFile(t *testing.T) {
	h, _, home := hereWith(t, "")
	t.Setenv("CODEX_HOME", "")
	dir := filepath.Join(home, ".codex", "sessions", "2026", "12", "02")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "rollout-2026-12-02T10-00-00-"+stubCodexSession+".jsonl")
	if err := os.WriteFile(file, []byte(`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":21171,"output_tokens":6},"model_context_window":475000}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conv := h.began(t, "codex")
	if conv.ctx == nil || conv.ctx.Used != 21177 || conv.ctx.Window != 475000 || conv.ctx.Source != "codex session file" {
		t.Fatalf("codex context %+v", conv.ctx)
	}
	// A compaction written since: said once, counted from the file.
	f, _ := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"compacted","payload":{}}` + "\n")
	f.Close()
	_, next, _, out := h.send(t, "go on", engine.RouteFlags{}, conv)
	if next.compactions != 1 || !strings.Contains(out, "codex compacted this session") {
		t.Errorf("compaction: %d\n%s", next.compactions, out)
	}
	_, next, _, out = h.send(t, "again", engine.RouteFlags{}, next)
	if next.compactions != 1 || strings.Contains(out, "compacted") {
		t.Errorf("an old compaction said again: %d\n%s", next.compactions, out)
	}

	os.Remove(file)
	ran, _, _, _ := h.send(t, "new", engine.RouteFlags{Harness: "codex"}, nil)
	if ran.rec.Context != nil {
		t.Errorf("a context with nothing reported: %+v", ran.rec.Context)
	}
}
