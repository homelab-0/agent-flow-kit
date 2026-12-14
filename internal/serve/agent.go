package serve

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

// AgentModel is deliberately absent from the CLI router's model list.
const AgentModel = "afk/agent"

// agentTarget reads the owner's config on each request. The gateway must
// enforce its own local-only upstream policy. A free label is an owner's
// assertion, not a guarantee about a service behind the endpoint.
func (b *CoreBackend) agentTarget() (config.Gateway, engine.Route, error) {
	s, err := b.Core.LoadSettings("")
	name, model := s.ServeAgentGateway, s.ServeAgentModel
	g, ok := s.Gateways[name]
	if err != nil || !ok || name == "" || !modelNameRE.MatchString(model) || strings.HasPrefix(model, "afk/") {
		return g, engine.Route{}, errors.New("configure serve.agent_gateway and serve.agent_model for afk/agent")
	}
	if g.Cost != "free" || (g.Models[model].Cost != "" && g.Models[model].Cost != "free") || !slices.Contains(g.Formats, "openai-chat") {
		return g, engine.Route{}, errors.New("afk/agent needs a free gateway and model with openai-chat enabled")
	}
	u, err := url.Parse(g.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Scheme != "https" && !router.IsLoopbackURL(g.URL)) {
		return g, engine.Route{}, errors.New("use an HTTPS gateway base URL or loopback HTTP without credentials, query or fragment")
	}
	return g, engine.Route{Harness: "direct", Model: model, GatewayName: name, LaunchClass: "direct-gateway", CostClass: "free"}, nil
}

// Only forward supported Chat Completions fields. In particular, a client
// cannot select a provider, pass custom credentials or supply fallback models.
// Keep messages and schemas as JSON, including IDs and parallel tool calls.
func agentRequest(body []byte, model string) ([]byte, bool, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return nil, false, errors.New("expected a JSON object")
	}
	for key := range fields {
		switch key {
		case "model", "messages", "tools", "tool_choice", "parallel_tool_calls", "stream", "stream_options", "temperature", "top_p", "max_tokens", "max_completion_tokens", "stop", "frequency_penalty", "presence_penalty", "seed", "response_format", "reasoning_effort", "n", "logprobs", "top_logprobs", "user":
		default:
			return nil, false, errors.New("unsupported Chat Completions field for afk/agent")
		}
	}
	var alias string
	if json.Unmarshal(fields["model"], &alias) != nil || alias != AgentModel {
		return nil, false, errors.New("an agent key requires model afk/agent")
	}
	var messages []struct {
		ToolCalls []json.RawMessage `json:"tool_calls"`
		ToolID    string            `json:"tool_call_id"`
		Audio     json.RawMessage   `json:"audio"`
		Role      string
		Content   json.RawMessage
	}
	if json.Unmarshal(fields["messages"], &messages) != nil || len(messages) == 0 {
		return nil, false, errors.New("messages must be a nonempty array")
	}
	for _, m := range messages {
		switch m.Role {
		case "system", "developer", "user", "assistant", "tool":
		default:
			return nil, false, errors.New("unsupported message role")
		}
		if len(m.Audio) > 0 && string(m.Audio) != "null" {
			return nil, false, errors.New("audio is unsupported")
		}
		if m.Role == "tool" && m.ToolID == "" {
			return nil, false, errors.New("tool results require tool_call_id")
		}
		if len(m.Content) == 0 || string(m.Content) == "null" {
			if m.Role != "assistant" || len(m.ToolCalls) == 0 {
				return nil, false, errors.New("missing message content")
			}
			continue
		}
		if m.Content[0] != '"' {
			var parts []struct {
				Type string
				Text *string
			}
			if json.Unmarshal(m.Content, &parts) != nil {
				return nil, false, errors.New("expected text message content")
			}
			for _, p := range parts {
				if p.Type != "text" || p.Text == nil {
					return nil, false, errors.New("afk/agent accepts text parts only")
				}
			}
		}
	}
	if raw, ok := fields["tools"]; ok {
		var tools []struct {
			Type     string
			Function *struct{ Name string }
		}
		if json.Unmarshal(raw, &tools) != nil {
			return nil, false, errors.New("expected a tools array")
		}
		for _, t := range tools {
			if t.Type != "function" || t.Function == nil || t.Function.Name == "" {
				return nil, false, errors.New("only named function tools are supported")
			}
		}
	}
	var stream bool
	if v, ok := fields["stream"]; ok && (string(v) == "null" || json.Unmarshal(v, &stream) != nil) {
		return nil, false, errors.New("stream must be boolean")
	}
	fields["model"], _ = json.Marshal(model)
	out, err := json.Marshal(fields)
	return out, stream, err
}

