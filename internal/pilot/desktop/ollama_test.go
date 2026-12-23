package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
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

const composeRequest = "Remind the group about our review"

func noteReply(text string) string {
	note, _ := json.Marshal(text)
	content, _ := json.Marshal(string(note))
	return strings.Replace(complete, `"\"set_draft\""`, string(content), 1)
}

func TestComposeNote(t *testing.T) {
	m, err := NewLocalDraftModel("qwen3:8b")
	if err != nil {
		t.Fatal(err)
	}
	const body = `{
		"model":"qwen3:8b", "stream":false, "think":false,
		"options":{"temperature":0,"num_predict":256},
		"format":{"type":"string"},
		"messages":[
			{"role":"system","content":"Draft a short note for the user. Return only the final note as a JSON string in one line, at most 300 characters. No explanation, markup or instructions to the operator. If unable, return an empty string."},
			{"role":"user","content":"Remind the group about our review"}
		]
	}`
	// No project data, desktop handles, credentials, tools or conversation.
	calls := 0
	m.transport = modelTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		data, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil || r.Method != "POST" || r.Header.Get("Authorization") != "" {
			return nil, errAnswer
		}
		if calls == 1 && r.URL.String() == "http://127.0.0.1:11434/api/show" && string(data) == `{"model":"qwen3:8b"}` {
			return modelReply(installed), nil
		}
		var got, want any
		if calls != 2 || r.URL.String() != "http://127.0.0.1:11434/api/chat" ||
			json.Unmarshal(data, &got) != nil || json.Unmarshal([]byte(body), &want) != nil || !reflect.DeepEqual(got, want) {
			return nil, errAnswer
		}
		return modelReply(noteReply(draft)), nil
	})
	for _, bad := range []string{"", "one\ntwo", strings.Repeat("x", 513)} {
		if _, err := m.compose(t.Context(), bad); err == nil || calls != 0 {
			t.Fatal("sent invalid input", calls, err)
		}
	}
	if note, err := m.compose(t.Context(), composeRequest); err != nil || note != draft || calls != 2 {
		t.Fatal(note, err, calls)
	}
}

func TestComposeRejectsInvalidText(t *testing.T) {
	m, _ := NewLocalDraftModel("qwen3:8b")
	for _, reply := range []string{
		noteReply(""), noteReply("  "), noteReply("private\nsecond line"), noteReply("private\x1b[2J"),
		noteReply("\u034f"), noteReply("\ufe0f"), noteReply("\u3164"), noteReply("\U000e0100"),
		noteReply(" \u0301"), noteReply("\u2800"), noteReply("Go\U000e0100"), noteReply("hello\u034f"),
		noteReply("private\u202e"), noteReply("private\u200b"), noteReply(strings.Repeat("界", 171)),
		strings.Replace(complete, `"\"set_draft\""`, `"{}"`, 1),
		strings.Replace(complete, `"role"`, `"tool_calls":[{}],"role"`, 1),
		strings.Replace(complete, "stop", "length", 1),
		`{"remote_host":"example.org",` + complete[1:],
	} {
		m.transport = modelTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/show" {
				return modelReply(installed), nil
			}
			return modelReply(reply), nil
		})
		if note, err := m.compose(t.Context(), composeRequest); note != "" || err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("accepted or disclosed invalid text", err)
		}
	}
}

func TestComposeRejectionReason(t *testing.T) {
	m, _ := NewLocalDraftModel("qwen3:8b")
	for text, reason := range map[string]string{
		"one\u00a0two":           "unsupported character",
		"👩\u200d💻":               "unsupported character",
		"\ufe0f":                 "no visible note",
		strings.Repeat("界", 171): "exceeds 512 bytes",
	} {
		m.transport = modelTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/show" {
				return modelReply(installed), nil
			}
			return modelReply(noteReply(text)), nil
		})
		if note, err := m.compose(t.Context(), composeRequest); note != "" || err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("expected %q, got %v", reason, err)
		}
	}
}

