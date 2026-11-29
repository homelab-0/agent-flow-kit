// Package mcpserve is a small MCP server over stdio: newline-delimited
// JSON-RPC 2.0 on stdin and stdout, with tools and nothing else. afk mcp
// serve uses it to offer AFK's routing to a CLI you are already in.
package mcpserve

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"sync"
	"time"
)

// Versions are the MCP protocol versions the server speaks, newest first.
// A client asking for one of them gets it; any other gets the newest.
// 2025-03-26 is left out: it requires JSON-RPC batches, which the server
// doesn't take.
var Versions = []string{"2025-06-18", "2024-11-05"}

// Tool is one tool the server offers.
type Tool struct {
	Name        string
	Title       string
	Description string
	// Schema is the JSON schema of the tool's arguments.
	Schema map[string]any
	// ReadOnly says the tool changes nothing (MCP's readOnlyHint).
	ReadOnly bool
	// Call runs the tool. Its text is the result; isError marks a result
	// that is a failure the model should read (MCP's isError), not a
	// protocol error.
	Call func(ctx context.Context, c CallInfo, args json.RawMessage) (text string, isError bool)
}

// CallInfo is what a tool call knows about who is calling.
type CallInfo struct {
	// Client is the clientInfo.name the CLI gave in initialize.
	Client string
	// Progress sends a progress notification when the caller asked for
	// them (a progressToken); otherwise it does nothing.
	Progress func(message string)
}

// Server answers MCP requests with its tools.
type Server struct {
	Name, Version string
	// Instructions is what the client may show its model about the server.
	Instructions string
	Tools        []Tool
	// Log gets the server's own problems; stdout is the protocol.
	Log func(format string, args ...any)
	// Drain is how long Run waits, once it has cancelled the calls still
	// running, for them to finish (0: three minutes).
	Drain time.Duration
	// NoGrace cancels the calls still running as soon as stdin closes,
	// rather than giving them a few seconds to answer: for calls that
	// never answer, which the client is gone for.
	NoGrace bool

	out    sync.Mutex
	w      io.Writer
	mu     sync.Mutex
	client string
	ready  bool
	calls  map[string]*inflight
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

// idKey is a request id as a map key: a string id by its decoded value
// (so "\u0061" and "a" match), a number by its text, each tagged so the
// string "1" and the number 1 stay different ids, as JSON-RPC has them.
// Anything else (null, an object) is no id MCP allows: ok is false.
func idKey(id json.RawMessage) (key string, ok bool) {
	id = bytes.TrimSpace(id)
	if len(id) == 0 {
		return "", false
	}
	switch c := id[0]; {
	case c == '"':
		var str string
		if json.Unmarshal(id, &str) == nil {
			return "s:" + str, true
		}
	case c == '-' || (c >= '0' && c <= '9'):
		var n json.Number
		if json.Unmarshal(id, &n) == nil {
			return "n:" + n.String(), true
		}
	}
	return "", false
}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeInvalidParams  = -32602
)

// Run serves in until it closes or ctx ends. Calls run at once, each on
// its own; a call still running when stdin closes gets a few seconds to
// answer, then is cancelled.
func (s *Server) Run(ctx context.Context, in io.Reader, out io.Writer) error {
	s.w = out
	if s.Log == nil {
		s.Log = func(string, ...any) {}
	}
	s.calls = map[string]*inflight{}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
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
				s.fail(nil, codeParse, "not JSON")
				continue
			}
			switch raw[0] {
			case '{':
			case '[':
				s.fail(nil, codeInvalidRequest, "batches are not supported")
				continue
			default:
				s.fail(nil, codeInvalidRequest, "a request is a JSON object")
				continue
			}
			var m request
			if err := json.Unmarshal(raw, &m); err != nil {
				// An object with a field of the wrong type: answer with
				// its id when that much reads, so the client can match it.
				var only struct {
					ID json.RawMessage `json:"id"`
				}
				var id json.RawMessage
				if json.Unmarshal(raw, &only) == nil {
					if _, ok := idKey(only.ID); ok {
						id = only.ID
					}
				}
				s.fail(id, codeInvalidRequest, "a request's fields have the wrong types")
				continue
			}
			if len(m.ID) > 0 {
				if _, ok := idKey(m.ID); !ok {
					s.fail(nil, codeInvalidRequest, "a request id is a string or a number")
					continue
				}
			}
			if m.Method == "" {
				if len(m.ID) > 0 && len(m.Result) == 0 && len(m.Error) == 0 {
					s.fail(m.ID, codeInvalidRequest, "a request needs a method")
				}
				// Otherwise a response to something the server never
				// asks: ignore it.
				continue
			}
			if m.Method == "initialize" || len(m.ID) == 0 {
				// In order: initialize before anything else, and
				// notifications (cancel) as they come.
				s.handle(ctx, m)
				continue
			}
			// The call's cancel is in place before the next message is
			// read, so a cancel right behind it finds it.
			cctx, ccancel := context.WithCancel(ctx)
			key, _ := idKey(m.ID)
			s.mu.Lock()
			_, busy := s.calls[key]
			call := &inflight{key: key, cancel: ccancel}
			if !busy {
				s.calls[key] = call
			}
			s.mu.Unlock()
			if busy {
				// JSON-RPC ids are unique among requests in flight.
				ccancel()
				s.fail(m.ID, codeInvalidRequest, "a request with this id is still running")
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() {
					s.forget(call)
					ccancel()
				}()
				s.handle(withCall(cctx, call), m)
			}()
		}
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	grace := 5 * time.Second
	if s.NoGrace {
		grace = 0
	}
	select {
	case <-done:
	case <-ctx.Done():
	case <-time.After(grace):
	}
	cancel()
	// A cancelled run still stops its CLI and puts its worktree away,
	// which can take a while; the process mustn't end under it.
	select {
	case <-done:
	case <-time.After(s.drain()):
		s.Log("calls still running after %s; leaving them", s.drain())
	}
	if !eof {
		// Stopped, with stdin still open: the scanner may still be
		// reading.
		return nil
	}
	return sc.Err()
}

