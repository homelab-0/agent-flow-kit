package serve

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

const agentPath = "/v1/chat/completions"
const agentBody = `{"model":"afk/agent","messages":[{"role":"user","content":"hi"}]}`

func (r *rig) agentConfig(base, extra string) {
	r.t.Helper()
	cfg := fmt.Sprintf(`version = 1
[serve]
plan_runs = true
agent_gateway = "gpu"
agent_model = "local-instruct"
[gateway.gpu]
url = %q
formats = ["openai-chat"]
cost = "free"
key = "env:GPU_KEY"
%s`, base, extra)
	if err := os.WriteFile(filepath.Join(r.home, ".config", "afk", "config.toml"), []byte(cfg), 0600); err != nil {
		r.t.Fatal(err)
	}
	r.env["GPU_KEY"] = "gateway-only"
}

func TestAgentDirect(t *testing.T) {
	r := newRig(t, true)
	key := r.key(apikey.New{Name: "hermes", Kind: apikey.KindAgent, Limits: &apikey.Limits{PerDay: 1}})
	var calls atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		if q.URL.Path != agentPath || q.Header.Get("Authorization") != "Bearer gateway-only" || q.Header.Get("X-Api-Key") != "" || q.Header.Get("Cookie") != "" {
			t.Error("wrong endpoint or credential")
		}
		body, _ := io.ReadAll(q.Body)
		if len(body) < MaxPrompt || !strings.Contains(string(body), `"model":"local-instruct"`) || !strings.Contains(string(body), `"tool_call_id":"x"`) || !strings.Contains(string(body), `"tool_choice":"required"`) {
			t.Error("lost structured input")
		}
		fmt.Fprint(w, `{"id":"a","model":"local-instruct","choices":[{"message":{"role":"assistant","tool_calls":[{"id":"z","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":52,"completion_tokens":3}}`)
	}))
	defer gw.Close()
	r.agentConfig(gw.URL, "")
	for _, path := range []string{"/v1/models", "/v1/models/afk/agent"} {
		res, body := r.get(path, key)
		if res.StatusCode != 200 || !strings.Contains(body, AgentModel) || strings.Contains(body, "afk/auto") {
			t.Fatalf("discovery: %s", body)
		}
	}
	if res, _ := r.get("/v1/models/afk/auto", key); res.StatusCode != 404 {
		t.Fatal("router visible")
	}
	for _, path := range []string{"/v1/embeddings", "/v1/messages", "/v1/afk/advise"} {
		if res, _ := r.post(path, key, agentBody); res.StatusCode != 403 {
			t.Errorf("agent reached %s", path)
		}
	}
	for _, bad := range []string{`{}`, strings.Replace(agentBody, AgentModel, "afk/auto", 1), strings.Replace(agentBody, AgentModel, "claude/default", 1), `{"model":"afk/agent","messages":[{"role":"user","content":[{"type":"image_url"}]}]}`, `{"provider":"paid","model":"afk/agent","messages":[{"role":"user","content":"hi"}]}`} {
		if res, _ := r.post(agentPath, key, bad); res.StatusCode != 400 {
			t.Errorf("bad request got %d", res.StatusCode)
		}
	}
	body := fmt.Sprintf(`{"model":"afk/agent","messages":[{"role":"user","content":"%s"},{"role":"assistant","content":null,"tool_calls":[{"id":"x","type":"function","function":{"name":"read","arguments":"{}"}}]},{"role":"tool","tool_call_id":"x","content":"ok"}],"tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object"}}}],"tool_choice":"required"}`, strings.Repeat("a", MaxPrompt+1))
	res, got := r.post(agentPath, key, body, "X-Api-Key", "never-send", "Cookie", "other")
	if res.StatusCode != 200 || res.Header.Get("X-AFK-Route") != "direct/local-instruct" || !strings.Contains(got, `"id":"z"`) || !strings.Contains(got, AgentModel) {
		t.Fatalf("agent response %d %s", res.StatusCode, got)
	}
	if res, _ := r.post(agentPath, key, agentBody); res.StatusCode != 429 {
		t.Fatal("limit not enforced")
	}
	runs := runrec.Load(r.runs, time.Time{})
	if len(runs) != 1 || runs[0].ID != res.Header.Get("X-AFK-Run") || runs[0].Tokens == nil || runs[0].Tokens.Input != 52 || runs[0].Exit != 0 {
		t.Fatalf("bad receipt: %+v", runs)
	}
	if calls.Load() != 1 || r.runCount() != 0 {
		t.Fatal("unexpected upstream or CLI call")
	}
}

