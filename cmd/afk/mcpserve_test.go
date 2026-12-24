package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/serve"
)

// rigAncestors is what the rig's server sees above it (a test may set it).
var rigAncestors = func() ([]afkAncestor, error) { return nil, nil }

// rigEnv is the environment the rig's server checks for AFK's markers
// (a test may set it); the test's own is left out, so a test run from
// inside an afk mcp serve run still gets a server that hands work on.
var rigEnv = map[string]string{}

type mcpRig struct {
	t    *testing.T
	home string
	runs string
	mu   sync.Mutex
	ran  [][]string
	envs [][]string
	in   *io.PipeWriter
	out  *bufio.Scanner
	next int
}

// newMCPRig starts afk mcp serve over pipes, with stub CLIs for claude,
// codex and grok, as the MCP client client.
func newMCPRig(t *testing.T, client string, f mcpServeFlags) *mcpRig {
	t.Helper()
	r, c := newStubCore(t)
	if f.limits == (apikey.Limits{}) && f.mode == "" {
		f.limits = apikey.DefaultLimits(apikey.KindRouter)
	}
	if f.mode == "" {
		f.mode, f.dir = "read-only", t.TempDir()
	}
	s := newMCPServer(c, f, r.runs, "", nestedRun(func(k string) string { return rigEnv[k] }, rigAncestors))
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	r.in = inW
	r.out = bufio.NewScanner(outR)
	r.out.Buffer(make([]byte, 1<<20), 16<<20)
	done := make(chan struct{})
	go func() { s.server().Run(context.Background(), inR, outW); outW.Close(); close(done) }()
	t.Cleanup(func() { inW.Close(); outR.Close(); <-done })
	r.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "clientInfo": map[string]any{"name": client, "version": "1"}, "capabilities": map[string]any{}})
	return r
}

// newStubCore is a core whose CLIs are stubs for claude, codex and grok,
// and the rig that records what they ran. A prompt with PLEASE-FAIL in it
// fails; claude names a session (stub-session-N, N its run) and, for a
// prompt with USE-TOOL in it, reads a file first.
func newStubCore(t *testing.T) (*mcpRig, *core.Core) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	os.MkdirAll(bin, 0o755)
	for _, h := range []string{"claude", "codex", "grok"} {
		v := "1.0.0"
		if man, _ := harness.ManifestFor(h); man.Modes.AnswerOnly != "" {
			v = man.Modes.AnswerOnly
		}
		os.WriteFile(filepath.Join(bin, h), []byte("#!/bin/sh\necho "+v+"\n"), 0o755)
	}
	r := &mcpRig{t: t, home: home, runs: filepath.Join(home, "runs")}
	env := map[string]string{"AFK_ROUTER_SIGNALS_FILE": filepath.Join(home, "signals.json"), "AFK_SKIP_BENCHMARK_AUTOSYNC": "1"}
	c := &core.Core{
		Home: home, Getenv: func(k string) string { return env[k] }, Cwd: home,
		Harness:   harness.Env{Home: home, Path: bin, BinDir: bin, OS: runtime.GOOS, Getenv: func(string) string { return "" }},
		Environ:   func() []string { return []string{"PATH=/usr/bin"} },
		Installed: func(string) bool { return true },
		Now:       func() time.Time { return time.Unix(1764158400, 0) },
		Accounts: func(_ context.Context, h string) (harness.Account, bool) {
			if h == "grok" {
				return harness.Account{Models: []string{"grok-5"}, ModelsKnown: true, DefaultModel: "grok-5", At: 1764158400}, true
			}
			return harness.Account{}, false
		},
		Headless: func(_ context.Context, argv, env []string, dir string) ([]byte, []byte, int) {
			r.mu.Lock()
			r.ran, r.envs = append(r.ran, argv), append(r.envs, env)
			r.mu.Unlock()
			if strings.Contains(strings.Join(argv, " "), "PLEASE-FAIL") {
				return nil, []byte("something broke"), 1
			}
			switch filepath.Base(argv[0]) {
			case "codex":
				r.mu.Lock()
				n := len(r.ran)
				r.mu.Unlock()
				return []byte(`{"type":"thread.started","thread_id":"stub-session-` + strconv.Itoa(n) + `"}` + "\n" +
					`{"type":"item.completed","item":{"id":"i","type":"agent_message","text":"hello there"}}` + "\n" +
					`{"type":"turn.completed"}` + "\n"), nil, 0
			case "grok":
				return []byte("hello there\n"), nil, 0
			}
			r.mu.Lock()
			n := len(r.ran)
			r.mu.Unlock()
			out := `{"type":"system","subtype":"init","session_id":"stub-session-` + strconv.Itoa(n) + `"}` + "\n"
			if strings.Contains(strings.Join(argv, " "), "USE-TOOL") {
				out += `{"type":"assistant","message":{"id":"msg_1","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"go.mod"}}]}}` + "\n" +
					`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1"}]}}` + "\n"
			}
			if strings.Contains(strings.Join(argv, " "), "USAGE") {
				return []byte(out + `{"type":"result","is_error":false,"result":"hello there","usage":{"input_tokens":12,"output_tokens":3}}` + "\n"), nil, 0
			}
			return []byte(out + `{"type":"result","is_error":false,"result":"hello there"}` + "\n"), nil, 0
		},
	}
	return r, c
}

