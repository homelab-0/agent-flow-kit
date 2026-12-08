package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/host"
)

const addr = "127.0.0.1:8485"

func testServer(t *testing.T, level host.Level) (*Server, *Auth) {
	t.Helper()
	api := &host.API{Bus: host.NewBus(0), Audit: &host.Audit{Path: filepath.Join(t.TempDir(), "audit.ndjson")}, Machine: "box"}
	api.Get("/v1/afk/thing", func(context.Context, *host.Request) (any, error) { return map[string]string{"ok": "yes"}, nil })
	api.Do(http.MethodPost, "/v1/afk/thing/poke", "thing.poke", host.Manage, nil, func(context.Context, *host.Request) (any, error) {
		return map[string]string{"poked": "yes"}, nil
	})
	api.Do(http.MethodPost, "/v1/afk/thing/secret", "thing.secret", host.Socket, nil, func(context.Context, *host.Request) (any, error) {
		return map[string]string{"secret": "yes"}, nil
	})
	a := &Auth{Path: filepath.Join(t.TempDir(), "web-sessions.json")}
	files := fstest.MapFS{
		"index.html":      {Data: []byte("<!doctype html><title>AFK</title>")},
		"assets/app-1.js": {Data: []byte("console.log(1)")},
	}
	return &Server{API: api, Auth: a, Files: files, Addr: addr, Level: func() host.Level { return level }}, a
}

func do(s *Server, method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+addr+target, nil)
	for k, v := range hdr {
		if k == "Host" {
			r.Host = v
			continue
		}
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

// signIn redeems a fresh link and returns the cookie and the CSRF token.
func signIn(t *testing.T, s *Server, a *Auth) (string, string) {
	t.Helper()
	tok, _ := a.NewLink()
	w := do(s, http.MethodGet, "/signin?t="+tok, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("signin: %d %s", w.Code, w.Header().Get("Location"))
	}
	var cookie string
	for _, c := range w.Result().Cookies() {
		if c.Name == Cookie {
			cookie = c.Value
			if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
				t.Errorf("cookie %+v", c)
			}
		}
	}
	w = do(s, http.MethodGet, "/v1/afk/web/session", map[string]string{"Cookie": Cookie + "=" + cookie})
	var out map[string]any
	if json.Unmarshal(w.Body.Bytes(), &out); w.Code != http.StatusOK || out["csrf"] == "" {
		t.Fatalf("session %d %s", w.Code, w.Body)
	}
	return cookie, out["csrf"].(string)
}

func TestALinkWorksOnceAndOpensASession(t *testing.T) {
	s, a := testServer(t, host.Manage)
	if w := do(s, http.MethodGet, "/v1/afk/thing", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", w.Code)
	}
	tok, _ := a.NewLink()
	cookie, _ := signIn(t, s, a)
	if w := do(s, http.MethodGet, "/v1/afk/thing", map[string]string{"Cookie": Cookie + "=" + cookie}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "yes") {
		t.Errorf("signed in: %d %s", w.Code, w.Body)
	}
	// The first link, unused, still works once; then not again.
	if _, ok := a.Redeem(tok); !ok {
		t.Error("an unused link didn't work")
	}
	w := do(s, http.MethodGet, "/signin?t="+tok, nil)
	if w.Header().Get("Location") != "/?signin=used" || len(w.Result().Cookies()) != 0 {
		t.Errorf("a used link: %s %v", w.Header().Get("Location"), w.Result().Cookies())
	}
	// Sessions outlive a restart of the host, and the file has no cookie.
	b := &Auth{Path: a.Path}
	if _, ok := b.Session(cookie); !ok {
		t.Error("the session didn't outlive a restart")
	}
	if raw, _ := readFile(a.Path); strings.Contains(raw, cookie) {
		t.Error("the sessions file holds a working cookie")
	}
	// Signing out ends it.
	_, csrf := signIn(t, s, a)
	_ = csrf
	if n, err := a.EndAll(); err != nil || n < 2 {
		t.Errorf("signed out %d", n)
	}
	if w := do(s, http.MethodGet, "/v1/afk/thing", map[string]string{"Cookie": Cookie + "=" + cookie}); w.Code != http.StatusUnauthorized {
		t.Errorf("after sign-out: %d", w.Code)
	}
}

