package serve

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
)

// oldDecoder is the decoder afk serve had of its own before it read the
// session stream (0.5.0), kept here so the stream a caller is sent can be
// compared with what it was.
type oldDecoder struct {
	format     string
	wrote, gap bool
	usage      *Usage
}

func (d *oldDecoder) line(b []byte) string {
	switch d.format {
	case "claude-events":
		return d.claude(b)
	case "codex-items":
		return d.codex(b)
	}
	return ""
}

func (d *oldDecoder) text(s string) string {
	if s == "" {
		return ""
	}
	if d.gap && d.wrote {
		s = "\n\n" + s
	}
	d.gap, d.wrote = false, true
	return s
}

func (d *oldDecoder) claude(b []byte) string {
	var ev struct {
		Type   string  `json:"type"`
		Parent *string `json:"parent_tool_use_id"`
		Event  struct {
			Type  string `json:"type"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		} `json:"event"`
		Usage *struct {
			Input       int `json:"input_tokens"`
			CacheCreate int `json:"cache_creation_input_tokens"`
			CacheRead   int `json:"cache_read_input_tokens"`
			Output      int `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &ev) != nil {
		return ""
	}
	switch ev.Type {
	case "result":
		if u := ev.Usage; u != nil {
			d.usage = &Usage{Input: u.Input + u.CacheCreate + u.CacheRead, Output: u.Output}
		}
	case "stream_event":
		if ev.Parent != nil && *ev.Parent != "" {
			return ""
		}
		switch ev.Event.Type {
		case "message_start":
			d.gap = true
		case "content_block_delta":
			if ev.Event.Delta.Type == "text_delta" {
				return d.text(ev.Event.Delta.Text)
			}
		}
	}
	return ""
}

func (d *oldDecoder) codex(b []byte) string {
	var ev struct {
		Type string `json:"type"`
		Item struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"item"`
		Usage *struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &ev) != nil {
		return ""
	}
	switch ev.Type {
	case "turn.completed":
		if u := ev.Usage; u != nil {
			if d.usage == nil {
				d.usage = &Usage{}
			}
			d.usage.Input += u.Input
			d.usage.Output += u.Output
		}
	case "item.completed":
		if ev.Item.Type == "agent_message" {
			d.gap = true
			return d.text(ev.Item.Text)
		}
	}
	return ""
}

// A Claude Code run that hits a limit (or a sign-in or API error) before
// the model writes anything prints the error as a whole assistant message
// with no stream_event before it, then an error result.
const claudeLimit = `{"type":"system","subtype":"init","session_id":"abcd-1234"}
{"type":"assistant","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"You've hit your limit · resets 3pm"}]},"parent_tool_use_id":null,"session_id":"abcd-1234","error":"rate_limit"}
{"type":"result","subtype":"success","is_error":true,"result":"You've hit your limit · resets 3pm","session_id":"abcd-1234"}
`

var sameStreams = map[string][2]string{
	"claude stream":            {"claude-events", claudeStream},
	"claude limit, no deltas":  {"claude-events", claudeLimit},
	"claude whole then deltas": {"claude-events", `{"type":"assistant","message":{"content":[{"type":"text","text":"whole"}]}}` + "\n" + claudeStream},
	"claude tools": {"claude-events", `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t","name":"Read","input":{"file_path":"a"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t"}]}}
{"type":"stream_event","event":{"type":"message_start"}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"a"}}}
{"type":"stream_event","event":{"type":"message_start"}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"b"}}}
not json
{"type":"result","is_error":true,"result":"x","usage":{"input_tokens":1,"output_tokens":2}}` + "\r"},
	"codex": {"codex-items", `{"type":"thread.started","thread_id":"0199a213-81c0"}
{"type":"item.started","item":{"id":"i0","type":"agent_message","text":"early"}}
{"type":"item.completed","item":{"id":"i1","type":"command_execution","command":"ls","exit_code":1}}
{"type":"item.completed","item":{"id":"i2","type":"agent_message","text":"one"}}
{"type":"turn.completed","usage":{"input_tokens":5,"output_tokens":2}}
{"type":"item.completed","item":{"id":"i3","type":"agent_message","text":""}}
{"type":"item.completed","item":{"id":"i4","type":"agent_message","text":"two"}}
{"type":"error","message":"boom"}
{"type":"turn.completed","usage":{"input_tokens":5,"output_tokens":2}}`},
	"unknown": {"", claudeStream},
}

// The text and the usage afk serve reads from a CLI's output are what they
// were before it shared its decoder with the TUI.
func TestTheServedStreamIsWhatItWas(t *testing.T) {
	for name, s := range sameStreams {
		old, now := &oldDecoder{format: s[0]}, &decoder{format: s[0]}
		for i, l := range strings.Split(s[1], "\n") {
			a, b := old.line([]byte(l)), now.line([]byte(l))
			if a != b {
				t.Errorf("%s, line %d: was %q, is now %q\n  %s", name, i+1, a, b, l)
			}
			if (old.usage == nil) != (now.usage == nil) || (old.usage != nil && *old.usage != *now.usage) {
				t.Errorf("%s, line %d: usage was %+v, is now %+v", name, i+1, old.usage, now.usage)
			}
		}
	}
}

// Claude Code's limit notice is not sent to a caller as the start of an
// answer: nothing was sent, so a key tied to that CLI is answered with the
// error, and a router key's call goes to the next route.
func TestAClaudeLimitIsNotStreamedAsTheAnswer(t *testing.T) {
	r := newRig(t, true)
	token := r.key(apikey.New{Name: "claude", Kind: apikey.KindHarness, Harness: "claude", Models: []string{"sonnet"}})
	r.answer = func([]string) ([]byte, []byte, int) { return []byte(claudeLimit), nil, 1 }
	resp, body := r.post("/v1/chat/completions", token, `{"model":"claude/sonnet","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode < 400 || strings.Contains(resp.Header.Get("Content-Type"), "event-stream") {
		t.Errorf("a limit hit before any answer: %d %s\n%s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}

	// A router key: the next route should take the call.
	r = newRig(t, true)
	token = r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	r.answer = func(argv []string) ([]byte, []byte, int) {
		if filepath.Base(argv[0]) == "claude" {
			return []byte(claudeLimit), nil, 1
		}
		return []byte(`{"type":"result","is_error":false,"result":"hello there"}` + "\n"), nil, 0
	}
	ev := events(t, r, "/v1/chat/completions", token, `{"model":"afk/auto","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	joined := strings.Join(ev, "\n")
	first := ""
	r.mu.Lock()
	if len(r.ran) > 0 {
		first = filepath.Base(r.ran[0][0])
	}
	n := len(r.ran)
	r.mu.Unlock()
	if first != "claude" {
		t.Skipf("the router picked %s first, so this says nothing", first)
	}
	if strings.Contains(joined, "hit your limit") || !strings.Contains(joined, "hello there") || n < 2 {
		t.Errorf("%d runs; the caller got:\n%s", n, joined)
	}
}
