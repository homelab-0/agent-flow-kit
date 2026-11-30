package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type fake struct {
	prompts chan string
	block   chan struct{}
}

func (f *fake) NewSession(_ context.Context, cwd string) (string, []Mode, string, error) {
	return "s1", []Mode{{ID: "a", Name: "A"}}, "a", nil
}

func (f *fake) SetMode(id, mode string) error {
	if mode != "a" {
		return &Error{Code: CodeInvalidParams, Message: "no"}
	}
	return nil
}

func (f *fake) Prompt(ctx context.Context, id, prompt string, send func(Update)) (Turn, error) {
	if f.prompts != nil {
		f.prompts <- prompt
	}
	send(Update{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "hi"}})
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return Turn{}, errors.New("stopped")
		}
	}
	if prompt == "fail" {
		return Turn{}, errors.New("it broke")
	}
	if prompt == "count" {
		return Turn{StopReason: "end_turn", Usage: &Usage{Input: 10, Output: 5}}, nil
	}
	return Turn{StopReason: "end_turn"}, nil
}

func start(t *testing.T, a Agent) (io.Writer, *bufio.Scanner) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &Server{Name: "t", Version: "1", Agent: a}
	done := make(chan struct{})
	go func() { s.Run(context.Background(), inR, outW); outW.Close(); close(done) }()
	t.Cleanup(func() { inW.Close(); outR.Close(); <-done })
	return inW, bufio.NewScanner(outR)
}

func send(t *testing.T, w io.Writer, line string) {
	t.Helper()
	if _, err := io.WriteString(w, line+"\n"); err != nil {
		t.Fatal(err)
	}
}

// answer reads up to the answer to id, skipping notifications.
func answer(t *testing.T, sc *bufio.Scanner, id float64) map[string]any {
	t.Helper()
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("%s: %v", sc.Text(), err)
		}
		if m["id"] == id {
			return m
		}
	}
	t.Fatal("closed")
	return nil
}

