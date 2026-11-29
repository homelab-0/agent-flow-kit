package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// A server's op:// token is read from 1Password by the bridge, never by
// the CLIs, and kept only in memory: in the kernel keyring on Linux, so
// every bridge (one per CLI session) shares one read, and it expires once
// it has gone unused for the server's TokenIdle. One read at a time, under
// a lock, so several CLIs starting together bring up one 1Password prompt.

// TokenError says why a token couldn't be had, in words safe to show: it
// never holds the token, only op's own message about why it failed.
type TokenError struct {
	Kind string // locked, signed-out, no-app, not-found, no-op, failed
	Msg  string
}

func (e *TokenError) Error() string {
	switch e.Kind {
	case "locked":
		return "1Password didn't give the token (locked, or the prompt was dismissed or timed out). Unlock 1Password and approve the prompt, then call again"
	case "signed-out":
		return "1Password's CLI isn't signed in to this account. Sign in to the 1Password app, then call again"
	case "no-app":
		return "1Password's CLI can't reach the desktop app. Open 1Password and turn on Settings → Developer → Integrate with 1Password CLI, then call again"
	case "not-found":
		return "1Password has no such item or field: " + e.Msg
	case "no-op":
		return "the 1Password CLI (op) isn't installed or isn't on PATH"
	}
	return "1Password couldn't give the token: " + e.Msg
}

// opClass sorts op's error output into a TokenError.
func opClass(stderr string) *TokenError {
	msg := strings.TrimSpace(stderr)
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	// op prints "[ERROR] 2026/11/29 11:00:00 message".
	if strings.HasPrefix(msg, "[ERROR]") {
		f := strings.SplitN(msg, " ", 4)
		if len(f) == 4 {
			msg = f[3]
		}
	}
	if len(msg) > 240 {
		msg = msg[:240]
	}
	l := strings.ToLower(msg)
	switch {
	case strings.Contains(l, "dismissed"), strings.Contains(l, "timed out"), strings.Contains(l, "timeout"),
		strings.Contains(l, "locked"), strings.Contains(l, "authorization"):
		return &TokenError{"locked", msg}
	case strings.Contains(l, "not signed in"), strings.Contains(l, "not currently signed in"), strings.Contains(l, "sign in"),
		strings.Contains(l, "no accounts configured"), strings.Contains(l, "account is not"):
		return &TokenError{"signed-out", msg}
	case strings.Contains(l, "desktop app"), strings.Contains(l, "connecting to"), strings.Contains(l, "integration"):
		return &TokenError{"no-app", msg}
	case strings.Contains(l, "isn't an item"), strings.Contains(l, "not found"), strings.Contains(l, "could not find"),
		strings.Contains(l, "isn't a field"), strings.Contains(l, "no item"):
		return &TokenError{"not-found", msg}
	}
	return &TokenError{"failed", msg}
}

// Tokens gets op:// tokens, from the shared memory cache when it can.
type Tokens struct {
	// Read reads a reference from 1Password (op read). Tests replace it.
	Read func(ctx context.Context, ref, account string) (string, error)
	// Cache holds tokens between processes; nil keeps them in this
	// process only.
	Cache Cache
	// LockDir is where the one-read-at-a-time lock lives.
	LockDir string
	// Cooldown is how long a failed read is reused for automatic tries,
	// so that a dismissed prompt doesn't come straight back.
	Cooldown time.Duration
	Now      func() time.Time

	mu     sync.Mutex
	local  map[string]localTok
	failed map[string]failure
}

type localTok struct {
	tok  string
	seen time.Time
}

type failure struct {
	err error
	at  time.Time
}

// Cache is a memory store shared by the bridges, with entries that expire
// once unused for a while.
type Cache interface {
	// Get returns the entry and starts its idle time again.
	Get(key string, idle time.Duration) (string, bool)
	Put(key, val string, idle time.Duration) error
	Forget(key string)
}

