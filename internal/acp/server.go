// Package acp is a small Agent Client Protocol agent over stdio:
// newline-delimited JSON-RPC 2.0 on stdin and stdout, protocol version 1.
// An editor that speaks ACP starts it, opens sessions in a folder, and
// sends prompts; the agent streams what happens as session/update
// notifications. afk acp uses it to put AFK's routing behind any such
// editor.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ProtocolVersion is the ACP version the server speaks. Version 2 is a
// preview; a client asking for it gets 1, which every ACP client takes.
const ProtocolVersion = 1

// Mode is one of a session's modes (ACP's SessionMode).
type Mode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Update is one session/update: its sessionUpdate kind and its fields.
type Update map[string]any

// Agent is what answers the sessions.
type Agent interface {
	// NewSession opens a session in cwd, an absolute folder, and returns
	// its id, its modes and the one it starts in.
	NewSession(ctx context.Context, cwd string) (id string, modes []Mode, current string, err error)
	// SetMode moves a session to one of its modes.
	SetMode(id, mode string) error
	// Prompt runs one turn. send streams the turn's updates. It returns
	// how the turn ended: its stop reason (end_turn, refusal, and so on)
	// and the tokens it used; a turn whose ctx was cancelled by the
	// client is answered cancelled whatever it says.
	Prompt(ctx context.Context, id, prompt string, send func(Update)) (Turn, error)
}

// Turn is how a prompt ended.
type Turn struct {
	StopReason string
	// Usage is the tokens the turn used, as the CLI reported them; nil
	// when it reported none, and then the answer says nothing of usage.
	Usage *Usage
}

// Usage is a turn's token counts (ACP's Usage).
type Usage struct {
	Input, Output int
}

// Configurer is an Agent whose sessions have options the editor can set,
// such as which model answers (ACP's session config options). An Agent
// that is one has its options sent with each new session.
type Configurer interface {
	// ConfigOptions are the session's options, each with its current
	// value.
	ConfigOptions(ctx context.Context, id string) ([]ConfigOption, error)
	// SetConfigOption sets one of them, and returns them all as they now
	// are.
	SetConfigOption(ctx context.Context, id, configID, value string) ([]ConfigOption, error)
}

// ConfigOption is one option of a session, a select: the editor shows its
// choices, flat or in groups, and sets one.
type ConfigOption struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Category is what the option is for ("model", "mode",
	// "thought_level"), so an editor can put it where it belongs.
	Category     string `json:"category,omitempty"`
	Type         string `json:"type"` // always "select"
	CurrentValue string `json:"currentValue"`
	// Options are the choices: []Choice, or []ChoiceGroup.
	Options any `json:"options"`
}

// Choice is one value a ConfigOption can take.
type Choice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ChoiceGroup is a named group of choices.
type ChoiceGroup struct {
	Group   string   `json:"group"`
	Name    string   `json:"name"`
	Options []Choice `json:"options"`
}

// Error is an error with its JSON-RPC code, for an Agent to return.
type Error struct {
	Code    int
	Message string
}

func (e *Error) Error() string { return e.Message }

// JSON-RPC error codes.
const (
	CodeParse          = -32700
	CodeInvalidRequest = -32600
	CodeNoMethod       = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
	// CodeNoSession is ACP's code for a session the agent doesn't have.
	CodeNoSession = -32002
)

// Server answers ACP requests with an Agent.
type Server struct {
	Name, Title, Version string
	Agent                Agent
	// Log gets the server's own problems; stdout is the protocol.
	Log func(format string, args ...any)
	// Drain is how long Run waits, once it has cancelled the turns still
	// running, for them to finish (0: three minutes).
	Drain time.Duration

	out   sync.Mutex
	w     io.Writer
	mu    sync.Mutex
	ready bool
	turns map[string]*turn // by session id
}

