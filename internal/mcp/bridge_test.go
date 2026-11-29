package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// upstream is a streamable HTTP MCP server that wants one bearer token.
func upstream(t *testing.T, token *atomic.Value) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token.Load().(string) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodDelete {
			return
		}
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		id, hasID := m["id"]
		if !hasID {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		switch m["method"] {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "s1")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
				"protocolVersion": ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "up"}}})
		case "tools/list":
			if r.Header.Get("Mcp-Session-Id") != "s1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			// As an event stream, with a notification before the answer.
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{\"data\":\"hi\"}}\n\n")
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"tools": []any{map[string]any{"name": "list_apps"}}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
		}
	}))
}

type syncBuf struct {
	mu    sync.Mutex
	lines []string
	part  string
	cond  *sync.Cond
}

func newSyncBuf() *syncBuf { b := &syncBuf{}; b.cond = sync.NewCond(&b.mu); return b }

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.part += string(p)
	for {
		i := strings.IndexByte(b.part, '\n')
		if i < 0 {
			break
		}
		b.lines = append(b.lines, b.part[:i])
		b.part = b.part[i+1:]
	}
	b.cond.Broadcast()
	return len(p), nil
}

// wait returns the first line (after skip) containing want.
func (b *syncBuf) wait(t *testing.T, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		for i, l := range b.lines {
			if strings.Contains(l, want) {
				b.lines = append(b.lines[:i:i], b.lines[i+1:]...)
				return l
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no line with %q; have %q", want, b.lines)
		}
		go func() { time.Sleep(50 * time.Millisecond); b.cond.Broadcast() }()
		b.cond.Wait()
	}
}

func bridgeFor(t *testing.T, url string, read func(context.Context, string, string) (string, error)) (*Bridge, *io.PipeWriter, *syncBuf, chan error) {
	t.Helper()
	s := Server{Name: "conn", Kind: "http", URL: url, BearerRef: "op://Private/conn/credential", TokenIdle: time.Hour}
	b := &Bridge{Server: s, Tokens: &Tokens{Read: read, LockDir: t.TempDir(), Cooldown: time.Minute},
		StartWait: 200 * time.Millisecond, CallWait: 2 * time.Second}
	in, w := io.Pipe()
	out := newSyncBuf()
	done := make(chan error, 1)
	go func() { done <- b.Run(context.Background(), in, out) }()
	t.Cleanup(func() { w.Close(); <-done })
	return b, w, out, done
}

func say(t *testing.T, w io.Writer, s string) {
	t.Helper()
	if _, err := io.WriteString(w, s+"\n"); err != nil {
		t.Fatal(err)
	}
}

