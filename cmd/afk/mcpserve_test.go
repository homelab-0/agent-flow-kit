package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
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
)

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
			switch filepath.Base(argv[0]) {
			case "codex":
				return []byte(`{"type":"item.completed","item":{"id":"i","type":"agent_message","text":"hello there"}}` + "\n"), nil, 0
			case "grok":
				return []byte("hello there\n"), nil, 0
			}
			return []byte(`{"type":"result","is_error":false,"result":"hello there"}` + "\n"), nil, 0
		},
	}
	if f.limits == (apikey.Limits{}) && f.mode == "" {
		f.limits = apikey.DefaultLimits(apikey.KindRouter)
	}
	if f.mode == "" {
		f.mode, f.dir = "read-only", t.TempDir()
	}
	s := newMCPServer(c, f, r.runs, "", filepath.Join(home, "markers"), 0)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	r.in = inW
	r.out = bufio.NewScanner(outR)
	r.out.Buffer(make([]byte, 1<<20), 16<<20)
	done := make(chan struct{})
	go func() { s.server().Run(context.Background(), inR, outW); outW.Close(); close(done) }()
	t.Cleanup(func() { inW.Close(); <-done })
	r.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "clientInfo": map[string]any{"name": client, "version": "1"}, "capabilities": map[string]any{}})
	return r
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
	if strings.Join(names, ",") != "route,run,usage,second_opinion" {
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
	t.Setenv(mcpNestedEnv, "1")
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
	if askerOf("grok", "claude-code") != "grok" {
		t.Error("--from doesn't win")
	}
}

func TestParseMCPServe(t *testing.T) {
	dir := t.TempDir()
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
// can't loop: an ancestor with a run going says so.
func TestNestedRunSeenFromAnAncestor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no ps")
	}
	markers := t.TempDir()
	none := func(string) string { return "" }
	if why := nestedRun(none, markers, 0); why != "" {
		t.Fatalf("nested with no marker: %s", why)
	}
	// Under afk serve: its process is an ancestor.
	if why := nestedRun(none, markers, os.Getppid()); !strings.Contains(why, "afk serve") {
		t.Errorf("under afk serve: %q", why)
	}
	served := func(k string) string {
		if k == mcpServedEnv {
			return "1"
		}
		return ""
	}
	if why := nestedRun(served, markers, 0); !strings.Contains(why, "afk serve") {
		t.Errorf("with %s: %q", mcpServedEnv, why)
	}
	os.WriteFile(filepath.Join(markers, strconv.Itoa(os.Getppid())), nil, 0o600)
	if nestedRun(none, markers, 0) == "" {
		t.Error("the parent's run marker isn't seen")
	}
}
