package web

import (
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

	once     sync.Once
	byLevel  map[host.Level]http.Handler
	limitMu  sync.Mutex
	tokens   float64
	lastFill time.Time
}

func (s *Server) handlers() {
	s.once.Do(func() {
		s.byLevel = map[host.Level]http.Handler{}
		for _, l := range []host.Level{host.Look, host.Manage, host.StartRuns} {
			s.byLevel[l] = s.API.Handler(l, "web", nil)
		}
		s.tokens = burst
	})
}

// The rate limit: refills at rate a second up to burst.
const (
	rate  = 40.0
	burst = 200.0
)

func (s *Server) allow() bool {
	s.limitMu.Lock()
	defer s.limitMu.Unlock()
	now := time.Now()
	if !s.lastFill.IsZero() {
		s.tokens = min(burst, s.tokens+now.Sub(s.lastFill).Seconds()*rate)
	}
	s.lastFill = now
	if s.tokens < 1 {
		return false
	}
	s.tokens--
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
	if !s.allow() {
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
				s.Auth.End(id)
				http.SetCookie(w, &http.Cookie{Name: Cookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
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
		h.ServeHTTP(w, r)
		return
	}
	s.files(w, r)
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
	// A page on another site can send a browser here too, but not without
	// saying so (Sec-Fetch-Site): its bad links don't count towards the
	// lock, or any page could lock you out. The link itself is 256 random
	// bits, which no page guesses.
	site := r.Header.Get("Sec-Fetch-Site")
	id, ok := s.Auth.Redeem(r.URL.Query().Get("t"), site != "cross-site" && site != "same-site")
	if !ok {
		why := "used"
		if s.Auth.Locked() {
			why = "locked"
		}
		http.Redirect(w, r, "/?signin="+why, http.StatusSeeOther)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: Cookie, Value: id, Path: "/", MaxAge: int(SessionLife.Seconds()), HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	sess, _, ok := s.signedIn(r)
	out := map[string]any{"signed_in": ok, "listen": s.Addr, "machine": s.API.Machine}
	if !ok {
		out["locked"] = s.Auth.Locked()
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
// as index.html, so a link to any view opens the app on that view.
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
	f, err := s.Files.Open(name)
	if err != nil {
		s.index(w, r)
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.IsDir() {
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
