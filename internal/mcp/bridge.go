package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Bridge is what a CLI runs for a server whose token is an op://
// reference: an MCP server on stdin and stdout that passes every message
// on to the real server over streamable HTTP, adding the token.
//
// The token comes from Tokens: memory first, 1Password when it isn't
// there. When 1Password can't give it (locked, signed out), the bridge
// still answers, so the CLI keeps the server: it offers one tool, unlock,
// and each call to it (or to anything else) asks 1Password again. Once
// the token comes, the bridge connects and tells the CLI its tools have
// changed.
type Bridge struct {
	Server Server
	Tokens *Tokens
	Client *http.Client
	// StartWait is how long initialize waits for the token before the
	// bridge answers on its own; CLIs give a server about 30 seconds.
	StartWait time.Duration
	// CallWait is how long a call waits for 1Password (a prompt to approve).
	CallWait time.Duration
	Log      func(format string, args ...any)

	out sync.Mutex
	w   io.Writer

	mu       sync.Mutex
	initReq  map[string]any  // the CLI's initialize, sent again on reconnect
	initRes  json.RawMessage // the server's answer to it
	up       bool            // initialized with the real server
	waiting  bool            // the CLI was answered without it
	session  string
	proto    string
	inflight chan struct{} // closed when the connect in flight ends
	lastErr  error

	base context.Context // ends when the bridge does; work in flight stops with it
}

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

const unlockTool = "unlock"

// Run serves the CLI until stdin closes or ctx ends (the CLI stopped the
// bridge). Either way the work in flight is cancelled, so a 1Password read
// still waiting ends with it and its lock is let go.
func (b *Bridge) Run(ctx context.Context, in io.Reader, out io.Writer) error {
	b.w = out
	if b.Client == nil {
		b.Client = &http.Client{}
	}
	if b.Client.CheckRedirect == nil {
		// Never carry the token to wherever a redirect points.
		b.Client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b.base = ctx
	if b.StartWait == 0 {
		b.StartWait = 20 * time.Second
	}
	if b.CallWait == 0 {
		b.CallWait = 2 * time.Minute
	}
	if b.Tokens == nil {
		b.Tokens = NewTokens()
	}
	if b.Log == nil {
		b.Log = func(string, ...any) {}
	}
	lines := make(chan []byte)
	var scanErr error
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 64<<10), 64<<20)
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
		scanErr = sc.Err()
	}()
	var wg sync.WaitGroup
	eof := false
	for !eof {
		var raw []byte
		select {
		case raw, eof = <-lines:
			eof = !eof
		case <-ctx.Done():
			eof = true
		}
		if raw == nil {
			continue
		}
		var m message
		if err := json.Unmarshal(raw, &m); err != nil {
			// A batch or something else: pass it on as it is.
			m = message{}
		}
		if m.Method == "initialize" {
			// In order: nothing else is answered before it.
			b.initialize(ctx, m, raw)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			b.handle(ctx, m, raw)
		}()
	}
	// Stdin closed: let the calls in flight answer for a while. Stopped
	// (ctx ended): cancel them now.
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	b.close()
	select {
	case _, open := <-lines:
		if !open {
			return scanErr // set before lines closed
		}
	default:
	}
	return nil
}

func (b *Bridge) send(v any) {
	var line []byte
	switch x := v.(type) {
	case []byte:
		line = x
	default:
		line, _ = json.Marshal(v)
	}
	b.out.Lock()
	defer b.out.Unlock()
	_, _ = b.w.Write(append(bytes.TrimSpace(line), '\n'))
}

func (b *Bridge) reply(id json.RawMessage, result any) {
	b.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (b *Bridge) fail(id json.RawMessage, code int, msg string) {
	b.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}

func (b *Bridge) initialize(ctx context.Context, m message, raw []byte) {
	var req map[string]any
	_ = json.Unmarshal(raw, &req)
	b.mu.Lock()
	b.initReq = req
	b.mu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, b.StartWait)
	defer cancel()
	res, err := b.connect(wctx, false)
	if err == nil {
		b.reply(m.ID, res)
		return
	}
	var te *TokenError
	if !errors.As(err, &te) {
		// The server itself failed: say so, as the server would.
		b.fail(m.ID, -32603, fmt.Sprintf("%s: %v", b.Server.Name, err))
		return
	}
	b.mu.Lock()
	if b.up {
		// It connected just now.
		res := b.initRes
		b.mu.Unlock()
		b.reply(m.ID, res)
		return
	}
	// Answer for the server meanwhile; a read still in flight (a prompt
	// on screen) carries on, and its tools are announced when it ends.
	// mu is held until the answer is out, so that announcement can't
	// reach the CLI before it.
	b.waiting = true
	defer b.mu.Unlock()
	b.Log("%s: %v; offering unlock until the token comes", b.Server.Name, err)
	proto := ProtocolVersion
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if json.Unmarshal(m.Params, &p) == nil && p.ProtocolVersion != "" {
		proto = p.ProtocolVersion
	}
	b.reply(m.ID, map[string]any{
		"protocolVersion": proto,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
		"serverInfo":      map[string]any{"name": b.Server.Name + " (waiting for 1Password)", "version": "afk"},
		"instructions":    b.Server.Name + "'s tools are waiting for its token from 1Password: " + err.Error() + ". Call the unlock tool to try again.",
	})
}