func ready(t *testing.T, w io.Writer, sc *bufio.Scanner) {
	t.Helper()
	send(t, w, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}`)
	answer(t, sc, 1)
	send(t, w, `{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":"/tmp","mcpServers":[]}}`)
	if m := answer(t, sc, 2); m["result"] == nil {
		t.Fatalf("session/new: %v", m)
	}
}

func TestAPromptStreamsAndEnds(t *testing.T) {
	w, sc := start(t, &fake{})
	ready(t, w, sc)
	send(t, w, `{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"x"}]}}`)
	if !sc.Scan() || !strings.Contains(sc.Text(), `"session/update"`) || !strings.Contains(sc.Text(), `"sessionId":"s1"`) {
		t.Fatalf("no update first: %s", sc.Text())
	}
	if m := answer(t, sc, 3); m["result"].(map[string]any)["stopReason"] != "end_turn" {
		t.Errorf("prompt: %v", m)
	}
	send(t, w, `{"jsonrpc":"2.0","id":4,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"fail"}]}}`)
	if m := answer(t, sc, 4); m["error"] == nil {
		t.Errorf("a failed prompt: %v", m)
	}
	send(t, w, `{"jsonrpc":"2.0","id":5,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"image","data":"x","mimeType":"image/png"}]}}`)
	if m := answer(t, sc, 5); m["error"].(map[string]any)["code"] != float64(CodeInvalidParams) {
		t.Errorf("an image: %v", m)
	}
	send(t, w, `{"jsonrpc":"2.0","id":6,"method":"session/set_mode","params":{"sessionId":"s1","modeId":"b"}}`)
	if m := answer(t, sc, 6); m["error"] == nil {
		t.Errorf("a bad mode: %v", m)
	}
	send(t, w, `{"jsonrpc":"2.0","id":7,"method":"session/load","params":{}}`)
	if m := answer(t, sc, 7); m["error"].(map[string]any)["code"] != float64(CodeNoMethod) {
		t.Errorf("session/load: %v", m)
	}
}

func TestACancelledPromptAnswersCancelled(t *testing.T) {
	f := &fake{prompts: make(chan string, 1), block: make(chan struct{})}
	w, sc := start(t, f)
	ready(t, w, sc)
	send(t, w, `{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"x"}]}}`)
	<-f.prompts
	// A second prompt in the same session while the first runs is refused.
	send(t, w, `{"jsonrpc":"2.0","id":4,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"y"}]}}`)
	if m := answer(t, sc, 4); m["error"] == nil {
		t.Errorf("a second prompt: %v", m)
	}
	send(t, w, `{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"s1"}}`)
	done := make(chan map[string]any)
	go func() { done <- answer(t, sc, 3) }()
	select {
	case m := <-done:
		if m["result"].(map[string]any)["stopReason"] != "cancelled" {
			t.Errorf("cancelled prompt: %v", m)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the cancelled prompt never answered")
	}
}

func TestPromptText(t *testing.T) {
	raw := func(s ...string) []json.RawMessage {
		var out []json.RawMessage
		for _, x := range s {
			out = append(out, json.RawMessage(x))
		}
		return out
	}
	got, err := PromptText(raw(`{"type":"text","text":"look at"}`, `{"type":"resource_link","name":"a","uri":"file:///p/a.go"}`,
		`{"type":"resource","resource":{"uri":"file:///p/b.go#L1:2","text":"package b\n"}}`))
	if err != nil || got != "look at\n@/p/a.go\n<file path=\"/p/b.go\" lines=\"L1:2\">\npackage b\n</file>" {
		t.Errorf("%q %v", got, err)
	}
	got, err = PromptText(raw(`{"type":"text","text":"one"}`, `{"type":"text","text":"two"}`, `{"type":"resource_link","name":"a","uri":"file:///My%20Project/a.go#L10"}`))
	if err != nil || got != "one\ntwo\n@/My Project/a.go" {
		t.Errorf("%q %v", got, err)
	}
	for _, bad := range [][]json.RawMessage{raw(`{"type":"audio"}`), raw(`{"type":"text","text":"  "}`), raw(`{"type":"resource","resource":{"uri":"x","blob":"AA=="}}`)} {
		if _, err := PromptText(bad); err == nil {
			t.Errorf("%s was taken", bad[0])
		}
	}
}

func TestBadMessages(t *testing.T) {
	w, sc := start(t, &fake{})
	for i, line := range []string{`not json`, `[1]`, `null`, `{"jsonrpc":"2.0","id":null,"method":"initialize"}`} {
		send(t, w, line)
		if !sc.Scan() || !strings.Contains(sc.Text(), `"error"`) {
			t.Errorf("%d %s: %s", i, line, sc.Text())
		}
	}
}

// configurable is a fake whose sessions have a route option.
type configurable struct {
	fake
	route string
}

func (c *configurable) opts() []ConfigOption {
	return []ConfigOption{{ID: "route", Name: "Route", Category: "model", Type: "select", CurrentValue: c.route,
		Options: []ChoiceGroup{{Group: "afk", Name: "AFK", Options: []Choice{{Value: "afk/auto", Name: "AFK picks"}, {Value: "claude", Name: "Claude"}}}}}}
}

func (c *configurable) ConfigOptions(context.Context, string) ([]ConfigOption, error) {
	return c.opts(), nil
}

func (c *configurable) SetConfigOption(_ context.Context, id, configID, value string) ([]ConfigOption, error) {
	if configID != "route" || (value != "afk/auto" && value != "claude") {
		return nil, &Error{Code: CodeInvalidParams, Message: "no such choice"}
	}
	c.route = value
	return c.opts(), nil
}

func TestConfigOptions(t *testing.T) {
	w, sc := start(t, &configurable{route: "afk/auto"})
	send(t, w, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}`)
	answer(t, sc, 1)
	send(t, w, `{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":"/tmp","mcpServers":[]}}`)
	res := answer(t, sc, 2)["result"].(map[string]any)
	opts, _ := res["configOptions"].([]any)
	if len(opts) != 1 || opts[0].(map[string]any)["category"] != "model" || opts[0].(map[string]any)["currentValue"] != "afk/auto" {
		t.Fatalf("configOptions: %v", res)
	}
	send(t, w, `{"jsonrpc":"2.0","id":3,"method":"session/set_config_option","params":{"sessionId":"s1","configId":"route","value":"claude"}}`)
	m := answer(t, sc, 3)
	opts, _ = m["result"].(map[string]any)["configOptions"].([]any)
	if len(opts) != 1 || opts[0].(map[string]any)["currentValue"] != "claude" {
		t.Errorf("set: %v", m)
	}
	send(t, w, `{"jsonrpc":"2.0","id":4,"method":"session/set_config_option","params":{"sessionId":"s1","configId":"route","value":"nope"}}`)
	if m := answer(t, sc, 4); m["error"] == nil {
		t.Errorf("a choice that isn't one: %v", m)
	}
	send(t, w, `{"jsonrpc":"2.0","id":5,"method":"session/set_config_option","params":{"sessionId":"s1","configId":"route","value":true}}`)
	if m := answer(t, sc, 5); m["error"] == nil {
		t.Errorf("a value that isn't a string: %v", m)
	}
	send(t, w, `{"jsonrpc":"2.0","id":6,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"count"}]}}`)
	u, _ := answer(t, sc, 6)["result"].(map[string]any)["usage"].(map[string]any)
	if u["inputTokens"] != float64(10) || u["outputTokens"] != float64(5) || u["totalTokens"] != float64(15) {
		t.Errorf("usage: %v", u)
	}
}

func TestNoOptionsWithoutAConfigurer(t *testing.T) {
	w, sc := start(t, &fake{})
	ready(t, w, sc)
	send(t, w, `{"jsonrpc":"2.0","id":3,"method":"session/set_config_option","params":{"sessionId":"s1","configId":"route","value":"x"}}`)
	if m := answer(t, sc, 3); m["error"].(map[string]any)["code"] != float64(CodeNoMethod) {
		t.Errorf("%v", m)
	}
	send(t, w, `{"jsonrpc":"2.0","id":4,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"x"}]}}`)
	if m := answer(t, sc, 4); m["result"].(map[string]any)["usage"] != nil {
		t.Errorf("usage with none reported: %v", m)
	}
}