// turn is a prompt running in a session.
type turn struct {
	ctx       context.Context
	cancel    context.CancelFunc
	cancelled bool
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

// validID reports whether id is one JSON-RPC allows: a string or a number.
func validID(id json.RawMessage) bool {
	id = bytes.TrimSpace(id)
	if len(id) == 0 {
		return false
	}
	switch c := id[0]; {
	case c == '"':
		var s string
		return json.Unmarshal(id, &s) == nil
	case c == '-' || (c >= '0' && c <= '9'):
		var n json.Number
		return json.Unmarshal(id, &n) == nil
	}
	return false
}

// Run serves in until it closes or ctx ends. Prompts run on their own,
// one at a time in each session; one still running when stdin closes gets
// a few seconds to finish, then is cancelled.
func (s *Server) Run(ctx context.Context, in io.Reader, out io.Writer) error {
	s.w = out
	if s.Log == nil {
		s.Log = func(string, ...any) {}
	}
	s.turns = map[string]*turn{}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 32<<20)
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			select {
			case lines <- append([]byte(nil), line...):
			case <-ctx.Done():
				return
			}
		}
	}()
	var wg sync.WaitGroup
	eof := false
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case raw, ok := <-lines:
			if !ok {
				eof = true
				break loop
			}
			if !json.Valid(raw) {
				s.fail(nil, CodeParse, "not JSON")
				continue
			}
			if raw[0] != '{' {
				if raw[0] == '[' {
					s.fail(nil, CodeInvalidRequest, "batches are not supported")
				} else {
					s.fail(nil, CodeInvalidRequest, "a request is a JSON object")
				}
				continue
			}
			var m message
			if err := json.Unmarshal(raw, &m); err != nil {
				var only struct {
					ID json.RawMessage `json:"id"`
				}
				var id json.RawMessage
				if json.Unmarshal(raw, &only) == nil && validID(only.ID) {
					id = only.ID
				}
				s.fail(id, CodeInvalidRequest, "a request's fields have the wrong types")
				continue
			}
			if len(m.ID) > 0 && !validID(m.ID) {
				s.fail(nil, CodeInvalidRequest, "a request id is a string or a number")
				continue
			}
			if m.Method == "" {
				if len(m.ID) > 0 && len(m.Result) == 0 && len(m.Error) == 0 {
					s.fail(m.ID, CodeInvalidRequest, "a request needs a method")
				}
				// Otherwise a response to something the server never
				// asks: ignore it.
				continue
			}
			if m.Method != "session/prompt" || len(m.ID) == 0 {
				// Everything but a prompt is quick, and is answered in
				// order: initialize before anything else, a cancel as it
				// comes.
				s.handle(ctx, m)
				continue
			}
			// The turn is in place before the next message is read, so a
			// cancel right behind the prompt finds it.
			t, id, prompt, ok := s.startTurn(ctx, m)
			if !ok {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.runTurn(t, id, prompt, m.ID)
			}()
		}
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
	}
	cancel()
	// A cancelled turn still stops its CLI, which can take a while; the
	// process mustn't end under it.
	select {
	case <-done:
	case <-time.After(s.drain()):
		s.Log("turns still running after %s; leaving them", s.drain())
	}
	if !eof {
		return nil
	}
	return sc.Err()
}

func (s *Server) drain() time.Duration {
	if s.Drain > 0 {
		return s.Drain
	}
	return 3 * time.Minute
}

func (s *Server) send(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		s.Log("can't encode a message: %v", err)
		return
	}
	s.out.Lock()
	defer s.out.Unlock()
	s.w.Write(append(b, '\n'))
}

func (s *Server) reply(id json.RawMessage, result any) {
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *Server) fail(id json.RawMessage, code int, msg string) {
	if id == nil {
		id = json.RawMessage("null")
	}
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}

func (s *Server) failErr(id json.RawMessage, err error) {
	if e, ok := err.(*Error); ok {
		s.fail(id, e.Code, e.Message)
		return
	}
	s.fail(id, CodeInternal, err.Error())
}

func (s *Server) isReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready
}

