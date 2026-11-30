package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/acp"
	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/serve"
	"github.com/homelab-0/agent-flow-kit/internal/session"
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

// toolIDs are the tool call ids announced since the last prompt.
func (r *acpRig) toolIDs() []string {
	var ids []string
	for _, n := range r.notes {
		if n["method"] != "session/update" {
			continue
		}
		u := n["params"].(map[string]any)["update"].(map[string]any)
		if u["sessionUpdate"] == "tool_call" {
			ids = append(ids, u["toolCallId"].(string))
		}
	}
	return ids
}

func TestACPToolIDsAreNewInEachTurn(t *testing.T) {
	r := newACPRig(t, acpFlags{limits: acpFlagsDefault().limits}, runGuard{})
	id := r.session(t.TempDir())
	r.prompt(id, "USE-TOOL one")
	first := r.toolIDs()
	r.prompt(id, "USE-TOOL two")
	second := r.toolIDs()
	if len(first) != 1 || len(second) != 1 || first[0] == second[0] {
		t.Errorf("tool ids %v then %v", first, second)
	}
}

func TestACPAnEditJoinsItsCall(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n"), 0o644)
	var got []acp.Update
	tl := &acpTools{cwd: dir, send: func(u acp.Update) { got = append(got, u) }}
	tl.event(session.Event{Kind: session.Tool, Step: &session.Step{ID: "toolu_1", Name: "Edit", Detail: "a.go", Status: session.StepStarted}})
	tl.event(session.Event{Kind: session.Tool, Step: &session.Step{ID: "toolu_1", Name: "Edit", Detail: "a.go", Status: session.StepDone}})
	tl.event(session.Event{Kind: session.File, Step: &session.Step{Name: "Edit", Detail: "a.go", Op: "edit", Status: session.StepDone}})
	if len(got) != 3 || got[0]["sessionUpdate"] != "tool_call" || got[2]["sessionUpdate"] != "tool_call_update" || got[2]["toolCallId"] != got[0]["toolCallId"] {
		t.Fatalf("%v", got)
	}
	if loc := got[2]["locations"].([]map[string]any); loc[0]["path"] != filepath.Join(dir, "a.go") {
		t.Errorf("location %v", loc)
	}
	// A path that isn't there gets no location.
	got = nil
	tl.event(session.Event{Kind: session.File, Step: &session.Step{Name: "Write", Detail: "gone.go", Op: "write", Status: session.StepDone}})
	if len(got) != 1 || got[0]["locations"] != nil {
		t.Errorf("%v", got)
	}
	// A new run's ids are new, even when the CLI's repeat.
	tl.attempt()
	got = nil
	tl.event(session.Event{Kind: session.Tool, Step: &session.Step{ID: "toolu_1", Name: "Read", Status: session.StepStarted}})
	if len(got) != 1 || got[0]["sessionUpdate"] != "tool_call" {
		t.Errorf("a new run's first call: %v", got)
	}
}

func TestACPAStoppedFirstTurnKeepsItsConversation(t *testing.T) {
	r := engine.Route{Harness: "claude", Model: "m"}
	if c := acpNext(nil, serve.Outcome{Stopped: true, Route: r, Session: "abcd-1234"}); c == nil || c.Session != "abcd-1234" {
		t.Errorf("stopped: %+v", c)
	}
	held := &core.Conversation{Route: r, Session: "abcd-1234"}
	if c := acpNext(held, serve.Outcome{Error: "boom"}); c != held {
		t.Errorf("a failed turn changed it: %+v", c)
	}
	if c := acpNext(held, serve.Outcome{OK: true, Continued: true, Route: r, Session: "efgh-5678"}); c == nil || c.Session != "efgh-5678" {
		t.Errorf("continued: %+v", c)
	}
	if c := acpNext(held, serve.Outcome{OK: true, Route: engine.Route{Harness: "grok"}}); c != nil {
		t.Errorf("answered where AFK can't carry on: %+v", c)
	}
}

// routeOption is the route option a session/new or set answer carries.
func routeOption(t *testing.T, res map[string]any) (current string, values []string) {
	t.Helper()
	opts, _ := res["configOptions"].([]any)
	if len(opts) != 1 {
		t.Fatalf("configOptions: %v", res)
	}
	o := opts[0].(map[string]any)
	if o["id"] != "route" || o["category"] != "model" || o["type"] != "select" {
		t.Fatalf("option: %v", o)
	}
	for _, g := range o["options"].([]any) {
		for _, c := range g.(map[string]any)["options"].([]any) {
			values = append(values, c.(map[string]any)["value"].(string))
		}
	}
	return o["currentValue"].(string), values
}

