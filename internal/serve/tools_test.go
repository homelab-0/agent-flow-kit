package serve

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

// toolCLI stands in for a CLI that calls the caller's tools: it finds the
// MCP config AFK gave it, writes the calls the way afk mcp tools does,
// prints the words it said first, and runs until AFK stops it.
func toolCLI(t *testing.T, calls ...string) func(ctx context.Context, argv []string) ([]byte, []byte, int) {
	return func(ctx context.Context, argv []string) ([]byte, []byte, int) {
		cfg := ""
		for i, a := range argv {
			if a == "--mcp-config" && i+1 < len(argv) {
				cfg = argv[i+1]
			}
		}
		if cfg == "" {
			return nil, []byte("no --mcp-config"), 1
		}
		var mc struct {
			MCPServers map[string]struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"mcpServers"`
		}
		b, err := os.ReadFile(cfg)
		if err != nil || json.Unmarshal(b, &mc) != nil {
			return nil, []byte("bad mcp config"), 1
		}
		srv := mc.MCPServers[toolServer]
		file := ""
		for i, a := range srv.Args {
			if a == "--calls" && i+1 < len(srv.Args) {
				file = srv.Args[i+1]
			}
		}
		f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			return nil, []byte(err.Error()), 1
		}
		for _, c := range calls {
			f.WriteString(c + "\n")
		}
		f.Close()
		<-ctx.Done()
		return []byte(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Let me look."}},"parent_tool_use_id":null}` + "\n"), nil, 143
	}
}

const withTools = `{"model":"afk/auto","tools":[{"type":"function","function":{"name":"lookup","description":"Look a word up","parameters":{"type":"object","properties":{"q":{"type":"string"}}}}}],
	"messages":[{"role":"user","content":"what is afk?"}]}`