func (b *Bridge) toolsChanged() {
	b.mu.Lock()
	was := b.waiting
	b.waiting = false
	b.mu.Unlock()
	if was {
		b.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"})
	}
}

func (b *Bridge) handle(ctx context.Context, m message, raw []byte) {
	isReq := len(m.ID) > 0 && m.Method != ""
	b.mu.Lock()
	up := b.up
	b.mu.Unlock()
	if m.Method == "notifications/initialized" {
		return // the bridge sends its own when it connects
	}
	if !up && m.Method == "ping" {
		b.reply(m.ID, map[string]any{})
		return
	}
	if !up {
		unlock := m.Method == "tools/call" && toolName(m.Params) == unlockTool
		// Only unlock asks 1Password again within the cooldown: an agent
		// calling tools that aren't there yet mustn't bring the prompt back.
		retry := unlock
		if m.Method == "tools/list" {
			// Don't hold the list for a prompt: show unlock now.
			if _, ok := b.Tokens.Cached(b.Server); !ok {
				b.reply(m.ID, map[string]any{"tools": []any{b.unlockDef()}})
				return
			}
		}
		wctx, cancel := context.WithTimeout(ctx, b.CallWait)
		_, err := b.connect(wctx, retry)
		cancel()
		if err != nil {
			if isReq {
				if unlock {
					b.reply(m.ID, map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": err.Error()}}})
				} else {
					b.fail(m.ID, -32000, b.Server.Name+": "+err.Error())
				}
			}
			return
		}
		b.toolsChanged()
		if unlock {
			b.reply(m.ID, map[string]any{"content": []any{map[string]any{"type": "text",
				"text": b.Server.Name + " is connected. Its tools are listed now; call them directly."}}})
			return
		}
	}
	b.forward(ctx, m, raw, isReq)
}

func toolName(params json.RawMessage) string {
	var p struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(params, &p)
	return p.Name
}

func (b *Bridge) unlockDef() map[string]any {
	return map[string]any{
		"name": unlockTool,
		"description": b.Server.Name + "'s tools need its token from 1Password, which hasn't given it yet (locked, signed out, or the prompt wasn't approved). " +
			"Call this to ask 1Password again; the user approves the prompt, and the server's own tools appear.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	}
}

// connect initializes with the real server and returns its initialize
// result. One connect runs at a time, on its own clock (CallWait), so a
// caller that stops waiting doesn't cancel a 1Password prompt the user is
// about to approve; when it ends well, the CLI hears the tools changed.
func (b *Bridge) connect(ctx context.Context, retry bool) (json.RawMessage, error) {
	b.mu.Lock()
	if b.up {
		res := b.initRes
		b.mu.Unlock()
		return res, nil
	}
	if b.inflight == nil {
		ch := make(chan struct{})
		b.inflight = ch
		req := b.initReq
		go func() {
			dctx, cancel := context.WithTimeout(b.baseCtx(), b.CallWait)
			_, err := b.dial(dctx, req, retry)
			cancel()
			b.mu.Lock()
			b.lastErr, b.inflight = err, nil
			b.mu.Unlock()
			close(ch)
			if err == nil {
				b.toolsChanged()
			}
		}()
	}
	ch := b.inflight
	b.mu.Unlock()
	select {
	case <-ch:
	case <-ctx.Done():
		return nil, &TokenError{"locked", "still waiting for 1Password to approve"}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.up {
		return b.initRes, nil
	}
	if b.lastErr == nil {
		// Connected, then lost the session again before this caller looked.
		return nil, errors.New("the server's session ended; call again")
	}
	return nil, b.lastErr
}

func (b *Bridge) baseCtx() context.Context {
	if b.base == nil {
		return context.Background()
	}
	return b.base
}

func (b *Bridge) dial(ctx context.Context, clientInit map[string]any, retry bool) (json.RawMessage, error) {
	tok, err := b.Tokens.Get(ctx, b.Server, retry)
	if err != nil {
		return nil, err
	}
	params := any(initParams)
	if clientInit != nil && clientInit["params"] != nil {
		params = clientInit["params"]
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "afk-bridge-init", "method": "initialize", "params": params})
	for attempt := 0; ; attempt++ {
		resp, err := b.post(ctx, body, tok, "", "")
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			// A rotated token: drop the old one and read it again.
			resp.Body.Close()
			b.Tokens.ForgetIf(b.Server, tok)
			if tok, err = b.Tokens.Get(ctx, b.Server, true); err != nil {
				return nil, err
			}
			continue
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("the server answered HTTP %d", resp.StatusCode)
		}
		var r rpcResp
		if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			r, err = readSSE(io.LimitReader(resp.Body, 16<<20))
		} else {
			err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&r)
		}
		if err != nil {
			return nil, fmt.Errorf("initialize: %w", err)
		}
		res, err := decodeResult(r, "initialize")
		if err != nil {
			return nil, err
		}
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(res, &p)
		session := resp.Header.Get("Mcp-Session-Id")
		note, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
		if nr, err := b.post(ctx, note, tok, session, p.ProtocolVersion); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(nr.Body, 1<<20))
			nr.Body.Close()
		}
		b.mu.Lock()
		b.up, b.session, b.proto, b.initRes = true, session, p.ProtocolVersion, res
		b.mu.Unlock()
		b.Log("%s: connected", b.Server.Name)
		return res, nil
	}
}

