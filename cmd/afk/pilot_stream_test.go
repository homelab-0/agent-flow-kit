package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/launch"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func TestPilotConversationStreamsBeforeExit(t *testing.T) {
	_, c := newStubCore(t)
	c.NoTerminal, c.Headless = true, nil
	c.Installed = func(h string) bool { return h == "claude" }
	path := filepath.Join(c.Home, "bin", "claude")
	version, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture can't finish until emit receives the first piece. Waiting
	// for process exit to decode stdout would deadlock until the timeout.
	body := "#!/bin/sh\nif [ \"$1\" = --version ]; then\n" + string(version) + "\nexit 0\nfi\n" + `
case " $* " in *' --include-partial-messages '*) ;; *) exit 1 ;; esac
echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","text":"private"}}}'
echo '{"type":"stream_event","parent_tool_use_id":"sub","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"subagent"}}}'
echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"one"}}}'
while [ ! -f "$0.continue" ]; do sleep 0.01; done
echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":" two"}}}'
echo '{"type":"assistant","message":{"content":[{"type":"text","text":"one two"}]}}'
echo '{"type":"result","is_error":false,"result":"one two three"}'
`
	if err := os.WriteFile(path, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var pieces []string
	offer, err := pilotConversationReview(ctx, c, "count", "count", false, func(s string) {
		pieces = append(pieces, s)
		if s == "one" {
			if err := os.WriteFile(path+".continue", nil, 0600); err != nil {
				t.Error(err)
				cancel()
			}
		}
	})
	if err != nil || len(pieces) != 0 {
		t.Fatal(err, pieces)
	}
	answer, err := offer.Run(ctx)
	if err != nil || answer != "one two three" || !slices.Equal(pieces, []string{"one", " two"}) {
		t.Fatal(answer, err, pieces)
	}
}

func TestPilotConversationRoutesCurrentOnly(t *testing.T) {
	rig, c := newStubCore(t)
	c.Installed = func(h string) bool { return h == "claude" || h == "codex" }
	c.CodexLogin = func(context.Context) string { return "chatgpt" }
	if err := os.MkdirAll(filepath.Join(c.Home, ".config", "afk"), 0700); err != nil {
		t.Fatal(err)
	}
	setConfig(t, c.Home, `[[route.rule]]
name = "research on codex"
task = ["research"]
use = ["codex"]
[[route.rule]]
name = "security and quick on claude"
task = ["security", "quick"]
use = ["claude"]
`)
	log := &alertHookLog{}
	c.Hooks = log
	const current = "Explain a function"
	const prompt = "Previous: security review of private-note\nUser: " + current + "\n"
	run := c.Headless
	c.Headless = func(ctx context.Context, argv, env []string, dir string) ([]byte, []byte, int) {
		out, _, code := run(ctx, argv, env, dir)
		extra := `{"type":"item.started","item":{"type":"agent_message","text":"pending"}}
{"type":"item.completed","item":{"type":"reasoning","text":"thinking"}}
{"type":"item.completed","item":{"type":"command_execution","command":"secret","aggregated_output":"tool output"}}
{"type":"warning","message":"warning"}
`
		return append([]byte(extra), out...), []byte("diagnostic"), code
	}
	var pieces []string
	offer, err := pilotConversationReview(t.Context(), c, current, prompt, false, func(s string) { pieces = append(pieces, s) })
	if err != nil || offer.Harness != "codex" || len(rig.ran) != 0 || len(pieces) != 0 || len(log.evs) != 0 {
		t.Fatal("review", offer.Harness, err, rig.ran, pieces, log.evs)
	}
	answer, err := offer.Run(t.Context())
	if err != nil || answer != "hello there" || !slices.Equal(pieces, []string{answer}) {
		t.Fatal(answer, err, pieces)
	}
	if _, err := offer.Run(t.Context()); err == nil || len(rig.ran) != 1 || len(pieces) != 1 {
		t.Fatal("reused approval", err, rig.ran, pieces)
	}
	if !slices.Contains(rig.ran[0], prompt) || !slices.Contains(rig.ran[0], "--ignore-user-config") {
		t.Fatal(rig.ran)
	}
	// The record holds the preview pick. The hook sees the launch decision.
	records := runrec.Load(runrec.DirFor(c.Home, c.Getenv), time.Time{})
	if len(records) != 1 || records[0].Where != "pilot" || records[0].Route.TaskClass != "research" || records[0].Session != "" {
		t.Fatal(records)
	}
	if len(log.evs) != 3 || log.evs[1].Event != "run.start" || log.evs[1].Task != "research" || log.evs[1].Mode != "answer" {
		t.Fatal(log.evs)
	}
	data, err := json.Marshal([]any{records, log.evs})
	if err != nil || strings.Contains(string(data), "private-note") || strings.Contains(string(data), answer) {
		t.Fatal("private conversation in hooks or records", err)
	}
}

