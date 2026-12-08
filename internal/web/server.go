package web

import (
	"context"
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/host"
)

// Cookie is the session cookie's name.
const Cookie = "afk_session"

// CSRFHeader carries the session's CSRF token on every change.
const CSRFHeader = "X-AFK-CSRF"

// CSP is the pages' Content-Security-Policy: nothing but this listener,
// no inline script, no other host.
const CSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// Server is the control listener's handler.
type Server struct {
	API  *host.API
	Auth *Auth
	// Files are the web app's files (index.html at the root).
	Files fs.FS
	// Addr is the address the listener is bound to (127.0.0.1:8485):
	// a request for any other host is refused, which keeps out a page
	// that points its own name at this machine (DNS rebinding).
	Addr string
	// Level is what a browser may do now (web.control), read on each
	// request.
	Level func() host.Level
	// Extra answers the routes only the browser has (Esc, the session).
	Extra map[string]http.HandlerFunc
	// On reports whether the web UI is switched on (web.enabled), read
	// on each request: once it is off, every request is refused.
	On func() bool

	once    sync.Once
	byLevel map[host.Level]http.Handler
	limitMu sync.Mutex
	buckets map[string]*bucket
}

// bucket is one rate limit: each signed-in session has its own, and
// everything without a session shares one, so no other process on this
// computer can use up the owner's.
type bucket struct {
	tokens   float64
	lastFill time.Time
}

func (s *Server) handlers() {
	s.once.Do(func() {
		s.byLevel = map[host.Level]http.Handler{}
		for _, l := range []host.Level{host.Look, host.Manage, host.StartRuns} {
			s.byLevel[l] = s.API.Handler(l, "web", nil)
		}
		s.buckets = map[string]*bucket{}
	})
}

// The rate limit: refills at rate a second up to burst.
const (
	rate  = 40.0
	burst = 200.0
)