func TestALinkExpires(t *testing.T) {
	now := time.Now()
	a := &Auth{Now: func() time.Time { return now }}
	tok, _ := a.NewLink()
	now = now.Add(LinkLife + time.Second)
	if _, ok := a.Redeem(tok); ok {
		t.Error("an expired link worked")
	}
}

// Bad links lock nothing: a local process can't keep the owner out.
func TestBadLinksDontLockTheOwnerOut(t *testing.T) {
	s, a := testServer(t, host.Manage)
	for i := 0; i < 50; i++ {
		do(s, http.MethodGet, "/signin?t=nope", nil)
	}
	tok, _ := a.NewLink()
	if w := do(s, http.MethodGet, "/signin?t="+tok, nil); w.Header().Get("Location") != "/" {
		t.Errorf("a good link after bad ones: %s", w.Header().Get("Location"))
	}
}

func TestChangesNeedTheirOriginAndCSRF(t *testing.T) {
	s, a := testServer(t, host.Manage)
	cookie, csrf := signIn(t, s, a)
	ck := Cookie + "=" + cookie
	origin := "http://" + addr
	for _, c := range []struct {
		name string
		hdr  map[string]string
		want int
	}{
		{"no origin", map[string]string{"Cookie": ck, CSRFHeader: csrf}, http.StatusForbidden},
		{"another origin", map[string]string{"Cookie": ck, CSRFHeader: csrf, "Origin": "http://evil.example"}, http.StatusForbidden},
		{"no csrf", map[string]string{"Cookie": ck, "Origin": origin}, http.StatusForbidden},
		{"wrong csrf", map[string]string{"Cookie": ck, "Origin": origin, CSRFHeader: "x" + csrf[1:]}, http.StatusForbidden},
		{"no cookie", map[string]string{"Origin": origin, CSRFHeader: csrf}, http.StatusUnauthorized},
		{"all of it", map[string]string{"Cookie": ck, "Origin": origin, CSRFHeader: csrf}, http.StatusOK},
	} {
		if w := do(s, http.MethodPost, "/v1/afk/thing/poke", c.hdr); w.Code != c.want {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
		}
	}
	// Only the socket may ask for what's the socket's.
	if w := do(s, http.MethodPost, "/v1/afk/thing/secret", map[string]string{"Cookie": ck, "Origin": origin, CSRFHeader: csrf}); w.Code != http.StatusNotFound {
		t.Errorf("a socket route from a browser: %d", w.Code)
	}
}

func TestLookCantChangeAnything(t *testing.T) {
	s, a := testServer(t, host.Look)
	cookie, csrf := signIn(t, s, a)
	w := do(s, http.MethodPost, "/v1/afk/thing/poke", map[string]string{"Cookie": Cookie + "=" + cookie, "Origin": "http://" + addr, CSRFHeader: csrf})
	if w.Code == http.StatusOK {
		t.Errorf("look poked: %d %s", w.Code, w.Body)
	}
}

func TestAnotherHostNameIsRefused(t *testing.T) {
	s, _ := testServer(t, host.Manage)
	for _, h := range []string{"evil.example", "evil.example:8485", "127.0.0.1:9999"} {
		if w := do(s, http.MethodGet, "/", map[string]string{"Host": h}); w.Code != http.StatusMisdirectedRequest {
			t.Errorf("%s: %d", h, w.Code)
		}
	}
	for _, h := range []string{addr, "localhost:8485"} {
		if w := do(s, http.MethodGet, "/", map[string]string{"Host": h}); w.Code != http.StatusOK {
			t.Errorf("%s: %d", h, w.Code)
		}
	}
}