// call sends a request and returns its result (or error) as JSON, skipping
// notifications.
func (r *mcpRig) call(method string, params any) map[string]any {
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
			continue
		}
		return m
	}
	r.t.Fatal("the server closed")
	return nil
}

// tool calls a tool and returns its text and isError.
func (r *mcpRig) tool(name string, args map[string]any) (string, bool) {
	r.t.Helper()
	m := r.call("tools/call", map[string]any{"name": name, "arguments": args})
	res, ok := m["result"].(map[string]any)
	if !ok {
		r.t.Fatalf("%s: %v", name, m)
	}
	content := res["content"].([]any)
	text := content[0].(map[string]any)["text"].(string)
	return text, res["isError"] == true
}

func (r *mcpRig) clisRun() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, a := range r.ran {
		if !(len(a) == 2 && a[1] == "--version") {
			out = append(out, filepath.Base(a[0]))
		}
	}
	return out
}

func TestMCPServeOffersItsTools(t *testing.T) {
	r := newMCPRig(t, "claude-code", mcpServeFlags{})
	m := r.call("tools/list", map[string]any{})
	var names []string
	for _, tl := range m["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "route,pick_model,run,run_result,usage,second_opinion" {
		t.Errorf("tools: %v", names)
	}
	if m := r.call("no/such", map[string]any{}); m["error"] == nil {
		t.Errorf("an unknown method answered: %v", m)
	}
}

func TestMCPServeRunNeverGoesBackToTheAsker(t *testing.T) {
	r := newMCPRig(t, "claude-code", mcpServeFlags{})
	for i := 0; i < 3; i++ {
		text, isErr := r.tool("run", map[string]any{"prompt": "write a haiku about tests"})
		if isErr || !strings.Contains(text, "hello there") {
			t.Fatalf("run: %v %s", isErr, text)
		}
	}
	for _, h := range r.clisRun() {
		if h == "claude" {
			t.Fatalf("a run went back to claude: %v", r.clisRun())
		}
	}
	if text, isErr := r.tool("run", map[string]any{"prompt": "x", "cli": "claude"}); !isErr || !strings.Contains(text, "asking") {
		t.Errorf("cli=claude from claude: %v %s", isErr, text)
	}
	// Each run's CLI is told it is one, for an afk mcp serve inside it.
	r.mu.Lock()
	last := strings.Join(r.envs[len(r.envs)-1], "\n")
	r.mu.Unlock()
	if !strings.Contains(last, mcpNestedEnv+"=1") {
		t.Errorf("a run's env lacks %s: %s", mcpNestedEnv, last)
	}
	recs := runrec.Load(r.runs, time.Time{})
	if len(recs) != 3 || recs[0].Where != "mcp" || recs[0].Key != mcpServeKey {
		t.Errorf("records: %+v", recs)
	}
	text, isErr := r.tool("route", map[string]any{"prompt": "fix the failing test"})
	if isErr || strings.Contains(text, "choice: claude") || !strings.Contains(text, "claude asked") {
		t.Errorf("route: %v %s", isErr, text)
	}
}