func (b *Bridge) post(ctx context.Context, body []byte, tok, session, proto string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.Server.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tok)
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	if proto != "" {
		req.Header.Set("MCP-Protocol-Version", proto)
	}
	resp, err := b.Client.Do(req)
	if err != nil {
		// The error names the URL, never the header.
		return nil, err
	}
	return resp, nil
}

// forward passes one message to the server and its answers back.
func (b *Bridge) forward(ctx context.Context, m message, raw []byte, isReq bool) {
	for attempt := 0; attempt < 2; attempt++ {
		tctx, cancel := context.WithTimeout(ctx, b.CallWait)
		// Once connected, a tool call whose token has expired asks
		// 1Password again rather than repeat a failure from the last few
		// seconds: the error told the user to unlock and call again.
		tok, err := b.Tokens.Get(tctx, b.Server, attempt > 0 || m.Method == "tools/call")
		cancel()
		if err != nil {
			if isReq {
				b.fail(m.ID, -32000, b.Server.Name+": "+err.Error())
			}
			return
		}
		b.mu.Lock()
		session, proto := b.session, b.proto
		b.mu.Unlock()
		resp, err := b.post(ctx, raw, tok, session, proto)
		if err != nil {
			if isReq {
				b.fail(m.ID, -32603, b.Server.Name+": "+err.Error())
			}
			return
		}
		switch {
		case resp.StatusCode == http.StatusUnauthorized && attempt == 0:
			resp.Body.Close()
			b.Tokens.ForgetIf(b.Server, tok)
			continue
		case resp.StatusCode == http.StatusNotFound && session != "" && attempt == 0:
			// The server ended the session: start a new one, then again.
			resp.Body.Close()
			b.mu.Lock()
			if b.session == session {
				// Only the session that ended: another call may have
				// made a new one already.
				b.up = false
			}
			b.mu.Unlock()
			if _, err := b.connect(ctx, false); err != nil {
				if isReq {
					b.fail(m.ID, -32000, b.Server.Name+": "+err.Error())
				}
				return
			}
			continue
		}
		b.relay(resp, m, isReq)
		return
	}
	if isReq {
		b.fail(m.ID, -32000, b.Server.Name+": the server turned the token away (HTTP 401)")
	}
}

func (b *Bridge) relay(resp *http.Response, m message, isReq bool) {
	defer resp.Body.Close()
	answered := false
	sendMsg := func(raw []byte) {
		if isReq && !answered {
			var r struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(raw, &r) == nil && r.Method == "" && len(r.ID) > 0 {
				// Any answer counts: a server may write the id another
				// way (1.0 for 1), and the CLI must not get two.
				answered = true
			}
		}
		b.send(raw)
	}
	defer func() {
		// The CLI waits on every request: one the server never answered
		// (a cut stream, a body that wasn't JSON, too big) gets an error.
		if isReq && !answered {
			b.fail(m.ID, -32603, b.Server.Name+": the server's answer was cut short or wasn't JSON")
		}
	}()
	if resp.StatusCode/100 != 2 {
		if isReq {
			answered = true
			b.fail(m.ID, -32603, fmt.Sprintf("%s answered HTTP %d", b.Server.Name, resp.StatusCode))
		}
		return
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		if err == nil && len(bytes.TrimSpace(body)) > 0 {
			var c bytes.Buffer
			if json.Compact(&c, body) == nil {
				sendMsg(c.Bytes())
			}
		}
		return
	}
	// Every event in the stream goes to the CLI: progress, requests of
	// the server's own, and the answer that ends it.
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	var data bytes.Buffer
	flush := func() {
		if data.Len() > 0 {
			var c bytes.Buffer
			if json.Compact(&c, data.Bytes()) == nil {
				sendMsg(c.Bytes())
			}
		}
		data.Reset()
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	flush()
}

// close ends the server's session, as the spec asks of a client leaving.
func (b *Bridge) close() {
	b.mu.Lock()
	session, up := b.session, b.up
	b.mu.Unlock()
	if !up || session == "" {
		return
	}
	tok, ok := b.Tokens.Cached(b.Server)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, b.Server.URL, nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Mcp-Session-Id", session)
	if resp, err := b.Client.Do(req); err == nil {
		resp.Body.Close()
	}
}