func (s *Server) handle(ctx context.Context, m message) {
	notification := len(m.ID) == 0
	if m.Method != "initialize" && !notification && !s.isReady() {
		s.fail(m.ID, CodeInvalidRequest, "initialize comes first")
		return
	}
	switch m.Method {
	case "initialize":
		if notification {
			return
		}
		s.mu.Lock()
		s.ready = true
		s.mu.Unlock()
		info := map[string]any{"name": s.Name, "version": s.Version}
		if s.Title != "" {
			info["title"] = s.Title
		}
		s.reply(m.ID, map[string]any{
			"protocolVersion": ProtocolVersion,
			"agentCapabilities": map[string]any{
				"loadSession":        false,
				"promptCapabilities": map[string]any{"image": false, "audio": false, "embeddedContext": true},
				"mcpCapabilities":    map[string]any{"http": false, "sse": false},
			},
			"agentInfo":   info,
			"authMethods": []any{},
		})
	case "authenticate":
		// Each CLI signs in on its own; there is nothing to sign in to here.
		if !notification {
			s.reply(m.ID, map[string]any{})
		}
	case "session/new":
		if notification {
			return
		}
		var p struct {
			Cwd string `json:"cwd"`
		}
		if json.Unmarshal(m.Params, &p) != nil || p.Cwd == "" || !filepath.IsAbs(p.Cwd) {
			s.fail(m.ID, CodeInvalidParams, "session/new needs cwd, an absolute folder")
			return
		}
		id, modes, current, err := s.Agent.NewSession(ctx, filepath.Clean(p.Cwd))
		if err != nil {
			s.failErr(m.ID, err)
			return
		}
		res := map[string]any{"sessionId": id}
		if len(modes) > 0 {
			res["modes"] = map[string]any{"currentModeId": current, "availableModes": modes}
		}
		if c, ok := s.Agent.(Configurer); ok {
			opts, err := c.ConfigOptions(ctx, id)
			if err != nil {
				// The session works without them: the editor just has no
				// picker.
				s.Log("session %s has no options: %v", id, err)
			} else if len(opts) > 0 {
				res["configOptions"] = opts
			}
		}
		s.reply(m.ID, res)
	case "session/set_config_option":
		if notification {
			return
		}
		c, ok := s.Agent.(Configurer)
		if !ok {
			s.fail(m.ID, CodeNoMethod, "AFK's ACP agent has no method "+m.Method)
			return
		}
		var p struct {
			SessionID string `json:"sessionId"`
			ConfigID  string `json:"configId"`
			Value     any    `json:"value"`
		}
		if json.Unmarshal(m.Params, &p) != nil || p.SessionID == "" || p.ConfigID == "" {
			s.fail(m.ID, CodeInvalidParams, "session/set_config_option needs sessionId, configId and value")
			return
		}
		v, ok := p.Value.(string)
		if !ok || v == "" {
			s.fail(m.ID, CodeInvalidParams, "the value of a select option is one of its choices")
			return
		}
		opts, err := c.SetConfigOption(ctx, p.SessionID, p.ConfigID, v)
		if err != nil {
			s.failErr(m.ID, err)
			return
		}
		s.reply(m.ID, map[string]any{"configOptions": opts})
	case "session/set_mode":
		if notification {
			return
		}
		var p struct {
			SessionID string `json:"sessionId"`
			ModeID    string `json:"modeId"`
		}
		if json.Unmarshal(m.Params, &p) != nil || p.SessionID == "" || p.ModeID == "" {
			s.fail(m.ID, CodeInvalidParams, "session/set_mode needs sessionId and modeId")
			return
		}
		if err := s.Agent.SetMode(p.SessionID, p.ModeID); err != nil {
			s.failErr(m.ID, err)
			return
		}
		s.reply(m.ID, map[string]any{})
	case "session/cancel":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(m.Params, &p) == nil {
			s.mu.Lock()
			if t := s.turns[p.SessionID]; t != nil {
				t.cancelled = true
				t.cancel()
			}
			s.mu.Unlock()
		}
	default:
		if !notification {
			s.fail(m.ID, CodeNoMethod, "AFK's ACP agent has no method "+m.Method)
		}
	}
}

// startTurn checks a prompt and puts its turn in place. ok is false when
// the prompt was refused (and answered).
func (s *Server) startTurn(ctx context.Context, m message) (t *turn, id, prompt string, ok bool) {
	if !s.isReady() {
		s.fail(m.ID, CodeInvalidRequest, "initialize comes first")
		return nil, "", "", false
	}
	var p struct {
		SessionID string            `json:"sessionId"`
		Prompt    []json.RawMessage `json:"prompt"`
	}
	if json.Unmarshal(m.Params, &p) != nil || p.SessionID == "" || len(p.Prompt) == 0 {
		s.fail(m.ID, CodeInvalidParams, "session/prompt needs sessionId and a prompt")
		return nil, "", "", false
	}
	text, err := PromptText(p.Prompt)
	if err != nil {
		s.fail(m.ID, CodeInvalidParams, err.Error())
		return nil, "", "", false
	}
	tctx, cancel := context.WithCancel(ctx)
	t = &turn{cancel: cancel}
	s.mu.Lock()
	busy := s.turns[p.SessionID] != nil
	if !busy {
		s.turns[p.SessionID] = t
	}
	s.mu.Unlock()
	if busy {
		cancel()
		s.fail(m.ID, CodeInvalidRequest, "this session is still answering its last prompt")
		return nil, "", "", false
	}
	t.ctx = tctx
	return t, p.SessionID, text, true
}