func TestMCPServePickModelAnswersForTheAskersOwnModels(t *testing.T) {
	r := newMCPRig(t, "claude-code", mcpServeFlags{})
	text, isErr := r.tool("pick_model", map[string]any{"prompt": "review the auth module", "task": "review"})
	if isErr || !strings.HasPrefix(text, "claude sub-agent: ") || !strings.Contains(text, "Agent tool") {
		t.Fatalf("pick_model: %v %s", isErr, text)
	}
	if got := r.clisRun(); len(got) != 0 {
		t.Errorf("pick_model ran a CLI: %v", got)
	}
	// It answers for the CLI that asks, not another.
	if text, isErr := r.tool("pick_model", map[string]any{"prompt": "x", "cli": "codex"}); !isErr || !strings.Contains(text, "route") {
		t.Errorf("cli=codex from claude: %v %s", isErr, text)
	}
	if text, isErr := r.tool("pick_model", map[string]any{"prompt": "x", "prefer": "fastest"}); !isErr || !strings.Contains(text, "prefer") {
		t.Errorf("a bad prefer: %v %s", isErr, text)
	}
	// A client AFK can't name has to say which CLI it is.
	u := newMCPRig(t, "some-editor", mcpServeFlags{})
	if text, isErr := u.tool("pick_model", map[string]any{"prompt": "x"}); !isErr || !strings.Contains(text, "pass cli") {
		t.Errorf("unknown client: %v %s", isErr, text)
	}
	if text, isErr := u.tool("pick_model", map[string]any{"prompt": "x", "cli": "codex"}); isErr || !strings.HasPrefix(text, "codex sub-agent: ") {
		t.Errorf("unknown client naming codex: %v %s", isErr, text)
	}
	// Claude Desktop is Claude, but not Claude Code: it isn't answered
	// for Claude Code's Agent tool unasked, and may name a CLI.
	d := newMCPRig(t, "claude-ai", mcpServeFlags{})
	if text, isErr := d.tool("pick_model", map[string]any{"prompt": "x"}); !isErr || !strings.Contains(text, "pass cli") {
		t.Errorf("claude-ai: %v %s", isErr, text)
	}
	if text, isErr := d.tool("pick_model", map[string]any{"prompt": "x", "cli": "codex"}); isErr || !strings.HasPrefix(text, "codex sub-agent: ") {
		t.Errorf("claude-ai naming codex: %v %s", isErr, text)
	}
}

func TestMCPServePickModelIsRefusedForAServedCall(t *testing.T) {
	rigEnv = map[string]string{mcpServedEnv: "1"}
	defer func() { rigEnv = map[string]string{} }()
	r := newMCPRig(t, "claude-code", mcpServeFlags{})
	if text, isErr := r.tool("pick_model", map[string]any{"prompt": "x"}); !isErr || text != mcpServedWhy {
		t.Errorf("served call: %v %s", isErr, text)
	}
}

func TestMCPServeSecondOpinionIsAnotherVendor(t *testing.T) {
	r := newMCPRig(t, "codex-mcp-client", mcpServeFlags{})
	text, isErr := r.tool("second_opinion", map[string]any{"question": "is 2+2 5?", "answer": "yes"})
	if isErr || !strings.Contains(text, "hello there") {
		t.Fatalf("second_opinion: %v %s", isErr, text)
	}
	got := r.clisRun()
	if len(got) != 1 || got[0] == "codex" {
		t.Errorf("the review ran on %v", got)
	}
	// It ran read-only.
	r.mu.Lock()
	argv := strings.Join(r.ran[len(r.ran)-1], " ")
	r.mu.Unlock()
	if !strings.Contains(argv, "plan") && !strings.Contains(argv, "read-only") {
		t.Errorf("not read-only: %s", argv)
	}
	if !strings.Contains(argv, "is 2+2 5?") {
		t.Errorf("the question is not in the prompt: %s", argv)
	}
}

