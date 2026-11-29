package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"

	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/acp"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

// acpRig is afk acp over pipes, on the stub CLIs.
type acpRig struct {
	*mcpRig
	notes []map[string]any // the session/update notifications read so far
}

func newACPRig(t *testing.T, f acpFlags, guard runGuard) *acpRig {
	t.Helper()
	r, c := newStubCore(t)
	if f.mode == "" {
		f.mode = "edits"
	}
	a := newACPAgent(c, f, r.runs, guard)
	srv := &acp.Server{Name: "afk", Version: "test", Agent: a}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	r.in = inW
	r.out = bufio.NewScanner(outR)
	r.out.Buffer(make([]byte, 1<<20), 16<<20)
	done := make(chan struct{})
	go func() { srv.Run(context.Background(), inR, outW); outW.Close(); close(done) }()
	t.Cleanup(func() { inW.Close(); outR.Close(); <-done })
	return &acpRig{mcpRig: r}
}

// call sends a request and returns its answer, keeping the notifications
// that came before it.
func (r *acpRig) call(method string, params any) map[string]any {
	r.t.Helper()
	r.next++
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": r.next, "method": method, "params": params})
	if _, err := r.in.Write(append(b, '\n')); err != nil {
		r.t.Fatal(err)
	}
	for r.out.Scan() {
		var m map[string]any
		if err := json.Unmarshal(r.out.Bytes(), &m); err != nil {
			r.t.Fatalf("not JSON: %s", r.out.Text())
		}
		if _, ok := m["id"]; !ok {
			r.notes = append(r.notes, m)
			continue
		}
		return m
	}
	r.t.Fatal("the server closed")
	return nil
}