// NewTokens is the Tokens AFK runs with: op on PATH, the kernel keyring
// where there is one, and the lock in the user's runtime directory.
func NewTokens() *Tokens {
	dir := runtimeDir()
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "afk-"+strconv.Itoa(os.Getuid()))
	}
	return &Tokens{Read: opRead, Cache: systemCache(), LockDir: filepath.Join(dir, "afk"), Cooldown: 30 * time.Second}
}

func (t *Tokens) now() time.Time {
	if t.Now == nil {
		return time.Now()
	}
	return t.Now()
}

// cacheKey names a server's token in the cache. The reference is hashed
// in, so a changed reference is a different entry.
func cacheKey(s Server) string {
	h := sha256.Sum256([]byte(s.OPAccount + "\x00" + s.BearerRef))
	return "afk-mcp:" + s.Name + ":" + hex.EncodeToString(h[:6])
}

// Cached returns the server's token if one is in memory, without asking
// 1Password.
func (t *Tokens) Cached(s Server) (string, bool) {
	k := cacheKey(s)
	if t.Cache != nil {
		if v, ok := t.Cache.Get(k, s.TokenIdle); ok {
			return v, true
		}
	}
	// A token the cache wouldn't take is kept here, in this process.
	t.mu.Lock()
	defer t.mu.Unlock()
	if l, ok := t.local[k]; ok && t.now().Sub(l.seen) < s.TokenIdle {
		l.seen = t.now()
		t.local[k] = l
		return l.tok, true
	}
	return "", false
}

// ForgetIf drops the server's cached token when it is still tok: the
// server turned tok away, and a newer one read meanwhile stays.
func (t *Tokens) ForgetIf(s Server, tok string) {
	if v, ok := t.Cached(s); ok && v != tok {
		return
	}
	t.Forget(s)
}

// Forget drops the server's cached token (the server turned it away).
func (t *Tokens) Forget(s Server) {
	k := cacheKey(s)
	if t.Cache != nil {
		t.Cache.Forget(k)
	}
	t.mu.Lock()
	delete(t.local, k)
	t.mu.Unlock()
}

// Get returns the server's token: from memory, else read from 1Password
// (which may show a prompt) and kept. retry false reuses a read that
// failed in the last Cooldown instead of asking again.
func (t *Tokens) Get(ctx context.Context, s Server, retry bool) (string, error) {
	if s.BearerRef == "" {
		return "", errors.New("this server's token isn't a 1Password reference")
	}
	if v, ok := t.Cached(s); ok {
		return v, nil
	}
	if _, ok := ctx.Deadline(); !ok {
		// Never wait on 1Password for ever.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
	}
	k := cacheKey(s)
	if !retry {
		t.mu.Lock()
		f, ok := t.failed[k]
		t.mu.Unlock()
		if ok && t.now().Sub(f.at) < t.Cooldown {
			return "", f.err
		}
	}
	if t.LockDir != "" {
		if err := privateDir(t.LockDir); err != nil {
			return "", &TokenError{"failed", err.Error()}
		}
		start := t.now()
		release, err := readLock(ctx, filepath.Join(t.LockDir, k+".lock"))
		if err != nil {
			return "", &TokenError{"locked", "another AFK bridge is still waiting on the 1Password prompt"}
		}
		defer release()
		// Another bridge may have read it while this one waited, or
		// tried and failed: then that prompt was the one for this try.
		if v, ok := t.Cached(s); ok {
			return v, nil
		}
		if f, ok := t.lastFailure(k); ok && !retry && !f.at.Before(start.Add(-t.Cooldown)) {
			return "", f.err
		}
	}
	v, err := t.Read(ctx, s.BearerRef, s.OPAccount)
	if err == nil && v == "" {
		err = &TokenError{"failed", "the field is empty"}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.failed == nil {
		t.failed, t.local = map[string]failure{}, map[string]localTok{}
	}
	if err != nil {
		t.failed[k] = failure{err, t.now()}
		t.recordFailure(k, err)
		return "", err
	}
	delete(t.failed, k)
	t.recordFailure(k, nil)
	if t.Cache == nil || t.Cache.Put(k, v, s.TokenIdle) != nil {
		t.local[k] = localTok{v, t.now()}
	}
	return v, nil
}

// opRead runs op read. The token goes from op's stdout into memory and
// nowhere else. The variables that would point op at a service account
// or a Connect server are left out, so it asks the desktop app.
func opRead(ctx context.Context, ref, account string) (string, error) {
	path, err := exec.LookPath("op")
	if err != nil {
		return "", &TokenError{Kind: "no-op"}
	}
	args := []string{"read", "--no-newline"}
	if account != "" {
		args = append(args, "--account", account)
	}
	args = append(args, ref)
	cmd := exec.CommandContext(ctx, path, args...)
	var env []string
	for _, kv := range os.Environ() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "OP_SERVICE_ACCOUNT_TOKEN", "OP_CONNECT_HOST", "OP_CONNECT_TOKEN", "OP_BIOMETRIC_UNLOCK_ENABLED":
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(opSessionEnv(env), "OP_BIOMETRIC_UNLOCK_ENABLED=true")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", &TokenError{"locked", "no answer from 1Password in time"}
		}
		return "", opClass(stderr.String())
	}
	return strings.TrimRight(out.String(), "\r\n"), nil
}