func (s *Server) allow(r *http.Request) bool {
	key := ""
	if _, id, ok := s.signedIn(r); ok {
		key = hash(id)
	}
	s.limitMu.Lock()
	defer s.limitMu.Unlock()
	now := time.Now()
	b := s.buckets[key]
	if b == nil {
		if len(s.buckets) > 1000 {
			// Sessions that ended leave their buckets: start afresh.
			s.buckets = map[string]*bucket{}
		}
		b = &bucket{tokens: burst, lastFill: now}
		s.buckets[key] = b
	}
	b.tokens = min(burst, b.tokens+now.Sub(b.lastFill).Seconds()*rate)
	b.lastFill = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// hostOK reports whether a Host header names this listener.
func (s *Server) hostOK(h string) bool {
	if h == s.Addr {
		return true
	}
	_, port, err := net.SplitHostPort(s.Addr)
	if err != nil {
		return false
	}
	hh, hp, err := net.SplitHostPort(h)
	return err == nil && hp == port && (hh == "localhost" || hh == "127.0.0.1" || hh == "::1")
}

func headers(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", CSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
}

func jsonOut(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ServeHTTP checks the request and passes it on.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handlers()
	headers(w)
	if !s.hostOK(r.Host) {
		http.Error(w, "this address isn't AFK's", http.StatusMisdirectedRequest)
		return
	}
	if s.On != nil && !s.On() {
		http.Error(w, "the web UI is off (web.enabled)", http.StatusServiceUnavailable)
		return
	}
	if !s.allow(r) {
		w.Header().Set("Retry-After", "1")
		jsonOut(w, http.StatusTooManyRequests, map[string]string{"error": "too many requests; slow down"})
		return
	}
	p := r.URL.Path
	switch {
	case p == "/signin":
		s.signIn(w, r)
		return
	case p == "/v1/afk/web/session":
		s.session(w, r)
		return
	case strings.HasPrefix(p, "/v1/afk/web/") && s.Extra[p] != nil && r.Method == http.MethodGet:
		// Public: what the sign-in page draws.
		s.Extra[p](w, r)
		return
	case strings.HasPrefix(p, "/v1/"):
		sess, id, ok := s.signedIn(r)
		if !ok {
			jsonOut(w, http.StatusUnauthorized, map[string]string{"error": "sign in first: run afk web open"})
			return
		}
		// A page elsewhere (another port on this computer counts as the
		// same site) can't read what a GET returns, but some GETs start
		// a CLI or git: only this listener's own page, or a link typed
		// in, may ask.
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			jsonOut(w, http.StatusForbidden, map[string]string{"error": "this request came from another page"})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !s.sameOrigin(r) {
				jsonOut(w, http.StatusForbidden, map[string]string{"error": "this change came from another page"})
				return
			}
			if !sameToken(r.Header.Get(CSRFHeader), sess.CSRF) {
				jsonOut(w, http.StatusForbidden, map[string]string{"error": "this change is missing its CSRF token; reload the page"})
				return
			}
			if p == "/v1/afk/web/signout" && r.Method == http.MethodPost {
				err := s.Auth.End(id)
				http.SetCookie(w, &http.Cookie{Name: Cookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
				if err != nil {
					jsonOut(w, http.StatusInternalServerError, map[string]string{"error": "signed out until afk host stops, but the sessions file wasn't saved: " + err.Error()})
					return
				}
				jsonOut(w, http.StatusOK, map[string]bool{"signed_out": true})
				return
			}
		}
		level := host.Look
		if s.Level != nil {
			level = s.Level()
		}
		h := s.byLevel[level]
		if h == nil {
			h = s.byLevel[host.Look]
		}
		if p == "/v1/afk/events" {
			// A stream stays open: it ends when its session does.
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			go s.watch(ctx, cancel, id)
			r = r.WithContext(ctx)
		}
		h.ServeHTTP(w, r)
		return
	}
	s.files(w, r)
}

// watch ends a stream once its session is signed out or runs out.
// watchEvery is how often an open stream checks its session and
// web.enabled; a sign-out also wakes it at once.
var watchEvery = 5 * time.Second

func (s *Server) watch(ctx context.Context, cancel func(), id string) {
	t := time.NewTicker(watchEvery)
	defer t.Stop()
	for {
		ended := s.Auth.Ended()
		select {
		case <-ctx.Done():
			return
		case <-ended:
		case <-t.C:
		}
		if _, ok := s.Auth.Session(id); !ok || (s.On != nil && !s.On()) {
			cancel()
			return
		}
	}
}

func (s *Server) signedIn(r *http.Request) (Session, string, bool) {
	c, err := r.Cookie(Cookie)
	if err != nil {
		return Session{}, "", false
	}
	sess, ok := s.Auth.Session(c.Value)
	return sess, c.Value, ok
}

// sameOrigin reports whether a change came from this listener's own page.
func (s *Server) sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		// A browser sends Origin on every POST from a page; a request
		// without one didn't come from a page, but nor did it carry the
		// cookie past SameSite: refuse it all the same.
		return false
	}
	return o == "http://"+r.Host
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// The link is 256 random bits, which no one guesses: a bad one just
	// opens nothing.
	id, ok := s.Auth.Redeem(r.URL.Query().Get("t"))
	if !ok {
		http.Redirect(w, r, "/?signin=used", http.StatusSeeOther)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: Cookie, Value: id, Path: "/", MaxAge: int(SessionLife.Seconds()), HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	sess, _, ok := s.signedIn(r)
	out := map[string]any{"signed_in": ok, "listen": s.Addr, "machine": s.API.Machine}
	if !ok {
		jsonOut(w, http.StatusUnauthorized, out)
		return
	}
	level := host.Look
	if s.Level != nil {
		level = s.Level()
	}
	out["csrf"] = sess.CSRF
	out["expires"] = sess.Expires.UTC().Format(time.RFC3339)
	out["control"] = map[host.Level]string{host.Look: "look", host.Manage: "manage", host.StartRuns: "manage+start-runs"}[level]
	jsonOut(w, http.StatusOK, out)
}

// files serves the web app: a file that exists as itself, anything else
// as index.html, so a link to any view opens the app on that view
// (but a missing asset or logo is a 404).
func (s *Server) files(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "", http.StatusMethodNotAllowed)
		return
	}
	if s.Files == nil {
		http.Error(w, "this afk was built without its web app", http.StatusNotFound)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" || name == "index.html" {
		s.index(w, r)
		return
	}
	// A missing file under the app's own folders is missing: the app's
	// page there would be read as a broken image or script.
	asset := strings.HasPrefix(name, "assets/") || strings.HasPrefix(name, "logos/")
	f, err := s.Files.Open(name)
	if err != nil {
		if asset {
			http.NotFound(w, r)
			return
		}
		s.index(w, r)
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.IsDir() {
		if asset {
			http.NotFound(w, r)
			return
		}
		s.index(w, r)
		return
	}
	if strings.HasPrefix(name, "assets/") {
		// Their names carry a hash of what's in them.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeFileFS(w, r, s.Files, name)
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	b, err := fs.ReadFile(s.Files, "index.html")
	if err != nil {
		http.Error(w, "this afk was built without its web app", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(b)
}