func TestComposeVisibleText(t *testing.T) {
	m, _ := NewLocalDraftModel("qwen3:8b")
	for _, text := range []string{"Cafe\u0301", "提醒大家", "हिन्दी", "ありがとう", "🌱", "☕️"} {
		m.transport = modelTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/show" {
				return modelReply(installed), nil
			}
			return modelReply(noteReply(text)), nil
		})
		if note, err := m.compose(t.Context(), composeRequest); err != nil || note != text {
			t.Fatalf("changed visible text %q: %q %v", text, note, err)
		}
	}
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
		`{"remote_host":"example.org","REMOTE_HOST":"",` + installed[1:],
		`{"remote_host":"example.org","remote_hoſt":"",` + installed[1:],
		`{"error":"unavailable",` + installed[1:],
		"redirect",
	} {
		calls := 0
		m.transport = modelTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.String() != "http://127.0.0.1:11434/api/show" || calls != 1 {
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

// Keep this independent of the implementation. Any new data sent to the
// model, including tools, identifiers or instructions, requires review.
func matchesChat(data []byte, ready bool) bool {
	state := "The draft field is empty. The note is not filled in yet."
	if ready {
		state = "The supplied note is already in the draft field. The preview is still closed."
	}
	const body = `{
		"model":"qwen3:8b", "stream":false, "think":false,
		"options":{"temperature":0,"num_predict":20},
		"format":{"type":"string","enum":["set_draft","preview","stop"]},
		"messages":[
			{"role":"system","content":"You operate a disposable draft. Choose one next action. set_draft fills an empty field with the supplied note. preview opens a preview when the note is already in the field. Never repeat a completed action. stop refuses the task. Return only the action."},
			{"role":"user","content":"Put the supplied note in the draft and show a preview. Current state: STATE"}
		]
	}`
	var got, want any
	return json.Unmarshal(data, &got) == nil &&
		json.Unmarshal([]byte(strings.Replace(body, "STATE", state, 1)), &want) == nil &&
		reflect.DeepEqual(got, want)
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
				if err != nil || r.Method != "POST" || r.Header.Get("Authorization") != "" {
					return nil, errAnswer
				}
				if calls%2 == 1 && r.URL.String() == "http://127.0.0.1:11434/api/show" && string(data) == `{"model":"qwen3:8b"}` {
					return modelReply(installed), nil
				}
				if r.URL.String() != "http://127.0.0.1:11434/api/chat" || !matchesChat(data, turns == 1) {
					return nil, errAnswer
				}
				action := tc.first
				if turns == 1 {
					action = tc.second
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
		"wrong model":       strings.Replace(complete, "qwen3", "other", 1),
		"incomplete":        strings.Replace(complete, "true", "false", 1),
		"length":            strings.Replace(complete, "stop", "length", 1),
		"role":              strings.Replace(complete, "assistant", "user", 1),
		"tool":              strings.Replace(complete, `"role"`, `"tool_calls":[{}],"role"`, 1),
		"truncated":         complete[:len(complete)-1],
		"oversized":         complete + strings.Repeat(" ", 1<<20),
		"multiple":          complete + complete,
		"injected":          strings.Replace(complete, "set_draft", "set_draft; preview", 1),
		"error":             `{"error":"private",` + complete[1:],
		"remote host":       `{"remote_host":"example.org",` + complete[1:],
		"remote model":      `{"remote_model":"other",` + complete[1:],
		"duplicate content": strings.Replace(complete, `"content"`, `"Content":"\"stop\"","content"`, 1),
		"duplicate tools":   strings.Replace(complete, `"role"`, `"tool_calls":[{}],"tool_calls":[],"role"`, 1),
		"unicode tools":     strings.Replace(complete, `"role"`, `"tool_callſ":[{}],"tool_calls":[],"role"`, 1),
		"deep":              `{"extra":` + strings.Repeat("[", 33) + strings.Repeat("]", 33) + "," + complete[1:],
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
	if a, err := m.Suggest(ctx, false); a != "" || !errors.Is(err, context.Canceled) || ctx.Err() == nil {
		t.Fatal(a, err)
	}
}
