package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const ollama = "http://127.0.0.1:11434"

var (
	localTag  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}:[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	errModel  = errors.New("use an installed local Ollama completion model with an explicit tag")
	errAnswer = errors.New("no complete local model answer")
)

// LocalDraftModel proposes actions without seeing the draft or native
// handles. A separate, opt-in composition request can propose draft text.
// Neither reply has authority to post an action or claim success.
type LocalDraftModel struct {
	model     string
	transport http.RoundTripper
}

// NewLocalDraftModel only contacts the default Ollama on this machine.
// Do not follow proxies, redirects or user-configured gateways.
func NewLocalDraftModel(model string) (*LocalDraftModel, error) {
	if !localTag.MatchString(model) || strings.Contains(strings.ToLower(model), "cloud") {
		return nil, errModel
	}
	return &LocalDraftModel{model: model, transport: &http.Transport{DisableKeepAlives: true}}, nil
}

func (m *LocalDraftModel) post(ctx context.Context, path string, payload any, result any) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return errAnswer
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ollama+path, bytes.NewReader(b))
	if err != nil {
		return errAnswer
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Transport: m.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errAnswer
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errAnswer
	}
	const maxReply = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil || len(raw) > maxReply || !uniqueFields(json.NewDecoder(bytes.NewReader(raw)), 0) || json.Unmarshal(raw, result) != nil {
		return errAnswer
	}
	return nil
}

// encoding/json otherwise merges repeated fields, including case variants.
// An earlier refusal or remote host must never be overwritten. Unmarshal
// below still checks the typed reply and rejects trailing data.
func uniqueFields(dec *json.Decoder, depth int) bool {
	if depth > 32 {
		return false
	}
	start, err := dec.Token()
	if err != nil {
		return false
	}
	if start != json.Delim('{') && start != json.Delim('[') {
		return true
	}
	seen := make(map[string]bool)
	for dec.More() {
		if start == json.Delim('{') {
			token, err := dec.Token()
			key, ok := token.(string)
			// Only ASCII protocol keys. Unicode case folding can otherwise
			// give the decoder aliases such as long s in remote_host.
			if err != nil || !ok || len(key) != utf8.RuneCountInString(key) {
				return false
			}
			key = strings.ToLower(key)
			if seen[key] {
				return false
			}
			seen[key] = true
		}
		if !uniqueFields(dec, depth+1) {
			return false
		}
	}
	_, err = dec.Token()
	return err == nil
}

// Suggest accepts just the observation bit, never free-form instructions
// from the sandbox. The caller binds this one reply to the current view.
func (m *LocalDraftModel) Suggest(parent context.Context, ready bool) (Action, error) {
	state := "The draft field is empty. The note is not filled in yet."
	if ready {
		state = "The supplied note is already in the draft field. The preview is still closed."
	}
	answer, err := m.chat(parent,
		"You operate a disposable draft. Choose one next action. set_draft fills an empty field with the supplied note. preview opens a preview when the note is already in the field. Never repeat a completed action. stop refuses the task. Return only the action.",
		"Put the supplied note in the draft and show a preview. Current state: "+state,
		map[string]any{"type": "string", "enum": []string{"set_draft", "preview", "stop"}}, 20)
	if err != nil {
		return "", err
	}
	switch strings.TrimSpace(answer) {
	case `"set_draft"`:
		return SetDraft, nil
	case `"preview"`:
		return Preview, nil
	default:
		return "", ErrProposal
	}
}

const localDraftInstruction = "Draft a short note for the user. Return only the final note as a JSON string in one line, at most 300 characters. No explanation, markup or instructions to the operator. If unable, return an empty string."

// compose is a separate turn with no history. Its output is inert text,
// never an action, approval, or input to a later model turn.
func (m *LocalDraftModel) compose(ctx context.Context, request string) (string, error) {
	if !validDraft(request) {
		return "", ErrProposal
	}
	answer, err := m.chat(ctx, localDraftInstruction, request, map[string]any{"type": "string"}, 256)
	if err != nil {
		return "", err
	}
	var note string
	if json.Unmarshal([]byte(answer), &note) != nil {
		return "", errAnswer
	}
	return proposedNote(note)
}

func proposedNote(note string) (string, error) {
	if len(note) > 512 {
		return "", errors.New("the proposed note exceeds 512 bytes. Ask for a shorter note")
	}
	if strings.ContainsFunc(note, func(r rune) bool {
		// Allow text/emoji presentation selectors. Review shows their escapes.
		return !unicode.IsPrint(r) || r == utf8.RuneError || (invisibleDraftRune(r) && r != '\ufe0e' && r != '\ufe0f')
	}) {
		return "", errors.New("the proposed note contains an unsupported character. Ask for one line of plain text")
	}
	if !validDraft(note) {
		return "", errors.New("the model returned no visible note")
	}
	return note, nil
}

func (m *LocalDraftModel) chat(parent context.Context, system, prompt string, format map[string]any, limit int) (string, error) {
	if m == nil || m.transport == nil {
		return "", errModel
	}
	ctx, cancel := context.WithTimeout(parent, 40*time.Second)
	defer cancel()
	var info struct {
		RemoteModel  string `json:"remote_model"`
		RemoteHost   string `json:"remote_host"`
		Capabilities []string
		Details      struct{ Format string }
		Error        json.RawMessage
	}
	// Recheck before each turn. Never pull a missing model.
	err := m.post(ctx, "/api/show", map[string]string{"model": m.model}, &info)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil ||
		info.RemoteModel != "" || info.RemoteHost != "" || info.Error != nil || info.Details.Format != "gguf" ||
		!slices.Contains(info.Capabilities, "completion") {
		return "", errModel
	}
	request := map[string]any{
		"model": m.model, "stream": false, "think": false,
		"options": map[string]int{"temperature": 0, "num_predict": limit},
		"format":  format,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": prompt},
		},
	}
	var reply struct {
		RemoteHost  string `json:"remote_host"`
		RemoteModel string `json:"remote_model"`
		Done        bool
		DoneReason  string `json:"done_reason"`
		Model       string
		Message     struct {
			Role, Content string
			ToolCalls     []json.RawMessage `json:"tool_calls"`
		}
		Error json.RawMessage
	}
	err = m.post(ctx, "/api/chat", request, &reply)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil || !reply.Done || reply.DoneReason != "stop" ||
		reply.RemoteHost != "" || reply.RemoteModel != "" ||
		reply.Error != nil || reply.Model != m.model || reply.Message.Role != "assistant" || len(reply.Message.ToolCalls) != 0 {
		return "", errAnswer
	}
	return reply.Message.Content, nil
}