func TestMCPServeLimits(t *testing.T) {
	r := newMCPRig(t, "claude-code", mcpServeFlags{mode: "read-only", dir: t.TempDir(), limits: apikey.Limits{PerMinute: 1}})
	if _, isErr := r.tool("run", map[string]any{"prompt": "one"}); isErr {
		t.Fatal("the first run was refused")
	}
	text, isErr := r.tool("run", map[string]any{"prompt": "two"})
	if !isErr || !strings.Contains(text, "a minute") {
		t.Errorf("second run: %v %s", isErr, text)
	}
}

func TestMCPServeInsideARunHandsNothingOn(t *testing.T) {
	rigEnv = map[string]string{mcpNestedEnv: "1"}
	defer func() { rigEnv = map[string]string{} }()
	r := newMCPRig(t, "claude-code", mcpServeFlags{})
	text, isErr := r.tool("run", map[string]any{"prompt": "x"})
	if !isErr || !strings.Contains(text, "loop") || len(r.clisRun()) != 0 {
		t.Errorf("nested run: %v %s %v", isErr, text, r.clisRun())
	}
	if _, isErr := r.tool("route", map[string]any{"prompt": "x"}); isErr {
		t.Error("route is refused inside a run; it runs nothing")
	}
}

func TestMCPServeAnswerModeHasNoFolder(t *testing.T) {
	r := newMCPRig(t, "claude-code", mcpServeFlags{mode: "answer", limits: apikey.DefaultLimits(apikey.KindRouter)})
	text, isErr := r.tool("run", map[string]any{"prompt": "say hi"})
	if isErr || !strings.Contains(text, "hello there") {
		t.Fatalf("run: %v %s", isErr, text)
	}
}

func TestAskerOf(t *testing.T) {
	for client, want := range map[string]string{"claude-code": "claude", "codex-mcp-client": "codex", "gemini-cli-mcp-client": "gemini", "Zed": ""} {
		if got := askerOf("", client); got != want {
			t.Errorf("%s: %q", client, got)
		}
	}
	// --from is for a client whose name says nothing AFK knows.
	if askerOf("grok", "Zed") != "grok" || askerOf("grok", "claude-code") != "claude" {
		t.Error("--from is not the fallback")
	}
	if askerOf("", "pi") != "pi" || askerOf("", "api-client") != "" || askerOf("", "Antigravity") != "agy" {
		t.Error("pi or agy")
	}
}

func TestParseMCPServe(t *testing.T) {
	dir := t.TempDir()
	if _, err := parseMCPServe([]string{"--help"}); !errors.Is(err, errMCPServeHelp) {
		t.Errorf("--help: %v", err)
	}
	// help as a value is a folder's name, not a request for help.
	if _, err := parseMCPServe([]string{"--dir", "help"}); errors.Is(err, errMCPServeHelp) {
		t.Error("--dir help asked for help")
	}
	f, err := parseMCPServe([]string{"--mode", "edits", "--dir", dir, "--per-minute=3", "--from", "codex"})
	if err != nil || f.mode != "edits" || f.dir != dir || f.limits.PerMinute != 3 || f.from != "codex" || f.limits.PerDay == 0 {
		t.Errorf("%+v %v", f, err)
	}
	for _, bad := range [][]string{{"--mode", "wild"}, {"--mode", "answer", "--dir", dir}, {"--per-day", "-1"}, {"--from", "nope"}, {"--dir", filepath.Join(dir, "none")}, {"--bogus"}} {
		if _, err := parseMCPServe(bad); err == nil {
			t.Errorf("%v was taken", bad)
		}
	}
}