func TestPilotConversationFinalOnly(t *testing.T) {
	_, c := newStubCore(t)
	c.Installed = func(h string) bool { return h == "claude" }
	c.Headless = func(context.Context, []string, []string, string) ([]byte, []byte, int) {
		return []byte(said("claude", "final answer")), nil, 0
	}
	offer, err := pilotConversationReview(t.Context(), c, "hi", "hi", false, func(s string) {
		t.Errorf("unexpected partial answer %q", s)
	})
	if err != nil {
		t.Fatal(err)
	}
	if answer, err := offer.Run(t.Context()); err != nil || answer != "final answer" {
		t.Fatal(answer, err)
	}
}

func TestPilotConversationRejectsIncompleteStreams(t *testing.T) {
	const thinking = `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"private"}}}`
	const partial = `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"partial"}}}`
	for _, tc := range []struct{ name, harness, stdout string }{
		{"missing result", "claude", thinking + "\n" + partial},
		{"mixed diagnostic", "claude", "private\n" + `{"type":"result","is_error":true,"result":"failed"}`},
		{"error subtype", "claude", `{"type":"result","is_error":false,"subtype":"error_during_execution","result":"private"}`},
		{"subagent", "claude", `{"type":"result","is_error":false,"parent_tool_use_id":"nested","result":"private"}`},
		{"missing completion", "codex", `{"type":"item.completed","item":{"type":"agent_message","text":"partial"}}`},
		{"wrong kind", "codex", `{"type":"result","is_error":false,"result":"private"}`},
		{"two turns", "codex", `{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","text":"partial"}}
{"type":"turn.started"}
{"type":"turn.completed"}`},
		{"failed item", "codex", `{"type":"item.completed","item":{"type":"agent_message","text":"private","status":"failed"}}
{"type":"turn.completed"}`},
		{"after failure", "codex", `{"type":"turn.failed"}
{"type":"item.completed","item":{"type":"agent_message","text":"private"}}`},
		{"after completion", "codex", `{"type":"turn.completed"}
{"type":"item.completed","item":{"type":"agent_message","text":"private"}}`},
		{"duplicate error", "claude", `{"type":"result","is_error":true,"is_error":false,"result":"private"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, c := newStubCore(t)
			c.Installed = func(name string) bool { return name == tc.harness }
			c.CodexLogin = func(context.Context) string { return "chatgpt" }
			c.Headless = func(context.Context, []string, []string, string) ([]byte, []byte, int) {
				return []byte(tc.stdout), nil, 0
			}
			offer, err := pilotConversationReview(t.Context(), c, "hi", "hi", false, func(part string) {
				if part != "partial" {
					t.Errorf("unexpected output %q", part)
				}
			})
			if err != nil || offer.Harness != tc.harness {
				t.Fatal(err, offer.Harness)
			}
			if answer, err := offer.Run(t.Context()); err == nil || answer != "" {
				t.Fatal("invalid result could reach history", answer, err)
			}
		})
	}
}

func TestPilotRedactedParents(t *testing.T) {
	for _, tc := range []struct{ parent, want string }{
		{`"parent_tool_use_id":"sub"`, "public"},
		{`"PARENT_TOOL_USE_ID":"sub"`, "public"},
		{`"parent_tool_use_id":42`, ""},
		{`"parent_tool_use_id":false`, ""},
	} {
		for _, redacted := range []bool{false, true} {
			var l *launch.LineRedactor
			if redacted {
				l = launch.NewRedactor([]string{"synthetic-token-0123456789"}).Lines()
			}
			var text strings.Builder
			r := engine.Route{Harness: "claude"}
			emit := pilotAnswerLines(t.Context(), r, func(s string) { text.WriteString(s) })
			for _, line := range []string{
				`{"type":"stream_event",` + tc.parent + `,"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"private"}}}`,
				`{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"public"}}}`,
			} {
				for _, b := range l.Line([]byte(line)) {
					emit(r, b)
				}
			}
			for _, b := range l.Flush() {
				emit(r, b)
			}
			if text.String() != tc.want {
				t.Fatalf("parent %s redaction %v got %q, want %q", tc.parent, redacted, text.String(), tc.want)
			}
		}
	}
}