// recordFailure notes a failed read for the other bridges (its time and
// kind only), or clears the note when err is nil.
func (t *Tokens) recordFailure(k string, err error) {
	if t.LockDir == "" {
		return
	}
	p := filepath.Join(t.LockDir, k+".failed")
	if err == nil {
		_ = os.Remove(p)
		return
	}
	kind, msg := "failed", err.Error()
	var te *TokenError
	if errors.As(err, &te) {
		kind, msg = te.Kind, te.Msg
	}
	line := strconv.FormatInt(t.now().Unix(), 10) + "\t" + kind + "\t" + strings.ReplaceAll(msg, "\n", " ")
	_ = statefile.WriteFile(p, []byte(line))
}

func (t *Tokens) lastFailure(k string) (failure, bool) {
	if t.LockDir == "" {
		return failure{}, false
	}
	b, err := os.ReadFile(filepath.Join(t.LockDir, k+".failed"))
	if err != nil {
		return failure{}, false
	}
	f := strings.SplitN(string(b), "\t", 3)
	if len(f) != 3 {
		return failure{}, false
	}
	sec, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil || time.Unix(sec, 0).After(t.now().Add(time.Minute)) {
		return failure{}, false // a note from the future is no note
	}
	return failure{&TokenError{f[1], f[2]}, time.Unix(sec, 0)}, true
}

// privateDir makes dir if needed and checks it is this user's alone: a
// directory someone else made (in a shared /tmp) could hold notes that
// keep the bridges from asking 1Password.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || !ownedByMe(fi) {
		return fmt.Errorf("%s isn't a directory of yours", dir)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return os.Chmod(dir, 0o700)
	}
	return nil
}

// opSessionEnv fills in the desktop session variables op needs to reach
// the 1Password app when the CLI that started the bridge left them out
// (Codex passes an MCP server only a short list).
func opSessionEnv(env []string) []string {
	has := map[string]bool{}
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		has[name] = true
	}
	dir := runtimeDir()
	if dir == "" {
		return env
	}
	if !has["XDG_RUNTIME_DIR"] {
		env = append(env, "XDG_RUNTIME_DIR="+dir)
	}
	if bus := filepath.Join(dir, "bus"); !has["DBUS_SESSION_BUS_ADDRESS"] {
		if _, err := os.Stat(bus); err == nil {
			env = append(env, "DBUS_SESSION_BUS_ADDRESS=unix:path="+bus)
		}
	}
	return env
}