// A CLI that keeps its environment from its MCP servers (Codex) still
// can't loop, or reach your plans for a served call: the processes above
// say so. When they can't be read, nothing is handed on.
func TestNestedRunSeenFromAnAncestor(t *testing.T) {
	none := func(string) string { return "" }
	up := func(a ...afkAncestor) func() ([]afkAncestor, error) {
		return func() ([]afkAncestor, error) { return a, nil }
	}
	if g := nestedRun(none, up()); g.kind != guardNone {
		t.Fatalf("nested with no afk above: %s", g.why)
	}
	if g := nestedRun(none, up(ancestorServe)); g.kind != guardServed {
		t.Errorf("under afk serve: %+v", g)
	}
	if g := nestedRun(none, up(ancestorMCPServe)); g.kind != guardNested {
		t.Errorf("under afk mcp serve: %+v", g)
	}
	if g := nestedRun(none, func() ([]afkAncestor, error) { return nil, errors.New("no ps") }); g.kind != guardUnknown {
		t.Error("unreadable processes let runs through")
	}
	served := func(k string) string {
		if k == mcpServedEnv {
			return "1"
		}
		return ""
	}
	if g := nestedRun(served, up()); g.kind != guardServed {
		t.Errorf("with %s: %+v", mcpServedEnv, g)
	}
}

func TestClassifyAFK(t *testing.T) {
	// Paths with spaces are taken only when the file is there, so the
	// ones in the table are made: D stands for a temporary folder.
	d := t.TempDir()
	for _, f := range []string{"bin/afk", "Application Support/afk/bin/afk", "john smith/bin/afk", "lib/afk/bin/afk", "src/afk"} {
		os.MkdirAll(filepath.Dir(filepath.Join(d, f)), 0o755)
		os.WriteFile(filepath.Join(d, f), nil, 0o755)
	}
	for args, want := range map[string]afkAncestor{
		"D/bin/afk serve --listen 127.0.0.1:8484":       ancestorServe,
		"node D/lib/afk/bin/afk mcp serve --from codex": ancestorMCPServe,
		"afk mcp serve":         ancestorMCPServe,
		"afk":                   0,
		"afk -p serve the soup": 0,
		"afk mcp sync":          0,
		"claude -p afk serve":   0,
		"/usr/bin/zsh":          0,
		"D/Application Support/afk/bin/afk serve --listen x": ancestorServe,
		"D/john smith/bin/afk mcp serve":                     ancestorMCPServe,
		"node D/john smith/bin/afk mcp serve":                ancestorMCPServe,
		"codex exec -p /tmp/afk serve":                       0,
		"sh -c afk serve":                                    0,
		"/usr/bin/python3 D/src/afk serve":                   0,
		"/usr/local/bin/codex exec D/nowhere/afk serve":      0,
	} {
		got, _ := classifyAFK(strings.ReplaceAll(args, "D/", d+"/"), "")
		if got != want {
			t.Errorf("%q: %v, want %v", args, got, want)
		}
	}
	// This very binary, whatever it is called.
	if got, _ := classifyAFK("/tmp/x/afk-dev mcp serve", "/tmp/x/afk-dev"); got != ancestorMCPServe {
		t.Errorf("self: %v", got)
	}
}

// The real process list: go test runs under no afk serve.
func TestAFKAncestorsReadsTheProcessList(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("toolhelp")
	}
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("no ps")
	}
	if _, err := afkAncestors(); err != nil {
		t.Fatal(err)
	}
}