func TestACPRoutesAreModels(t *testing.T) {
	r := newACPRig(t, acpFlags{limits: acpFlagsDefault().limits}, runGuard{})
	r.call("initialize", map[string]any{"protocolVersion": 1})
	m := r.call("session/new", map[string]any{"cwd": t.TempDir(), "mcpServers": []any{}})
	res := m["result"].(map[string]any)
	id := res["sessionId"].(string)
	cur, values := routeOption(t, res)
	all := "," + strings.Join(values, ",") + ","
	if cur != "afk/auto" {
		t.Errorf("a session starts on %q", cur)
	}
	// Grok reports its models; claude and codex report none, so they
	// offer only AFK's pick of model, never a catalog's guess.
	for _, want := range []string{"afk/auto", "afk/coding", "claude", "codex", "grok", "grok/default", "grok/grok-5"} {
		if !strings.Contains(all, ","+want+",") {
			t.Errorf("no %s in %v", want, values)
		}
	}
	if strings.Contains(all, ",claude/") || strings.Contains(all, ",codex/") {
		t.Errorf("a model no CLI reported: %v", values)
	}
	if m := r.call("session/set_config_option", map[string]any{"sessionId": id, "configId": "route", "value": "claude/opus"}); m["error"] == nil {
		t.Errorf("a route not offered was taken: %v", m)
	}
	if m := r.call("session/set_config_option", map[string]any{"sessionId": id, "configId": "effort", "value": "high"}); m["error"] == nil {
		t.Errorf("an option afk acp lacks was taken: %v", m)
	}
	m = r.call("session/set_config_option", map[string]any{"sessionId": id, "configId": "route", "value": "grok/grok-5"})
	if cur, _ := routeOption(t, m["result"].(map[string]any)); cur != "grok/grok-5" {
		t.Fatalf("set: %v", m)
	}
	if m := r.prompt(id, "hi"); m["result"] == nil {
		t.Fatalf("pinned turn: %v", m)
	}
	r.mu.Lock()
	last := strings.Join(r.ran[len(r.ran)-1], " ")
	r.mu.Unlock()
	if !strings.Contains(last, "grok") || !strings.Contains(last, "grok-5") {
		t.Errorf("the pinned route ran %s", last)
	}
	if _, text := r.updates(); !strings.Contains(text, "hello there") {
		t.Errorf("text %q", text)
	}
}

func TestACPARouteOnAnotherCLIStartsANewConversation(t *testing.T) {
	r := newACPRig(t, acpFlags{limits: acpFlagsDefault().limits}, runGuard{})
	id := r.session(t.TempDir())
	r.prompt(id, "USE-TOOL say hello") // routed to claude, which names its session
	r.call("session/set_config_option", map[string]any{"sessionId": id, "configId": "route", "value": "codex"})
	if m := r.prompt(id, "and again"); m["result"] == nil {
		t.Fatalf("%v", m)
	}
	r.mu.Lock()
	last := strings.Join(r.ran[len(r.ran)-1], " ")
	r.mu.Unlock()
	if !strings.Contains(last, "codex") || strings.Contains(last, "stub-session-") {
		t.Errorf("the codex turn ran %s", last)
	}
}

func TestACPTurnReportsTheCLIsUsage(t *testing.T) {
	r := newACPRig(t, acpFlags{limits: acpFlagsDefault().limits}, runGuard{})
	id := r.session(t.TempDir())
	r.call("session/set_config_option", map[string]any{"sessionId": id, "configId": "route", "value": "claude"})
	res := r.prompt(id, "USAGE please")["result"].(map[string]any)
	u, _ := res["usage"].(map[string]any)
	if u["inputTokens"] != float64(12) || u["outputTokens"] != float64(3) || u["totalTokens"] != float64(15) {
		t.Errorf("usage %v", res)
	}
	// A CLI that reports none: no usage, rather than a guess.
	res = r.prompt(id, "plain")["result"].(map[string]any)
	if res["usage"] != nil {
		t.Errorf("usage with none reported: %v", res)
	}
}