func TestPilotPlainQuotaSignal(t *testing.T) {
	_, c := newStubCore(t)
	c.Installed = func(name string) bool { return name == "claude" }
	c.Headless = func(context.Context, []string, []string, string) ([]byte, []byte, int) {
		return []byte("HTTP 429 Too Many Requests private-marker\n"), nil, 1
	}
	offer, err := pilotReview(c)(t.Context(), "hi", false)
	if err != nil {
		t.Fatal(err)
	}
	if answer, err := offer.Run(t.Context()); answer != "" || err == nil || strings.Contains(err.Error(), "private-marker") {
		t.Fatal(answer, err)
	}
	signals, err := os.ReadFile(c.Getenv("AFK_ROUTER_SIGNALS_FILE"))
	if err != nil || !strings.Contains(string(signals), "quota") || strings.Contains(string(signals), "private-marker") {
		t.Fatal(string(signals), err)
	}
}

func TestPilotConversationCancellation(t *testing.T) {
	rig, c := newStubCore(t)
	c.Installed = func(h string) bool { return h == "claude" }
	run := c.Headless
	c.Headless = func(ctx context.Context, argv, env []string, dir string) ([]byte, []byte, int) {
		out, _, code := run(ctx, argv, env, dir)
		const delta = `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"piece"}}}` + "\n"
		return append([]byte(delta+delta), out...), nil, code
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if offer, err := pilotConversationReview(ctx, c, "hi", "hi", false, nil); !errors.Is(err, context.Canceled) || offer.Run != nil {
		t.Fatal("cancelled review", err)
	}
	for _, during := range []bool{false, true} {
		var pieces []string
		ctx, stop := context.WithCancel(t.Context())
		offer, err := pilotConversationReview(t.Context(), c, "hi", "hi", false, func(s string) {
			pieces = append(pieces, s)
			stop()
		})
		if err != nil {
			stop()
			t.Fatal(err)
		}
		want := 1
		if !during {
			stop()
			want = 0
		}
		answer, err := offer.Run(ctx)
		stop()
		if !errors.Is(err, context.Canceled) || answer != "" || len(pieces) != want || len(rig.ran) != want {
			t.Fatal("cancelled run", answer, err, pieces, rig.ran)
		}
		if _, err := offer.Run(t.Context()); err == nil || len(rig.ran) != want {
			t.Fatal("retried cancelled offer", err)
		}
	}
}

func TestPilotConversationRevalidates(t *testing.T) {
	for _, change := range []string{"route", "quota", "login", "policy"} {
		t.Run(change, func(t *testing.T) {
			rig, c := newStubCore(t)
			exclude, login := "", "chatgpt"
			c.Installed = func(h string) bool { return h != exclude && (h == "codex" || h == "claude" && change != "login") }
			c.CodexLogin = func(context.Context) string { return login }
			emit := func(s string) { t.Errorf("unexpected output %q", s) }
			if offer, err := pilotConversationReview(t.Context(), c, "hi", "hi", true, emit); err == nil || offer.Run != nil {
				t.Fatal("remote route offered as local")
			}
			offer, err := pilotConversationReview(t.Context(), c, "hi", "history\nhi", false, emit)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "route":
				exclude = offer.Harness
			case "quota":
				pool := map[string]string{"codex": "openai-plus", "claude": "anthropic-max"}[offer.Harness]
				if err := router.MarkPoolDegraded(c.Getenv("AFK_ROUTER_SIGNALS_FILE"), pool, "quota exhausted", c.Now()); err != nil {
					t.Fatal(err)
				}
			case "login":
				login = "apikey"
			case "policy":
				if err := os.MkdirAll(filepath.Join(c.Home, ".config", "afk"), 0700); err != nil {
					t.Fatal(err)
				}
				setConfig(t, c.Home, "[[route.rule]]\nname = \"local only\"\nuse = [\"local\"]\n")
			}
			if _, err := offer.Run(t.Context()); err == nil || len(rig.ran) != 0 {
				t.Fatal("unexpected launch", err, rig.ran)
			}
		})
	}
}

func TestPilotConversationFailureConsumesApproval(t *testing.T) {
	rig, c := newStubCore(t)
	c.CodexLogin = func(context.Context) string { return "chatgpt" }
	run := c.Headless
	c.Headless = func(ctx context.Context, argv, env []string, dir string) ([]byte, []byte, int) {
		run(ctx, argv, env, dir)
		return []byte(`{"type":"result","is_error":true,"result":"429 rate limit exceeded"}`), nil, 1
	}
	offer, err := pilotConversationReview(t.Context(), c, "hi", "hi", false, func(s string) {
		t.Errorf("emitted diagnostic %q", s)
	})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if answer, err := offer.Run(t.Context()); err == nil || answer != "" {
				t.Error(answer, err)
			}
		})
	}
	wg.Wait()
	if len(rig.ran) != 1 {
		t.Fatal("expected one attempt", rig.ran)
	}
}