func TestOpenAIToolCall(t *testing.T) {
	r := newRig(t, true)
	r.backend.Self = "/opt/afk/bin/afk"
	r.answerCtx = toolCLI(t, `{"name":"lookup","arguments":{"q":"afk"}}`)
	token := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	resp, body := r.post("/v1/chat/completions", token, withTools)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	var out struct {
		Choices []struct {
			Finish  string `json:"finish_reason"`
			Message struct {
				Content   *string
				ToolCalls []struct {
					ID, Type string
					Function struct{ Name, Arguments string }
				} `json:"tool_calls"`
			}
		}
		AFK struct{ Harness string }
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	c := out.Choices[0]
	if c.Finish != "tool_calls" || len(c.Message.ToolCalls) != 1 || out.AFK.Harness != "claude" {
		t.Fatalf("answer %s", body)
	}
	tc := c.Message.ToolCalls[0]
	if !strings.HasPrefix(tc.ID, "call_") || tc.Type != "function" || tc.Function.Name != "lookup" || tc.Function.Arguments != `{"q":"afk"}` {
		t.Errorf("call %+v", tc)
	}
	if c.Message.Content == nil || *c.Message.Content != "Let me look." {
		t.Errorf("the words before the call: %s", body)
	}
	argv, _ := r.lastRun()
	joined := strings.Join(argv, " ")
	for _, want := range []string{"--strict-mcp-config", "--allowedTools mcp__afk-tools", "--permission-mode dontAsk"} {
		if !strings.Contains(joined, want) {
			t.Errorf("argv %q lacks %q", joined, want)
		}
	}
	if r.runCount() != 1 {
		t.Errorf("a call to the caller's tool went on to another route: %d runs", r.runCount())
	}
	// A call is an answer: the run finished, it wasn't stopped.
	if recs := runrec.LoadAll(r.runs, time.Time{}); len(recs) != 1 || recs[0].Exit != 0 || recs[0].Route.Harness != "claude" {
		t.Errorf("run record %+v", recs)
	}

	// The caller runs the tool and sends its result; the model answers.
	r.answerCtx = nil
	next := `{"model":"afk/auto","tools":[{"type":"function","function":{"name":"lookup"}}],"messages":[{"role":"user","content":"what is afk?"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"` + tc.ID + `","type":"function","function":{"name":"lookup","arguments":"{\"q\":\"afk\"}"}}]},
		{"role":"tool","tool_call_id":"` + tc.ID + `","content":"a router for agent CLIs"}]}`
	resp, body = r.post("/v1/chat/completions", token, next)
	if resp.StatusCode != 200 || !strings.Contains(body, `"finish_reason":"stop"`) || !strings.Contains(body, "hello there") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	argv, _ = r.lastRun()
	if p := strings.Join(argv, " "); !strings.Contains(p, "(result of call "+tc.ID+") a router for agent CLIs") {
		t.Errorf("the result isn't in the prompt: %q", p)
	}
}

func TestOneCallAtATime(t *testing.T) {
	r := newRig(t, true)
	r.backend.Self = "/opt/afk/bin/afk"
	r.answerCtx = toolCLI(t, `{"name":"lookup","arguments":{"q":"a"}}`, `{"name":"lookup","arguments":{"q":"b"}}`)
	token := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	_, body := r.post("/v1/chat/completions", token, withTools)
	if strings.Count(body, `"name":"lookup"`) != 2 {
		t.Errorf("two calls at once: %s", body)
	}
	_, body = r.post("/v1/chat/completions", token, strings.Replace(withTools, `"model":"afk/auto",`, `"model":"afk/auto","parallel_tool_calls":false,`, 1))
	if strings.Count(body, `"name":"lookup"`) != 1 {
		t.Errorf("parallel_tool_calls false: %s", body)
	}
}

func TestAnthropicToolCallStream(t *testing.T) {
	r := newRig(t, true)
	r.backend.Self = "/opt/afk/bin/afk"
	r.answerCtx = toolCLI(t, `{"name":"lookup","arguments":{"q":"afk"}}`)
	token := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	ev := events(t, r, "/v1/messages", token, `{"model":"afk/auto","max_tokens":100,"stream":true,
		"tools":[{"name":"lookup","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"what is afk?"}]}`)
	all := strings.Join(ev, "\n")
	for _, want := range []string{`"text":"Let me look."`, `"type":"tool_use"`, `"name":"lookup"`, `"partial_json":"{\"q\":\"afk\"}"`, `"stop_reason":"tool_use"`, `"index":1`} {
		if !strings.Contains(all, want) {
			t.Errorf("stream lacks %s:\n%s", want, all)
		}
	}
}

func TestAnthropicToolCall(t *testing.T) {
	r := newRig(t, true)
	r.backend.Self = "/opt/afk/bin/afk"
	r.answerCtx = toolCLI(t, `{"name":"lookup","arguments":null}`)
	token := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	resp, body := r.post("/v1/messages", token, `{"model":"afk/auto","max_tokens":100,
		"tools":[{"name":"lookup","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"what is afk?"}]}`)
	if resp.StatusCode != 200 || !strings.Contains(body, `"stop_reason":"tool_use"`) || !strings.Contains(body, `"input":{}`) || !strings.Contains(body, `"id":"toolu_`) {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
}

func TestToolsNeedACLIThatTakesThem(t *testing.T) {
	r := newRig(t, true)
	r.backend.Self = "/opt/afk/bin/afk"
	grok := r.key(apikey.New{Name: "grok", Kind: apikey.KindHarness, Harness: "grok"})
	resp, body := r.post("/v1/chat/completions", grok, strings.Replace(withTools, "afk/auto", "grok/grok-5", 1))
	if resp.StatusCode != 400 || !strings.Contains(body, "tools") {
		t.Errorf("grok with tools: %d %s", resp.StatusCode, body)
	}
	if r.runCount() != 0 {
		t.Error("a CLI ran")
	}
	// Without its own path, afk serve can't start the tools' MCP server.
	r.backend.Self = ""
	gw := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	if resp, body := r.post("/v1/chat/completions", gw, withTools); resp.StatusCode != 400 {
		t.Errorf("no Self: %d %s", resp.StatusCode, body)
	}
}

func TestUnreadableToolCallIsNotAnEmptyAnswer(t *testing.T) {
	r := newRig(t, true)
	r.backend.Self = "/opt/afk/bin/afk"
	r.answerCtx = toolCLI(t, `{"name":`)
	token := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	resp, body := r.post("/v1/chat/completions", token, withTools)
	if resp.StatusCode == 200 {
		t.Errorf("a call that can't be read came back as an answer: %s", body)
	}
}