func (r *acpRig) lastRun() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.ran[len(r.ran)-1], " ")
}

func TestACPAFailedTurnOnAnotherCLIKeepsTheConversation(t *testing.T) {
	r := newACPRig(t, acpFlags{limits: acpFlagsDefault().limits}, runGuard{})
	id := r.session(t.TempDir())
	r.prompt(id, "USE-TOOL say hello") // claude, which names its session
	// Pinned to the same CLI, the conversation carries on.
	r.call("session/set_config_option", map[string]any{"sessionId": id, "configId": "route", "value": "claude"})
	r.prompt(id, "go on")
	if last := r.lastRun(); !strings.Contains(last, "--resume stub-session-") {
		t.Errorf("pinned to the same CLI: %s", last)
	}
	r.call("session/set_config_option", map[string]any{"sessionId": id, "configId": "route", "value": "codex"})
	if m := r.prompt(id, "PLEASE-FAIL there"); m["error"] == nil {
		t.Fatalf("%v", m)
	}
	r.call("session/set_config_option", map[string]any{"sessionId": id, "configId": "route", "value": "claude"})
	r.prompt(id, "back again")
	if last := r.lastRun(); !strings.Contains(last, "claude") || !strings.Contains(last, "--resume stub-session-") {
		t.Errorf("back on claude after a failed codex turn: %s", last)
	}
}

func TestACPATaskRoute(t *testing.T) {
	r := newACPRig(t, acpFlags{limits: acpFlagsDefault().limits}, runGuard{})
	id := r.session(t.TempDir())
	r.call("session/set_config_option", map[string]any{"sessionId": id, "configId": "route", "value": "afk/review"})
	if m := r.prompt(id, "look this over"); m["result"] == nil {
		t.Fatalf("%v", m)
	}
	if m := r.call("session/set_config_option", map[string]any{"sessionId": "nope", "configId": "route", "value": "afk/auto"}); m["error"].(map[string]any)["code"] != float64(acp.CodeNoSession) {
		t.Errorf("an unknown session: %v", m)
	}
}

func TestACPPin(t *testing.T) {
	base := apikey.Key{Name: acpKey, Kind: apikey.KindRouter}
	for _, c := range []struct {
		route, kind, harness, model, pinned string
		pick                                bool
	}{
		{"afk/auto", apikey.KindRouter, "", "", "", false},
		{"afk/review", apikey.KindRouter, "", "afk/review", "", false},
		{"codex", apikey.KindHarness, "codex", "", "codex", true},
		{"grok/grok-5", apikey.KindHarness, "grok", "grok/grok-5", "grok", false},
	} {
		var call serve.Call
		k, pinned := acpPin(base, c.route, &call)
		if k.Kind != c.kind || k.Harness != c.harness || call.Model != c.model || pinned != c.pinned || call.PickModel != c.pick || k.Name != acpKey {
			t.Errorf("%s: key %+v call %+v pinned %q", c.route, k, call, pinned)
		}
	}
}

func TestACPAFailedRouteReadIsNotKept(t *testing.T) {
	r := newACPRig(t, acpFlags{limits: acpFlagsDefault().limits}, runGuard{})
	cfg := filepath.Join(r.home, ".config", "afk", "config.toml")
	os.MkdirAll(filepath.Dir(cfg), 0o755)
	os.WriteFile(cfg, []byte("this is [not toml"), 0o644)
	r.call("initialize", map[string]any{"protocolVersion": 1})
	m := r.call("session/new", map[string]any{"cwd": t.TempDir(), "mcpServers": []any{}})
	_, values := routeOption(t, m["result"].(map[string]any))
	if strings.Contains(","+strings.Join(values, ",")+",", ",claude,") {
		t.Fatalf("CLIs listed with the probe failing: %v", values)
	}
	if values[0] != "afk/auto" {
		t.Errorf("AFK's own routes are missing: %v", values)
	}
	os.Remove(cfg)
	m = r.call("session/new", map[string]any{"cwd": t.TempDir(), "mcpServers": []any{}})
	_, values = routeOption(t, m["result"].(map[string]any))
	if !strings.Contains(","+strings.Join(values, ",")+",", ",claude,") {
		t.Errorf("the failed read was kept: %v", values)
	}
}