var agentClient = &http.Client{
	Timeout:       10 * time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s *Server) agent(w http.ResponseWriter, r *http.Request, k apikey.Key, body []byte, started time.Time) {
	var result Outcome
	defer func() { s.log(k.Name, AgentModel, result, started) }()
	fail := func(status int, kind, msg string) {
		result.Status, result.Kind, result.Error = status, kind, msg
		openAI{}.fail(w, result)
	}
	b, ok := s.Backend.(*CoreBackend)
	if !ok {
		fail(503, KindOverloaded, "direct inference unavailable")
		return
	}
	g, route, err := b.agentTarget()
	if err != nil {
		fail(503, KindOverloaded, err.Error())
		return
	}
	data, stream, err := agentRequest(body, route.Model)
	if err != nil {
		fail(400, KindInvalid, err.Error())
		return
	}
	release, denied := s.Limiter.Acquire(k)
	if denied != nil {
		result.RetryAfter = denied.RetryAfter
		fail(429, KindRateLimit, denied.Error())
		return
	}
	defer release()
	ctx := r.Context()
	secret, err := b.Core.DirectGatewayKey(ctx, g)
	if err != nil || apikey.LooksLikeKey(secret) {
		fail(503, KindUpstream, "gateway credential unavailable or invalid")
		return
	}
	up, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(g.URL, "/")+"/v1/chat/completions", bytes.NewReader(data))
	if err != nil {
		fail(503, KindUpstream, "invalid gateway address")
		return
	}
	up.Header.Set("Content-Type", "application/json")
	if stream {
		up.Header.Set("Accept", "text/event-stream")
	}
	if secret != "" {
		up.Header.Set("Authorization", "Bearer "+secret)
	}
	result.Route = route
	if b.RunsDir != "" {
		id, err := runrec.Reserve(b.RunsDir)
		if err != nil {
			fail(500, KindUpstream, "cannot reserve an inference record")
			return
		}
		result.Run = id
		defer func() {
			end := s.now()
			rec := runrec.Record{ID: id, Where: "serve", Key: k.Name, Route: route, StartedAt: runrec.Stamp(started), EndedAt: runrec.Stamp(end), DurationS: int64(end.Sub(started).Round(time.Second) / time.Second)}
			if !result.OK {
				rec.Exit = 1
			}
			if result.Usage != nil {
				rec.Tokens = &runrec.Tokens{Input: result.Usage.Input, Output: result.Usage.Output}
			}
			if _, err := runrec.Write(b.RunsDir, rec); err != nil && s.Log != nil {
				s.Log("could not save inference record " + id)
			}
		}()
	}
	routeHeaders(w, result)
	resp, err := agentClient.Do(up)
	if err != nil {
		if ctx.Err() != nil {
			fail(499, KindCancelled, "caller disconnected")
		} else if errors.Is(err, context.DeadlineExceeded) {
			fail(504, KindUpstream, "gateway timed out")
		} else {
			fail(502, KindUpstream, "gateway unavailable")
		}
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case 400, 413, 422:
			fail(resp.StatusCode, KindInvalid, "gateway rejected the request")
		case 429, 503:
			fail(503, KindOverloaded, "gateway unavailable")
		default:
			fail(502, KindUpstream, "gateway request failed")
		}
		return
	}
	if stream {
		if strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]) != "text/event-stream" {
			fail(502, KindUpstream, "gateway did not stream")
			return
		}
		result.OK = agentStream(w, resp.Body, &result)
		if !result.OK {
			result.Status, result.Kind = 502, KindUpstream
			if ctx.Err() != nil {
				result.Status, result.Kind = 499, KindCancelled
			}
		}
		return
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	answer, valid := agentAnswer(raw, &result, false)
	if err != nil || len(raw) > MaxBody || !valid {
		fail(502, KindUpstream, "invalid or oversized gateway response")
		return
	}
	writeJSON(w, 200, answer)
	result.OK = true
}

// agentAnswer preserves tool argument fragments verbatim and accepts
// usage-only chunks. Never substitute zero for absent token counts.
func agentAnswer(raw []byte, o *Outcome, stream bool) (map[string]json.RawMessage, bool) {
	var doc map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil || (doc["error"] != nil && string(doc["error"]) != "null") {
		return nil, false
	}
	var choices []struct{ Message, Delta json.RawMessage }
	if json.Unmarshal(doc["choices"], &choices) != nil || choices == nil || (len(choices) == 0 && (!stream || doc["usage"] == nil)) {
		return nil, false
	}
	for _, choice := range choices {
		content := choice.Message
		if stream {
			content = choice.Delta
		}
		if !bytes.HasPrefix(content, []byte("{")) {
			return nil, false
		}
	}

	var u struct {
		Input  *int `json:"prompt_tokens"`
		Output *int `json:"completion_tokens"`
	}
	if json.Unmarshal(doc["usage"], &u) == nil && u.Input != nil && u.Output != nil {
		o.Usage = &Usage{Input: *u.Input, Output: *u.Output}
	}
	doc["model"], _ = json.Marshal(AgentModel)
	return doc, true
}

// OpenAI streams use one JSON object per data line. End a truncated
// stream explicitly, never retry after an upstream has accepted a call.
func agentStream(w http.ResponseWriter, body io.Reader, o *Outcome) bool {
	scan := bufio.NewScanner(body)
	scan.Buffer(make([]byte, 4096), MaxBody)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ctrl := http.NewResponseController(w)
	seen := false
	for scan.Scan() {
		line := scan.Text()
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			// SSE's other fields (event, id, retry) carry no chunk;
			// some OpenAI-compatible servers send them.
			if field, _, _ := strings.Cut(line, ":"); field == "event" || field == "id" || field == "retry" {
				continue
			}
			break
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" && seen {
			_, err := io.WriteString(w, "data: [DONE]\n\n")
			return err == nil
		}
		doc, ok := agentAnswer([]byte(data), o, true)
		if !ok {
			break
		}
		chunk, _ := json.Marshal(doc)
		if _, err := fmt.Fprintf(w, "data: %s\n\n", chunk); err != nil || ctrl.Flush() != nil {
			return false
		}
		seen = true
	}
	o.Status, o.Kind, o.Error = 502, KindUpstream, "gateway stream interrupted"
	if !seen {
		openAI{}.fail(w, *o)
	} else {
		msg, _ := json.Marshal(openAIError(*o))
		_, _ = fmt.Fprintf(w, "data: %s\n\n", msg)
	}
	return false
}
