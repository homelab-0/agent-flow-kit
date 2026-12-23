package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type modelTransport func(*http.Request) (*http.Response, error)

func (f modelTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const (
	installed = `{"details":{"format":"gguf"},"capabilities":["completion"]}`
	complete  = `{"model":"qwen3:8b","done":true,"done_reason":"stop","message":{"role":"assistant","content":"\"set_draft\""}}`
)

func modelReply(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
}

func TestLocalModelBoundary(t *testing.T) {
	for _, tag := range []string{"", "qwen3", ":8b", "qwen3:", "host/qwen3:8b", "qwen3:8b-CLOUD", "qwen3-cloud:8b", "qwen3:8b\n", "http://host:80"} {
		if _, err := NewLocalDraftModel(tag); !errors.Is(err, errModel) {
			t.Errorf("accepted %q", tag)
		}
	}
	m, err := NewLocalDraftModel("qwen3:8b")
	if err != nil || m.transport.(*http.Transport).Proxy != nil {
		t.Fatal("expected a direct connection", err)
	}
	for _, info := range []string{
		"{}", "not JSON", installed + "{}",
		strings.Replace(installed, "completion", "embedding", 1),
		strings.Replace(installed, "gguf", "remote", 1),
		`{"remote_model":"cloud",` + installed[1:],
		`{"remote_host":"example.org",` + installed[1:],
		`{"error":"unavailable",` + installed[1:],
		"redirect",
	} {
		calls := 0
		m.transport = modelTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.String() != ollama+"/api/show" || calls != 1 {
				return nil, errModel
			}
			resp := modelReply(info)
			if info == "redirect" {
				resp.StatusCode = http.StatusTemporaryRedirect
				resp.Header = http.Header{"Location": {"https://example.org"}}
			}
			return resp, nil
		})
		if got, err := m.Suggest(t.Context(), false); got != "" || err != errModel || calls != 1 {
			t.Errorf("%q returned %q, %v after %d calls", info, got, err, calls)
		}
	}
}

func TestLocalModelTask(t *testing.T) {
	for _, tc := range []struct {
		name, first, second string
		verified            int
		want                error
	}{
		{"complete", "set_draft", "preview", 2, nil},
		{"repeated edit", "set_draft", "set_draft", 1, ErrProposal},
		{"premature preview", "preview", "", 0, ErrProposal},
		{"refusal", "stop", "", 0, ErrProposal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := NewLocalDraftModel("qwen3:8b")
			if err != nil {
				t.Fatal(err)
			}
			calls, turns := 0, 0
			m.transport = modelTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				data, err := io.ReadAll(r.Body)
				r.Body.Close()
				if err != nil || r.Method != "POST" || r.Header.Get("Authorization") != "" ||
					strings.Contains(string(data), draft) || strings.Contains(string(data), target.Process) {
					return nil, errAnswer
				}
				if calls%2 == 1 && r.URL.String() == ollama+"/api/show" && string(data) == `{"model":"qwen3:8b"}` {
					return modelReply(installed), nil
				}
				var body struct {
					Model         string
					Messages      []struct{ Role, Content string }
					Stream, Think *bool
					Format        struct{ Enum []string }
				}
				if r.URL.String() != ollama+"/api/chat" || json.Unmarshal(data, &body) != nil ||
					body.Model != "qwen3:8b" || body.Stream == nil || *body.Stream || body.Think == nil || *body.Think ||
					len(body.Messages) != 2 || body.Messages[1].Role != "user" ||
					strings.Join(body.Format.Enum, ",") != "set_draft,preview,stop" {
					return nil, errAnswer
				}
				state, action := "field is empty", tc.first
				if turns == 1 {
					state, action = "already in the draft field", tc.second
				}
				if !strings.Contains(body.Messages[1].Content, state) {
					return nil, errAnswer
				}
				turns++
				return modelReply(strings.Replace(complete, "set_draft", action, 1)), nil
			})
			var task Task
			device := app()
			r, err := task.Run(t.Context(), target, draft, device, func(ctx context.Context, v View) (Proposal, error) {
				a, err := m.Suggest(ctx, v.DraftReady)
				return Proposal{ID: v.ID, Action: a}, err
			}, allow)
			wantTurns := 1
			if tc.second != "" {
				wantTurns++
			}
			if err != tc.want || r.Verified != tc.verified || len(device.posts) != tc.verified || calls != 2*wantTurns || turns != wantTurns {
				t.Fatal(err, r, len(device.posts), calls, turns)
			}
		})
	}
}

func TestLocalModelInvalidAnswer(t *testing.T) {
	m, err := NewLocalDraftModel("qwen3:8b")
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"wrong model": strings.Replace(complete, "qwen3", "other", 1),
		"incomplete":  strings.Replace(complete, "true", "false", 1),
		"length":      strings.Replace(complete, "stop", "length", 1),
		"role":        strings.Replace(complete, "assistant", "user", 1),
		"tool":        strings.Replace(complete, `"role"`, `"tool_calls":[{}],"role"`, 1),
		"truncated":   complete[:len(complete)-1],
		"oversized":   complete + strings.Repeat(" ", 1<<20),
		"multiple":    complete + complete,
		"injected":    strings.Replace(complete, "set_draft", "set_draft; preview", 1),
		"error":       `{"error":"private",` + complete[1:],
	} {
		t.Run(name, func(t *testing.T) {
			m.transport = modelTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/show" {
					return modelReply(installed), nil
				}
				return modelReply(bad), nil
			})
			if a, err := m.Suggest(t.Context(), false); a != "" || err == nil || strings.Contains(err.Error(), "private") {
				t.Fatal(a, err)
			}
		})
	}
}

func TestLocalModelCancellation(t *testing.T) {
	m, err := NewLocalDraftModel("qwen3:8b")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.transport = modelTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/show" {
			return modelReply(installed), nil
		}
		until, ok := r.Context().Deadline()
		if !ok || time.Until(until) > 40*time.Second {
			t.Error("missing bounded deadline")
		}
		cancel()
		if r.Context().Err() == nil {
			t.Error("cancellation did not propagate")
		}
		return modelReply(complete), nil
	})
	if a, err := m.Suggest(ctx, false); a != "" || err == nil || ctx.Err() == nil {
		t.Fatal(a, err)
	}
}
