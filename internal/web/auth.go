// Package web is the browser's way into afk host: the control listener
// on 127.0.0.1, the one-time sign-in link and the session it turns into,
// the checks every request passes (Host, Origin, CSRF, a rate limit), and
// the web app's own files, built into the binary.
package web

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"os"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// LinkLife is how long a sign-in link works, and SessionLife how long the
// session it opens lasts.
const (
	LinkLife    = 2 * time.Minute
	SessionLife = 30 * 24 * time.Hour
)

// Auth keeps the sign-in links and the sessions. Links live in memory
// only. Sessions are kept in a file (mode 600) as hashes, so a host that
// restarts doesn't sign everyone out, and the file never holds a cookie
// that works.
type Auth struct {
	// Path is the sessions file; "" keeps them in memory.
	Path string
	Now  func() time.Time

	mu       sync.Mutex
	links    map[string]time.Time
	sessions map[string]session
	loaded   bool
	// fails are the times of recent bad sign-in attempts.
	fails []time.Time
}

type session struct {
	Expires time.Time `json:"expires"`
	CSRF    string    `json:"csrf"`
	Created time.Time `json:"created"`
}

// Session is a signed-in browser.
type Session struct {
	// CSRF is the token every change must carry in its header.
	CSRF    string
	Expires time.Time
}

func (a *Auth) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func token() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func (a *Auth) load() {
	if a.loaded {
		return
	}
	a.loaded = true
	a.links = map[string]time.Time{}
	a.sessions = map[string]session{}
	if a.Path == "" {
		return
	}
	b, err := os.ReadFile(a.Path)
	if err != nil {
		return
	}
	var kept map[string]session
	if json.Unmarshal(b, &kept) == nil {
		now := a.now()
		for k, s := range kept {
			if s.Expires.After(now) && len(k) == 64 {
				a.sessions[k] = s
			}
		}
	}
}

func (a *Auth) save() {
	if a.Path == "" {
		return
	}
	b, err := json.Marshal(a.sessions)
	if err != nil {
		return
	}
	_ = statefile.WriteFile(a.Path, b)
}

// NewLink makes a sign-in link's token: it works once, within LinkLife.
func (a *Auth) NewLink() (string, time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	now := a.now()
	for k, exp := range a.links {
		if !exp.After(now) {
			delete(a.links, k)
		}
	}
	t := token()
	exp := now.Add(LinkLife)
	a.links[hash(t)] = exp
	return t, exp
}

// Locked reports whether sign-ins are refused for now: after 10 bad
// links within 10 minutes, until the oldest of them is 10 minutes old.
func (a *Auth) Locked() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.locked(a.now())
}

func (a *Auth) locked(now time.Time) bool {
	kept := a.fails[:0]
	for _, t := range a.fails {
		if now.Sub(t) < 10*time.Minute {
			kept = append(kept, t)
		}
	}
	a.fails = kept
	return len(a.fails) >= 10
}

// Redeem turns a link's token into a session: it returns the session's
// cookie value. A token that is unknown, used or expired opens nothing,
// and counts towards the lock when count is true.
func (a *Auth) Redeem(t string, count bool) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	now := a.now()
	if a.locked(now) {
		return "", false
	}
	h := hash(t)
	exp, ok := a.links[h]
	delete(a.links, h)
	if !ok || !exp.After(now) || len(t) != 64 {
		if count {
			a.fails = append(a.fails, now)
		}
		return "", false
	}
	id := token()
	a.sessions[hash(id)] = session{Expires: now.Add(SessionLife), CSRF: token(), Created: now}
	a.save()
	return id, true
}

// Session is the session a cookie value opens.
func (a *Auth) Session(id string) (Session, bool) {
	if len(id) != 64 {
		return Session{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	s, ok := a.sessions[hash(id)]
	if !ok || !s.Expires.After(a.now()) {
		return Session{}, false
	}
	return Session{CSRF: s.CSRF, Expires: s.Expires}, true
}

// End signs a session out.
func (a *Auth) End(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	delete(a.sessions, hash(id))
	a.save()
}

// EndAll signs every browser out.
func (a *Auth) EndAll() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	n := len(a.sessions)
	a.sessions = map[string]session{}
	a.save()
	return n
}

// sameToken compares two tokens in constant time.
func sameToken(a, b string) bool {
	return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