func TestBridgePassesCallsOnWithTheToken(t *testing.T) {
	var tok atomic.Value
	tok.Store("sekret-1")
	srv := upstream(t, &tok)
	defer srv.Close()
	var reads atomic.Int32
	_, w, out, _ := bridgeFor(t, srv.URL, func(context.Context, string, string) (string, error) {
		reads.Add(1)
		return tok.Load().(string), nil
	})
	say(t, w, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t"}}}`)
	if l := out.wait(t, `"id":1`); !strings.Contains(l, `"name":"up"`) {
		t.Fatalf("initialize: %s", l)
	}
	say(t, w, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	say(t, w, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	out.wait(t, `notifications/message`)
	if l := out.wait(t, `"id":2`); !strings.Contains(l, "list_apps") {
		t.Fatalf("tools/list: %s", l)
	}
	// The token rotates: the server turns the old one away, the bridge
	// forgets it, reads the new one and calls again.
	tok.Store("sekret-2")
	say(t, w, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_apps"}}`)
	if l := out.wait(t, `"id":3`); !strings.Contains(l, `"result"`) {
		t.Fatalf("after rotation: %s", l)
	}
	if n := reads.Load(); n != 2 {
		t.Errorf("%d reads of 1Password, want 2", n)
	}
}

func TestBridgeWaitsForOnePasswordAndRetries(t *testing.T) {
	var tok atomic.Value
	tok.Store("sekret")
	srv := upstream(t, &tok)
	defer srv.Close()
	var locked atomic.Bool
	locked.Store(true)
	var reads atomic.Int32
	_, w, out, _ := bridgeFor(t, srv.URL, func(context.Context, string, string) (string, error) {
		reads.Add(1)
		if locked.Load() {
			return "", &TokenError{Kind: "locked", Msg: "authorization prompt dismissed"}
		}
		return "sekret", nil
	})
	say(t, w, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	l := out.wait(t, `"id":1`)
	if !strings.Contains(l, "waiting for 1Password") || !strings.Contains(l, `"protocolVersion":"2025-03-26"`) || !strings.Contains(l, "listChanged") {
		t.Fatalf("initialize while locked: %s", l)
	}
	say(t, w, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if l := out.wait(t, `"id":2`); !strings.Contains(l, `"name":"unlock"`) {
		t.Fatalf("tools/list while locked: %s", l)
	}
	// Another tool call soon after doesn't bring the prompt back.
	say(t, w, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_apps"}}`)
	if l := out.wait(t, `"id":3`); !strings.Contains(l, "Unlock 1Password") {
		t.Fatalf("call while locked: %s", l)
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("%d reads within the cooldown, want 1", n)
	}
	// The user unlocks; unlock asks again and the real tools come.
	locked.Store(false)
	say(t, w, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"unlock"}}`)
	out.wait(t, `notifications/tools/list_changed`)
	if l := out.wait(t, `"id":4`); !strings.Contains(l, "is connected") {
		t.Fatalf("unlock: %s", l)
	}
	say(t, w, `{"jsonrpc":"2.0","id":5,"method":"tools/list"}`)
	if l := out.wait(t, `"id":5`); !strings.Contains(l, "list_apps") {
		t.Fatalf("tools/list after unlock: %s", l)
	}
}

// A prompt approved after initialize stopped waiting still connects, and
// the CLI is told the tools changed.
func TestBridgeConnectsWhenALatePromptIsApproved(t *testing.T) {
	var tok atomic.Value
	tok.Store("sekret")
	srv := upstream(t, &tok)
	defer srv.Close()
	approve := make(chan struct{})
	_, w, out, _ := bridgeFor(t, srv.URL, func(ctx context.Context, _, _ string) (string, error) {
		select {
		case <-approve:
			return "sekret", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	say(t, w, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if l := out.wait(t, `"id":1`); !strings.Contains(l, "waiting for 1Password") {
		t.Fatalf("initialize: %s", l)
	}
	close(approve)
	out.wait(t, `notifications/tools/list_changed`)
}

func TestTokensReadOnceAndShare(t *testing.T) {
	s := Server{Name: "conn", BearerRef: "op://Private/conn/credential", TokenIdle: time.Hour}
	var reads atomic.Int32
	read := func(context.Context, string, string) (string, error) {
		reads.Add(1)
		time.Sleep(100 * time.Millisecond)
		return "sekret", nil
	}
	cache := &memCache{m: map[string]string{}}
	dir := t.TempDir()
	// Two bridges (two CLIs) start at once, sharing the cache.
	a := &Tokens{Read: read, Cache: cache, LockDir: dir}
	b := &Tokens{Read: read, Cache: cache, LockDir: dir}
	var wg sync.WaitGroup
	for _, tk := range []*Tokens{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v, err := tk.Get(context.Background(), s, false); err != nil || v != "sekret" {
				t.Errorf("%q %v", v, err)
			}
		}()
	}
	wg.Wait()
	if n := reads.Load(); n != 1 {
		t.Errorf("%d reads, want 1", n)
	}
	// A failure is shared too, so a dismissed prompt isn't followed by one
	// from each other bridge.
	cache.Forget(cacheKey(s))
	fail := &Tokens{Read: func(context.Context, string, string) (string, error) {
		return "", &TokenError{Kind: "locked"}
	}, Cache: cache, LockDir: dir, Cooldown: time.Minute}
	if _, err := fail.Get(context.Background(), s, false); err == nil {
		t.Fatal("no error")
	}
	other := &Tokens{Read: func(context.Context, string, string) (string, error) {
		t.Error("asked 1Password again within the cooldown")
		return "", errors.New("no")
	}, Cache: cache, LockDir: dir, Cooldown: time.Minute}
	var te *TokenError
	if _, err := other.Get(context.Background(), s, false); !errors.As(err, &te) || te.Kind != "locked" {
		t.Errorf("shared failure: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, cacheKey(s)+".failed")); strings.Contains(string(b), "sekret") {
		t.Error("the failure note holds the token")
	}
}

type memCache struct {
	mu sync.Mutex
	m  map[string]string
}

func (c *memCache) Get(k string, _ time.Duration) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[k]
	return v, ok
}
func (c *memCache) Put(k, v string, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[k] = v
	return nil
}
func (c *memCache) Forget(k string) { c.mu.Lock(); delete(c.m, k); c.mu.Unlock() }

func TestOPClass(t *testing.T) {
	for msg, kind := range map[string]string{
		"[ERROR] 2026/11/29 11:00:00 authorization prompt dismissed, please try again":              "locked",
		"[ERROR] 2026/11/29 11:00:00 account is not signed in":                                      "signed-out",
		"[ERROR] 2026/11/29 11:00:00 error initializing client: connecting to desktop app: timeout": "locked",
		"[ERROR] 2026/11/29 11:00:00 connecting to desktop app: no such file":                       "no-app",
		`[ERROR] 2026/11/29 11:00:00 "nope" isn't an item in the "Private" vault`:                   "not-found",
	} {
		if e := opClass(msg); e.Kind != kind {
			t.Errorf("%q: %s, want %s", msg, e.Kind, kind)
		}
	}
}

func TestOPBearerIsWrittenAsTheBridge(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "mcp.toml")
	if err := os.WriteFile(cfg, []byte(`[[server]]
name = "conn"
url = "https://c.example/mcp"
bearer = "op://Private/conn/credential"
op_account = "my.1password.com"
token_idle = "90m"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Load(cfg, nil)
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	s := got[0]
	if s.BearerRef != "op://Private/conn/credential" || s.OPAccount != "my.1password.com" || s.TokenIdle != 90*time.Minute {
		t.Fatalf("%+v", s)
	}
	e := Env{Bridge: []string{"/usr/bin/afk", "mcp", "bridge"}}
	w, err := e.written(s)
	if err != nil {
		t.Fatal(err)
	}
	ent, err := claudeEntry(w)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(ent)
	if !strings.Contains(string(b), `"command":"/usr/bin/afk"`) || !strings.Contains(string(b), `"args":["mcp","bridge","conn"]`) || strings.Contains(string(b), "op://") {
		t.Errorf("claude entry: %s", b)
	}
	if _, err := (Env{}).written(s); err == nil {
		t.Error("no bridge path, yet it was written")
	}
	for _, bad := range []string{
		`bearer = "op://Private"`,
		`bearer = "op://Pri  vate/x/y"`,
		`bearer = "op://Private/x/y "`,
		`bearer = "env:X"` + "\n" + `token_idle = "4h"`,
		`bearer = "op://a/b/c"` + "\n" + `token_idle = "10s"`,
	} {
		if err := os.WriteFile(cfg, []byte("[[server]]\nname = \"c\"\nurl = \"https://c.example/mcp\"\n"+bad+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(cfg, nil); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	// A name with a space is fine; plain http is not, unless it's local.
	for body, ok := range map[string]bool{
		"url = \"https://c.example/mcp\"\nbearer = \"op://Private/My Item/credential\"": true,
		"url = \"http://c.example/mcp\"\nbearer = \"op://Private/x/y\"":                 false,
		"url = \"http://127.0.0.1:8080/mcp\"\nbearer = \"op://Private/x/y\"":            true,
		"url = \"http://localhost/mcp\"\nbearer = \"op://Private/x/y\"":                 true,
	} {
		if err := os.WriteFile(cfg, []byte("[[server]]\nname = \"c\"\n"+body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(cfg, nil); (err == nil) != ok {
			t.Errorf("%s: err %v, want ok=%v", body, err, ok)
		}
	}
}

type refusingCache struct{ memCache }

func (*refusingCache) Put(string, string, time.Duration) error { return errors.New("no") }

// A cache that won't take the token doesn't send every call to
// 1Password; a late 401 for an old token keeps the new one; a failure
// note dated in the future is ignored.
func TestTokensEdges(t *testing.T) {
	s := Server{Name: "conn", BearerRef: "op://Private/conn/credential", TokenIdle: time.Hour}
	var reads atomic.Int32
	tk := &Tokens{Read: func(context.Context, string, string) (string, error) {
		reads.Add(1)
		return fmt.Sprintf("tok-%d", reads.Load()), nil
	}, Cache: &refusingCache{memCache{m: map[string]string{}}}, LockDir: t.TempDir()}
	for range 3 {
		if v, err := tk.Get(context.Background(), s, false); err != nil || v != "tok-1" {
			t.Fatalf("%q %v", v, err)
		}
	}
	tk.ForgetIf(s, "tok-0") // an older token than the cached one
	if v, _ := tk.Cached(s); v != "tok-1" {
		t.Errorf("a late 401 dropped the newer token: %q", v)
	}
	tk.ForgetIf(s, "tok-1")
	if _, ok := tk.Cached(s); ok {
		t.Error("ForgetIf kept the token it was told was refused")
	}
	dir := t.TempDir()
	future := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10) + "\tlocked\tplanted"
	if err := os.WriteFile(filepath.Join(dir, cacheKey(s)+".failed"), []byte(future), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh := &Tokens{Read: func(context.Context, string, string) (string, error) { return "ok", nil }, LockDir: dir, Cooldown: time.Minute}
	if v, err := fresh.Get(context.Background(), s, false); err != nil || v != "ok" {
		t.Errorf("a future note blocked the read: %q %v", v, err)
	}
}

// A request the server answers with something that isn't JSON still gets
// an answer, so the CLI isn't left waiting.
func TestBridgeAnswersWhenTheServerDoesnt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		if m["method"] == "initialize" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{"protocolVersion": ProtocolVersion}})
			return
		}
		if _, ok := m["id"]; !ok {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if m["method"] == "tools/list" {
			// A stream that ends before the answer.
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, "<html>oops</html>")
	}))
	defer srv.Close()
	_, w, out, _ := bridgeFor(t, srv.URL, func(context.Context, string, string) (string, error) { return "t", nil })
	say(t, w, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	out.wait(t, `"id":1`)
	say(t, w, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"x"}}`)
	if l := out.wait(t, `"id":2`); !strings.Contains(l, `"error"`) {
		t.Fatalf("non-JSON answer: %s", l)
	}
	say(t, w, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	out.wait(t, "notifications/progress")
	if l := out.wait(t, `"id":3`); !strings.Contains(l, `"error"`) {
		t.Fatalf("cut stream: %s", l)
	}
}

// A bridge the CLI stops (SIGTERM) returns even though stdin stays open,
// and a 1Password read in flight is cancelled, letting go of the lock.
func TestBridgeStopsWithItsContext(t *testing.T) {
	var tok atomic.Value
	tok.Store("t")
	srv := upstream(t, &tok)
	defer srv.Close()
	cancelled := make(chan struct{})
	lockDir := t.TempDir()
	s := Server{Name: "conn", Kind: "http", URL: srv.URL, BearerRef: "op://Private/conn/credential", TokenIdle: time.Hour}
	b := &Bridge{Server: s, Tokens: &Tokens{Read: func(ctx context.Context, _, _ string) (string, error) {
		<-ctx.Done()
		close(cancelled)
		return "", ctx.Err()
	}, LockDir: lockDir, Cooldown: time.Minute}, StartWait: 50 * time.Millisecond, CallWait: time.Minute}
	in, w := io.Pipe()
	defer w.Close()
	out := newSyncBuf()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- b.Run(ctx, in, out) }()
	say(t, w, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	out.wait(t, `"id":1`)
	cancel()
	// The cancelled read notes its failure and lets its lock go just after
	// Run returns. Wait until the lock can be taken, which is after both,
	// or the temp folder can be written to while it is removed.
	defer func() {
		ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		for ctx.Err() == nil {
			entries, _ := os.ReadDir(lockDir)
			for _, e := range entries {
				if name, ok := strings.CutSuffix(strings.TrimSuffix(e.Name(), ".d"), ".lock"); ok {
					if release, err := readLock(ctx, filepath.Join(lockDir, name+".lock")); err == nil {
						release()
						return
					}
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run didn't return after its context ended")
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("the 1Password read in flight wasn't cancelled")
	}
}

func TestCodexEntryPassesTheDesktopSession(t *testing.T) {
	w, err := Env{Bridge: []string{"/bin/afk", "mcp", "bridge"}}.written(Server{Name: "c", Kind: "http", URL: "https://x/mcp", BearerRef: "op://a/b/c"})
	if err != nil {
		t.Fatal(err)
	}
	e, _ := codexFormat{}.entry(w)
	got := fmt.Sprint(e["env_vars"])
	for _, v := range []string{"XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS", "WAYLAND_DISPLAY"} {
		if !strings.Contains(got, v) {
			t.Errorf("codex entry env_vars %s lacks %s", got, v)
		}
	}
}