func TestMCPServeFromDoesNotOverrideAKnownClient(t *testing.T) {
	r := newMCPRig(t, "codex-mcp-client", mcpServeFlags{mode: "read-only", dir: t.TempDir(), from: "claude", limits: apikey.DefaultLimits(apikey.KindRouter)})
	for i := 0; i < 3; i++ {
		if text, isErr := r.tool("run", map[string]any{"prompt": "write a haiku"}); isErr {
			t.Fatal(text)
		}
	}
	for _, h := range r.clisRun() {
		if h == "codex" {
			t.Fatalf("a run went back to codex: %v", r.clisRun())
		}
	}
}

func TestMCPServeABadCallUsesNoLimit(t *testing.T) {
	r := newMCPRig(t, "claude-code", mcpServeFlags{mode: "read-only", dir: t.TempDir(), limits: apikey.Limits{PerMinute: 1}})
	if _, isErr := r.tool("run", map[string]any{"prompt": "x", "cli": "nosuch"}); !isErr {
		t.Fatal("an unknown cli ran")
	}
	if text, isErr := r.tool("run", map[string]any{"prompt": "x"}); isErr {
		t.Errorf("the bad call used the limit: %s", text)
	}
}

func TestMCPServeSecondOpinionFromAManyVendorCLIIsRefused(t *testing.T) {
	r := newMCPRig(t, "opencode", mcpServeFlags{})
	if text, isErr := r.tool("second_opinion", map[string]any{"question": "q", "answer": "a"}); !isErr || !strings.Contains(text, "more than one maker") {
		t.Errorf("%v %s", isErr, text)
	}
}

func TestClassifyArgv(t *testing.T) {
	for argv, want := range map[string]afkAncestor{
		"/home/john smith/bin/afk|serve": ancestorServe,
		"afk|mcp|serve|--from|codex":     ancestorMCPServe,
		"node|/x/afk|mcp|serve":          ancestorMCPServe,
		"claude|-p|afk serve":            0,
		"afk|-p|serve":                   0,
	} {
		if got, _ := classifyArgv(strings.Split(argv, "|"), ""); got != want {
			t.Errorf("%q: %v, want %v", argv, got, want)
		}
	}
}

// When AFK can't see the processes above it, it hands no work on, but
// route and usage still answer: they run nothing.
func TestMCPServeUnknownAncestryRefusesOnlyRuns(t *testing.T) {
	old := rigAncestors
	rigAncestors = func() ([]afkAncestor, error) { return nil, errors.New("no ps") }
	defer func() { rigAncestors = old }()
	r := newMCPRig(t, "claude-code", mcpServeFlags{})
	if _, isErr := r.tool("run", map[string]any{"prompt": "x"}); !isErr {
		t.Error("run went ahead")
	}
	if text, isErr := r.tool("route", map[string]any{"prompt": "x"}); isErr {
		t.Errorf("route refused: %s", text)
	}
}

// A call that never reaches a CLI gives its limit back.
func TestMCPServeACallThatNeverRanGivesItsLimitBack(t *testing.T) {
	r := newMCPRig(t, "claude-code", mcpServeFlags{mode: "read-only", dir: t.TempDir(), limits: apikey.Limits{PerMinute: 1}})
	if _, isErr := r.tool("run", map[string]any{"prompt": "x", "cli": "grok", "model": "grok-9"}); !isErr {
		t.Fatal("a model grok doesn't list ran")
	}
	if text, isErr := r.tool("run", map[string]any{"prompt": "x"}); isErr {
		t.Errorf("the refused call used the limit: %s", text)
	}
}

// A run that reached a CLI counts, even when the CLI failed.
func TestMCPServeAFailedRunStillCounts(t *testing.T) {
	r := newMCPRig(t, "claude-code", mcpServeFlags{mode: "read-only", dir: t.TempDir(), limits: apikey.Limits{PerMinute: 1}})
	if _, isErr := r.tool("run", map[string]any{"prompt": "PLEASE-FAIL", "cli": "grok"}); !isErr {
		t.Fatal("the failing run answered")
	}
	if text, isErr := r.tool("run", map[string]any{"prompt": "x"}); !isErr || !strings.Contains(text, "a minute") {
		t.Errorf("a failed run gave its limit back: %v %s", isErr, text)
	}
}