func (s *Server) runTurn(t *turn, id, prompt string, reqID json.RawMessage) {
	defer func() {
		s.mu.Lock()
		if s.turns[id] == t {
			delete(s.turns, id)
		}
		s.mu.Unlock()
		t.cancel()
	}()
	send := func(u Update) {
		s.send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": id, "update": u}})
	}
	end, err := s.Agent.Prompt(t.ctx, id, prompt, send)
	s.mu.Lock()
	cancelled := t.cancelled
	// The session is free again before the answer goes out, so the next
	// prompt sent the moment the client reads it isn't turned away.
	if s.turns[id] == t {
		delete(s.turns, id)
	}
	s.mu.Unlock()
	switch {
	case cancelled:
		// ACP answers a cancelled prompt, with the cancelled stop reason.
		s.reply(reqID, map[string]any{"stopReason": "cancelled"})
	case err != nil:
		s.failErr(reqID, err)
	default:
		stop := end.StopReason
		if stop == "" {
			stop = "end_turn"
		}
		res := map[string]any{"stopReason": stop}
		if u := end.Usage; u != nil {
			res["usage"] = map[string]any{"inputTokens": u.Input, "outputTokens": u.Output, "totalTokens": u.Input + u.Output}
		}
		s.reply(reqID, res)
	}
}

// PromptText is a prompt's content blocks as one text for a CLI: text as
// it is, a linked file by its address, an embedded file with its text.
// Images, audio and embedded binaries are refused: the server doesn't
// offer them.
func PromptText(blocks []json.RawMessage) (string, error) {
	var b strings.Builder
	prevText := false
	for _, raw := range blocks {
		var c struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Name     string `json:"name"`
			URI      string `json:"uri"`
			Resource *struct {
				URI  string  `json:"uri"`
				Text *string `json:"text"`
			} `json:"resource"`
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			return "", fmt.Errorf("a prompt block doesn't read: %v", err)
		}
		text := c.Type == "text"
		switch c.Type {
		case "text":
			if prevText {
				// Two text blocks are two pieces of the prompt, not one
				// word run together.
				sep(&b)
			}
			b.WriteString(c.Text)
		case "resource_link":
			if c.URI == "" {
				return "", fmt.Errorf("a resource_link needs a uri")
			}
			sep(&b)
			b.WriteString("@" + filePath(c.URI))
		case "resource":
			if c.Resource == nil || c.Resource.Text == nil {
				return "", fmt.Errorf("AFK takes embedded files as text only")
			}
			sep(&b)
			// A selection comes as a range of the file (#L10:20): the
			// text is only that range, and the CLI is told so.
			lines := ""
			if u, err := url.Parse(c.Resource.URI); err == nil && u.Fragment != "" {
				lines = fmt.Sprintf(" lines=%q", u.Fragment)
			}
			fmt.Fprintf(&b, "<file path=%q%s>\n%s\n</file>", filePath(c.Resource.URI), lines, strings.TrimRight(*c.Resource.Text, "\n"))
		default:
			return "", fmt.Errorf("AFK doesn't take %q prompt blocks", c.Type)
		}
		prevText = text
	}
	if strings.TrimSpace(b.String()) == "" {
		return "", fmt.Errorf("the prompt is empty")
	}
	return b.String(), nil
}

// sep puts a line break before a block that follows text on its line.
func sep(b *strings.Builder) {
	if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") && !strings.HasSuffix(s, " ") {
		b.WriteString("\n")
	}
}

// filePath is a file:// address as a path (decoded, without the query or
// the fragment an editor may add for a line), any other address as it is.
func filePath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") || !strings.HasPrefix(u.Path, "/") {
		return uri
	}
	p := u.Path
	if len(p) > 2 && p[2] == ':' && filepath.Separator == '\\' {
		p = p[1:] // file:///C:/x is C:/x on Windows
	}
	return filepath.FromSlash(p)
}