func (r *acpRig) session(cwd string) string {
	r.t.Helper()
	r.call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
	m := r.call("session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}})
	res, _ := m["result"].(map[string]any)
	id, _ := res["sessionId"].(string)
	if id == "" {
		r.t.Fatalf("session/new: %v", m)
	}
	return id
}

func (r *acpRig) prompt(id, text string) map[string]any {
	r.t.Helper()
	r.notes = nil
	return r.call("session/prompt", map[string]any{"sessionId": id, "prompt": []any{map[string]any{"type": "text", "text": text}}})
}

// updates are the kinds of session/update read since the last prompt, and
// the text the agent wrote.
func (r *acpRig) updates() (kinds []string, text string) {
	for _, n := range r.notes {
		if n["method"] != "session/update" {
			continue
		}
		u := n["params"].(map[string]any)["update"].(map[string]any)
		k := u["sessionUpdate"].(string)
		kinds = append(kinds, k)
		if k == "agent_message_chunk" {
			text += u["content"].(map[string]any)["text"].(string)
		}
	}
	return kinds, text
}

func TestACPInitializeAndSession(t *testing.T) {
	r := newACPRig(t, acpFlags{}, runGuard{})
	m := r.call("session/new", map[string]any{"cwd": t.TempDir()})
	if m["error"] == nil {
		t.Errorf("a session before initialize: %v", m)
	}
	m = r.call("initialize", map[string]any{"protocolVersion": 2})
	res := m["result"].(map[string]any)
	if res["protocolVersion"] != float64(1) {
		t.Errorf("version: %v", res)
	}
	if caps := res["agentCapabilities"].(map[string]any); caps["loadSession"] != false {
		t.Errorf("capabilities: %v", caps)
	}
	if m := r.call("session/new", map[string]any{"cwd": "relative"}); m["error"] == nil {
		t.Errorf("a relative cwd: %v", m)
	}
	m = r.call("session/new", map[string]any{"cwd": t.TempDir(), "mcpServers": []any{}})
	modes := m["result"].(map[string]any)["modes"].(map[string]any)
	if modes["currentModeId"] != "edits" || len(modes["availableModes"].([]any)) != 2 {
		t.Errorf("modes: %v", modes)
	}
	id := m["result"].(map[string]any)["sessionId"].(string)
	if m := r.call("session/set_mode", map[string]any{"sessionId": id, "modeId": "yolo"}); m["error"] == nil {
		t.Error("a mode above --mode was taken")
	}
	if m := r.call("session/set_mode", map[string]any{"sessionId": id, "modeId": "read-only"}); m["error"] != nil {
		t.Errorf("read-only: %v", m)
	}
}

func TestACPAConversation(t *testing.T) {
	r := newACPRig(t, acpFlags{limits: acpFlagsDefault().limits}, runGuard{})
	dir := t.TempDir()
	id := r.session(dir)
	m := r.prompt(id, "USE-TOOL say hello")
	if m["result"].(map[string]any)["stopReason"] != "end_turn" {
		t.Fatalf("first turn: %v", m)
	}
	kinds, text := r.updates()
	if !strings.Contains(text, "hello there") {
		t.Errorf("text %q (%v)", text, kinds)
	}
	if !strings.HasPrefix(strings.Join(kinds, ","), "agent_thought_chunk") {
		t.Errorf("the route isn't said first: %v", kinds)
	}
	first := r.clisRun()
	// The stub's signals route this to claude, the stub that names its
	// session and calls a tool.
	if len(first) != 1 || first[0] != "claude" {
		t.Fatalf("ran %v", first)
	}
	if !strings.Contains(strings.Join(kinds, ","), "tool_call,tool_call_update") {
		t.Errorf("claude read a file, and no tool call showed: %v", kinds)
	}
	r.prompt(id, "and again")
	r.mu.Lock()
	second := strings.Join(r.ran[len(r.ran)-1], " ")
	r.mu.Unlock()
	if !strings.Contains(second, "--resume stub-session-") {
		t.Errorf("the follow-up didn't carry on the session: %s", second)
	}
	recs := runrec.LoadAll(r.runs, time.Time{})
	where := 0
	for _, rec := range recs {
		if rec.Where == "acp" && rec.Key == acpKey {
			where++
		}
	}
	if where != 2 {
		t.Errorf("%d acp run records of %d", where, len(recs))
	}
}

func acpFlagsDefault() acpFlags {
	f, _ := parseACP(nil)
	return f
}

func TestACPFailedTurnIsAnError(t *testing.T) {
	r := newACPRig(t, acpFlags{limits: acpFlagsDefault().limits}, runGuard{})
	id := r.session(t.TempDir())
	if m := r.prompt(id, "PLEASE-FAIL now"); m["error"] == nil {
		t.Errorf("a failed turn: %v", m)
	}
}

func TestACPRefusesUnderAFKServe(t *testing.T) {
	r := newACPRig(t, acpFlags{limits: acpFlagsDefault().limits}, acpGuard(runGuard{kind: guardServed}))
	id := r.session(t.TempDir())
	m := r.prompt(id, "hi")
	e, _ := m["error"].(map[string]any)
	if e == nil || !strings.Contains(e["message"].(string), "afk serve") || len(r.clisRun()) != 0 {
		t.Errorf("under afk serve: %v %v", m, r.clisRun())
	}
}

func TestACPLimits(t *testing.T) {
	f := acpFlagsDefault()
	f.limits.PerMinute = 1
	r := newACPRig(t, f, runGuard{})
	id := r.session(t.TempDir())
	r.prompt(id, "one")
	m := r.prompt(id, "two")
	if e, _ := m["error"].(map[string]any); e == nil || !strings.Contains(e["message"].(string), "a minute") {
		t.Errorf("second turn: %v", m)
	}
}

func TestParseACP(t *testing.T) {
	if f, err := parseACP(nil); err != nil || f.mode != "edits" || f.limits.PerMinute != 10 {
		t.Errorf("defaults: %+v %v", f, err)
	}
	if f, err := parseACP([]string{"--mode", "auto", "--per-day=3"}); err != nil || f.mode != "auto" || f.limits.PerDay != 3 {
		t.Errorf("%+v %v", f, err)
	}
	for _, bad := range [][]string{{"--mode", "answer"}, {"--per-minute", "x"}, {"--nope"}} {
		if _, err := parseACP(bad); err == nil {
			t.Errorf("%v was taken", bad)
		}
	}
	if _, err := parseACP([]string{"--help"}); err != errACPHelp {
		t.Errorf("--help: %v", err)
	}
}

func TestACPToolKinds(t *testing.T) {
	for name, want := range map[string]string{"Bash": "execute", "Read": "read", "Edit": "edit", "Grep": "search", "WebFetch": "fetch", "Mystery": "other"} {
		if got := acpToolKind(name); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
}