func TestMCPServeConcurrentLimitWording(t *testing.T) {
	s := &mcpServer{limiter: &apikey.Limiter{}, key: apikey.Key{Name: "x", Limits: apikey.Limits{Concurrent: 1}}}
	rel, _ := s.begin()
	defer rel(false)
	if _, why := s.begin(); strings.Contains(why, "key") || !strings.Contains(why, "1 run going") {
		t.Errorf("%q", why)
	}
}

func TestMCPServeHermesIsAManyMakerCaller(t *testing.T) {
	if askerOf("", "hermes-agent") != "hermes" {
		t.Fatal("hermes-agent is not read as Hermes")
	}
	r := newMCPRig(t, "hermes-agent", mcpServeFlags{})
	// Without not_vendor AFK can't tell whose model wrote the answer.
	if text, isErr := r.tool("second_opinion", map[string]any{"question": "q", "answer": "a"}); !isErr || !strings.Contains(text, "not_vendor") {
		t.Errorf("no not_vendor: %v %s", isErr, text)
	}
	if text, isErr := r.tool("second_opinion", map[string]any{"question": "q", "answer": "a", "not_vendor": "nobody"}); !isErr || !strings.Contains(text, "not_vendor is one of") {
		t.Errorf("unknown not_vendor: %v %s", isErr, text)
	}
	if len(r.clisRun()) != 0 {
		t.Fatalf("a refused call ran %v", r.clisRun())
	}
	// A model name tells the maker too: the review leaves Anthropic out.
	text, isErr := r.tool("second_opinion", map[string]any{"question": "is 2+2 5?", "answer": "yes", "not_vendor": "claude-opus-5-5"})
	if isErr || !strings.Contains(text, "hello there") {
		t.Fatalf("second_opinion: %v %s", isErr, text)
	}
	if got := r.clisRun(); len(got) != 1 || got[0] == "claude" {
		t.Errorf("the review ran on %v", got)
	}
	// Hermes is no CLI of AFK's: route doesn't claim to leave it out,
	// and pick_model asks which CLI the sub-agent runs in.
	if text, isErr := r.tool("route", map[string]any{"prompt": "x"}); isErr || strings.Contains(text, "hermes asked") || strings.Contains(text, "can't tell which CLI") {
		t.Errorf("route: %v %s", isErr, text)
	}
	if text, isErr := r.tool("pick_model", map[string]any{"prompt": "x"}); !isErr || !strings.Contains(text, "pass cli") || strings.Contains(text, "--from") {
		t.Errorf("pick_model: %v %s", isErr, text)
	}
}

func TestMCPServeSecondOpinionNotVendorAddsToTheAsker(t *testing.T) {
	// Codex asks about an answer Grok wrote: neither OpenAI nor xAI reviews.
	r := newMCPRig(t, "codex-mcp-client", mcpServeFlags{})
	text, isErr := r.tool("second_opinion", map[string]any{"question": "q", "answer": "a", "not_vendor": "xai"})
	if isErr || !strings.Contains(text, "hello there") {
		t.Fatalf("%v %s", isErr, text)
	}
	if got := r.clisRun(); len(got) != 1 || got[0] != "claude" {
		t.Errorf("the review ran on %v", got)
	}
	// OpenCode runs many makers' models: with not_vendor it may ask.
	o := newMCPRig(t, "opencode", mcpServeFlags{})
	if text, isErr := o.tool("second_opinion", map[string]any{"question": "q", "answer": "a", "not_vendor": "openai"}); isErr {
		t.Errorf("opencode with not_vendor: %s", text)
	}
}