// inflight is a request being answered, by its id.
type inflight struct {
	key    string
	cancel context.CancelFunc
	// cancelled says the client cancelled it, so it gets no answer.
	cancelled bool
}

type callKey struct{}

func withCall(ctx context.Context, c *inflight) context.Context {
	return context.WithValue(ctx, callKey{}, c)
}

// forget frees the call's id, if it is still this call's.
func (s *Server) forget(c *inflight) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls[c.key] == c {
		delete(s.calls, c.key)
	}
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

func (s *Server) handle(ctx context.Context, m request) {
	notification := len(m.ID) == 0
	switch m.Method {
	case "initialize":
		if notification {
			return
		}
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
			ClientInfo      struct {
				Name string `json:"name"`
			} `json:"clientInfo"`
		}
		_ = json.Unmarshal(m.Params, &p)
		version := Versions[0]
		for _, v := range Versions {
			if v == p.ProtocolVersion {
				version = v
			}
		}
		s.mu.Lock()
		s.client, s.ready = p.ClientInfo.Name, true
		s.mu.Unlock()
		res := map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
		}
		if s.Instructions != "" {
			res["instructions"] = s.Instructions
		}
		s.reply(m.ID, res)
	case "notifications/initialized":
	case "notifications/cancelled":
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(m.Params, &p) == nil {
			if key, ok := idKey(p.RequestID); ok {
				s.mu.Lock()
				if c := s.calls[key]; c != nil {
					c.cancelled = true
					c.cancel()
					// The id is free at once: stopping a run can take a
					// while, and the client may use the id again.
					delete(s.calls, key)
				}
				s.mu.Unlock()
			}
		}
	case "ping":
		if !notification {
			s.reply(m.ID, map[string]any{})
		}
	case "tools/list":
		if notification {
			return
		}
		list := []map[string]any{}
		for _, t := range s.Tools {
			d := map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.Schema}
			if t.Title != "" {
				d["title"] = t.Title
			}
			ann := map[string]any{"readOnlyHint": t.ReadOnly, "openWorldHint": true}
			if t.Title != "" {
				ann["title"] = t.Title
			}
			d["annotations"] = ann
			list = append(list, d)
		}
		s.reply(m.ID, map[string]any{"tools": list})
	case "tools/call":
		if notification {
			return
		}
		s.call(ctx, m)
	default:
		if !notification {
			s.fail(m.ID, codeNoMethod, "AFK's MCP server has no method "+m.Method)
		}
	}
}

func (s *Server) call(ctx context.Context, m request) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Meta      struct {
			ProgressToken json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		s.fail(m.ID, codeInvalidParams, "tools/call needs a name and arguments")
		return
	}
	var tool *Tool
	for i := range s.Tools {
		if s.Tools[i].Name == p.Name {
			tool = &s.Tools[i]
		}
	}
	if tool == nil {
		s.fail(m.ID, codeInvalidParams, "AFK has no tool called "+p.Name)
		return
	}
	if len(p.Arguments) == 0 || string(p.Arguments) == "null" {
		p.Arguments = json.RawMessage("{}")
	}
	s.mu.Lock()
	client := s.client
	s.mu.Unlock()
	info := CallInfo{Client: client, Progress: func(string) {}}
	if tok := p.Meta.ProgressToken; len(tok) > 0 && string(tok) != "null" {
		var mu sync.Mutex
		n := 0
		info.Progress = func(msg string) {
			// Held across the send, so the counts go out in order.
			mu.Lock()
			defer mu.Unlock()
			n++
			s.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/progress",
				"params": map[string]any{"progressToken": tok, "progress": n, "message": msg}})
		}
	}
	if ctx.Err() != nil {
		// Cancelled before it started: nothing runs, and no answer.
		return
	}
	text, isErr := tool.Call(ctx, info, p.Arguments)
	if c, ok := ctx.Value(callKey{}).(*inflight); ok {
		// One hold for both, so a cancel can't land between the check
		// and freeing the id: once the id is free, a cancel can't find
		// the call, and the answer goes out.
		s.mu.Lock()
		cancelled := c.cancelled
		if !cancelled && s.calls[c.key] == c {
			delete(s.calls, c.key)
		}
		s.mu.Unlock()
		if cancelled {
			// The client said it no longer wants an answer, so it gets
			// none, whatever the tool returned.
			return
		}
	}
	if ctx.Err() != nil && isErr {
		// Stopped because the server is shutting down: nobody is waiting.
		return
	}
	s.reply(m.ID, map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isErr})
}