func TestTheAppsFiles(t *testing.T) {
	s, _ := testServer(t, host.Manage)
	w := do(s, http.MethodGet, "/runs/r-1", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<title>AFK") {
		t.Errorf("a view: %d %s", w.Code, w.Body)
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || w.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("headers %v", w.Header())
	}
	w = do(s, http.MethodGet, "/assets/app-1.js", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("an asset: %d %v", w.Code, w.Header())
	}
	// A missing asset or logo is missing, not the app's page.
	for _, p := range []string{"/assets/gone.js", "/logos/nobody.png"} {
		if w := do(s, http.MethodGet, p, nil); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "<title>AFK") {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	if w := do(s, http.MethodGet, "/../../etc/passwd", nil); strings.Contains(w.Body.String(), "root:") {
		t.Error("escaped the files")
	}
}

func TestTheRateLimit(t *testing.T) {
	s, _ := testServer(t, host.Manage)
	limited := false
	for i := 0; i < 400; i++ {
		if do(s, http.MethodGet, "/v1/afk/web/session", nil).Code == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Error("never limited")
	}
}

func readFile(p string) (string, error) {
	b, err := os.ReadFile(p)
	return string(b), err
}

// A page elsewhere can't even read, and once web.enabled is off nothing
// answers.
func TestOtherPagesAndOffAreRefused(t *testing.T) {
	s, a := testServer(t, host.Manage)
	cookie, _ := signIn(t, s, a)
	ck := Cookie + "=" + cookie
	for site, want := range map[string]int{"same-site": http.StatusForbidden, "cross-site": http.StatusForbidden, "same-origin": http.StatusOK, "none": http.StatusOK, "": http.StatusOK} {
		hdr := map[string]string{"Cookie": ck}
		if site != "" {
			hdr["Sec-Fetch-Site"] = site
		}
		if w := do(s, http.MethodGet, "/v1/afk/thing", hdr); w.Code != want {
			t.Errorf("a read from %q: %d", site, w.Code)
		}
	}
	s.On = func() bool { return false }
	if w := do(s, http.MethodGet, "/v1/afk/thing", map[string]string{"Cookie": ck}); w.Code != http.StatusServiceUnavailable {
		t.Errorf("web.enabled off: %d", w.Code)
	}
}

// An event stream opened before a sign-out ends with it.
func TestAStreamEndsWithItsSession(t *testing.T) {
	s, a := testServer(t, host.Manage)
	cookie, _ := signIn(t, s, a)
	r := httptest.NewRequest(http.MethodGet, "http://"+addr+"/v1/afk/events", nil)
	r.Header.Set("Cookie", Cookie+"="+cookie)
	done := make(chan struct{})
	go func() {
		s.ServeHTTP(httptest.NewRecorder(), r)
		close(done)
	}()
	time.Sleep(100 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("the stream ended before the sign-out")
	default:
	}
	if _, err := a.EndAll(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlived its session")
	}
}

// Turning web.enabled off ends a stream that was already open.
func TestAStreamEndsWhenTheWebIsOff(t *testing.T) {
	old := watchEvery
	watchEvery = 20 * time.Millisecond
	t.Cleanup(func() { watchEvery = old })
	s, a := testServer(t, host.Manage)
	cookie, _ := signIn(t, s, a)
	var on atomic.Bool
	on.Store(true)
	s.On = on.Load
	r := httptest.NewRequest(http.MethodGet, "http://"+addr+"/v1/afk/events", nil)
	r.Header.Set("Cookie", Cookie+"="+cookie)
	done := make(chan struct{})
	go func() {
		s.ServeHTTP(httptest.NewRecorder(), r)
		close(done)
	}()
	time.Sleep(100 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("the stream ended while the web was on")
	default:
	}
	on.Store(false)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlived web.enabled")
	}
}