func TestNotVendorMakerKnowsEachMakersModels(t *testing.T) {
	for in, want := range map[string]string{"alibaba": "alibaba", "qwen3-coder-plus": "alibaba", "Qwen/QwQ-32B": "alibaba", "kimi-k2": "moonshot", "gemma-3": "google", "claude-fable-5-2": "anthropic", "gpt-5.2": "openai", "grok-4": "xai"} {
		if got, ok := notVendorMaker(in); !ok || got != want {
			t.Errorf("%s: %q %v", in, got, ok)
		}
	}
	if _, ok := notVendorMaker("llama-4"); ok {
		t.Error("llama is no maker AFK knows")
	}
}

func TestMCPServeRunWithoutWaitingGivesAnIDForRunResult(t *testing.T) {
	r := newMCPRig(t, "hermes-agent", mcpServeFlags{mode: "read-only", dir: t.TempDir(), limits: apikey.Limits{Concurrent: 1}})
	text, isErr := r.tool("run", map[string]any{"prompt": "say hi", "wait": false})
	if isErr || !strings.HasPrefix(text, "Started run mcp-") {
		t.Fatalf("run: %v %s", isErr, text)
	}
	id := strings.TrimSuffix(strings.Fields(text)[2], ".")
	text, isErr = r.tool("run_result", map[string]any{"id": id, "wait_s": 10})
	if isErr || !strings.Contains(text, "hello there") {
		t.Fatalf("run_result: %v %s", isErr, text)
	}
	// The run gave its slot back when it ended: another may start.
	if text, isErr := r.tool("run", map[string]any{"prompt": "again"}); isErr {
		t.Errorf("the slot was kept: %s", text)
	}
	if text, isErr := r.tool("run_result", map[string]any{"id": "mcp-nosuch"}); !isErr || !strings.Contains(text, "no run") {
		t.Errorf("unknown id: %v %s", isErr, text)
	}
	if text, isErr := r.tool("run_result", map[string]any{"id": id, "wait_s": 9999}); !isErr || !strings.Contains(text, "wait_s") {
		t.Errorf("wait_s too long: %v %s", isErr, text)
	}
}

func TestMCPServeAFailedRunWithoutWaitingSaysSo(t *testing.T) {
	r := newMCPRig(t, "claude-code", mcpServeFlags{})
	text, _ := r.tool("run", map[string]any{"prompt": "PLEASE-FAIL", "wait": false})
	id := strings.TrimSuffix(strings.Fields(text)[2], ".")
	if text, isErr := r.tool("run_result", map[string]any{"id": id, "wait_s": 10}); !isErr {
		t.Errorf("a failed run is not an error: %s", text)
	}
}

func TestMCPJobsKeepTheLastThatEnded(t *testing.T) {
	js := newMCPJobs()
	var first string
	for i := 0; i < mcpKeepJobs+1; i++ {
		id := js.start(context.Background(), func(context.Context, *mcpJob) (serve.Outcome, bool) { return serve.Outcome{OK: true}, true }, func(bool) {}, "", "")
		if i == 0 {
			first = id
		}
		j, _ := js.get(id)
		<-j.done
		js.mu.Lock()
		n := len(js.ended)
		latest := n > 0 && js.ended[n-1] == id
		js.mu.Unlock()
		if n != min(i+1, mcpKeepJobs) || !latest {
			t.Fatalf("completion published before history update at job %d", i)
		}
	}
	if _, ok := js.get(first); ok {
		t.Error("the oldest ended run is still kept")
	}
}

func TestMCPJobsStopWithTheServer(t *testing.T) {
	js := newMCPJobs()
	life, end := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	released := false
	js.start(life, func(ctx context.Context, _ *mcpJob) (serve.Outcome, bool) {
		<-ctx.Done()
		close(stopped)
		return serve.Outcome{}, true
	}, func(bool) { released = true }, "", "")
	if js.wait(20 * time.Millisecond) {
		t.Fatal("wait said a running job had ended")
	}
	end()
	if !js.wait(5 * time.Second) {
		t.Fatal("the job didn't end when the server's life did")
	}
	select {
	case <-stopped:
	default:
		t.Error("the run's context wasn't cancelled")
	}
	if !released {
		t.Error("the run's limit slot wasn't given back")
	}
}