func TestAgentStream(t *testing.T) {
	r := newRig(t, true)
	key := r.key(apikey.New{Name: "hermes", Kind: apikey.KindAgent})
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","function":{"arguments":"{"}},{"index":1,"id":"b","function":{"arguments":"{}"}}]}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"prompt_tokens":42,"completion_tokens":6}}

data: [DONE]

`)
	}))
	defer gw.Close()
	r.agentConfig(gw.URL, "")
	res, got := r.post(agentPath, key, strings.Replace(agentBody, "{", `{"stream":true,`, 1))
	if res.StatusCode != 200 || !strings.Contains(got, `"id":"b"`) || !strings.Contains(got, `"arguments":"}"`) || !strings.HasSuffix(got, "data: [DONE]\n\n") {
		t.Fatalf("bad stream: %s", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "data: {") && !json.Valid([]byte(line[6:])) {
			t.Fatal("malformed SSE")
		}
	}
}

func TestAgentNoFallback(t *testing.T) {
	r := newRig(t, true)
	key := r.key(apikey.New{Name: "hermes", Kind: apikey.KindAgent})
	var calls atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		http.Redirect(w, q, "/unexpected", http.StatusTemporaryRedirect)
	}))
	defer gw.Close()
	for _, cost := range []string{"subscription", "unknown", "metered"} {
		r.agentConfig(gw.URL, `[gateway.gpu.models.local-instruct]
cost = "`+cost+`"`)
		if res, _ := r.post(agentPath, key, agentBody); res.StatusCode != 503 {
			t.Errorf("allowed %s", cost)
		}
	}
	r.agentConfig("http://example.invalid", "")
	if res, _ := r.post(agentPath, key, agentBody); res.StatusCode != 503 {
		t.Fatal("accepted plain HTTP")
	}
	r.agentConfig(gw.URL, "")
	if res, got := r.post(agentPath, key, agentBody); res.StatusCode != 502 || strings.Contains(got, "unexpected") {
		t.Fatal("redirect mishandled", got)
	}
	if calls.Load() != 1 || r.runCount() != 0 {
		t.Fatal("retried or ran CLI")
	}
}

func TestAgentInterrupted(t *testing.T) {
	r := newRig(t, true)
	key := r.key(apikey.New{Name: "hermes", Kind: apikey.KindAgent})
	var calls atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"partial"}}]}

data: {"error":{"message":"private upstream error"}}

`)
	}))
	defer gw.Close()
	r.agentConfig(gw.URL, "")
	_, got := r.post(agentPath, key, strings.Replace(agentBody, "{", `{"stream":true,`, 1))
	if calls.Load() != 1 || r.runCount() != 0 || strings.Contains(got, "[DONE]") || strings.Contains(got, "private") || !strings.Contains(got, "interrupted") {
		t.Fatal(got)
	}
}

func TestAgentCancelPropagates(t *testing.T) {
	r := newRig(t, true)
	key := r.key(apikey.New{Name: "hermes", Kind: apikey.KindAgent})
	canceled := make(chan struct{})
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		_, _ = io.Copy(io.Discard, q.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-q.Context().Done():
			close(canceled)
		case <-time.After(5 * time.Second):
			t.Error("gateway not canceled")
		}
	}))
	defer gw.Close()
	r.agentConfig(gw.URL, "")
	req, _ := http.NewRequest("POST", r.url+agentPath, strings.NewReader(strings.Replace(agentBody, "{", `{"stream":true,`, 1)))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("disconnect did not cancel gateway request")
	}
}

func TestAgentMalformedAnswer(t *testing.T) {
	for _, body := range []string{`{"choices":[]}`, `{"choices":[null]}`, `{"choices":[{"delta":{}}]}`, `{"choices":[{"message":null}]}`} {
		if _, ok := agentAnswer([]byte(body), &Outcome{}, false); ok {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestAgentStreamSkipsSSEFields(t *testing.T) {
	r := newRig(t, true)
	key := r.key(apikey.New{Name: "hermes", Kind: apikey.KindAgent})
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "retry: 1000\n\nid: 1\nevent: message\ndata: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\nid: 2\ndata: [DONE]\n\n")
	}))
	defer gw.Close()
	r.agentConfig(gw.URL, "")
	res, got := r.post(agentPath, key, strings.Replace(agentBody, "{", `{"stream":true,`, 1))
	if res.StatusCode != 200 || !strings.Contains(got, `"content":"hi"`) || !strings.HasSuffix(got, "data: [DONE]\n\n") || strings.Contains(got, "interrupted") {
		t.Fatalf("SSE id/event/retry fields broke the stream: %s", got)
	}
}

func TestAgentKeyDefaultsFitAToolLoop(t *testing.T) {
	if l := apikey.DefaultLimits(apikey.KindAgent); l.PerMinute < 60 || l.PerDay < 5000 {
		t.Fatalf("agent key defaults too tight for a tool loop: %+v", l)
	}
}
