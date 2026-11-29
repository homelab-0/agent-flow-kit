package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// signInTTL is how long a kept sign-in answer is reused by a command
// that is run over and over.
const signInTTL = 5 * time.Minute

// signInEntry is one kept answer and the binary it came from: whether a
// CLI's status command said it is signed in, or (for Codex) which kind
// of sign-in it reported. Nothing of the login itself is in it.
type signInEntry struct {
	In    bool   `json:"signed_in,omitempty"`
	Mode  string `json:"mode,omitempty"`
	At    int64  `json:"at"`
	Bin   string `json:"bin"`
	Mtime string `json:"mtime"`
}

// signInPath is where sign-in answers are kept between runs:
// AFK_SIGNIN_FILE, else ~/.config/afk/state/signin.json.
func signInPath(home string, getenv func(string) string) string {
	if getenv != nil {
		if p := getenv("AFK_SIGNIN_FILE"); p != "" {
			return p
		}
	}
	return filepath.Join(home, ".config", "afk", "state", "signin.json")
}

func (c *Core) readSignIns() map[string]signInEntry {
	m := map[string]signInEntry{}
	if b, err := os.ReadFile(signInPath(c.Home, c.Getenv)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	if m == nil {
		m = map[string]signInEntry{}
	}
	return m
}

// binOf is a CLI's binary and when it last changed.
func (c *Core) binOf(a harness.Adapter) (bin, mtime string) {
	bin = harness.Locate(c.Harness, a)
	if bin == "" {
		return "", ""
	}
	if fi, err := os.Stat(bin); err == nil {
		mtime = strconv.FormatInt(fi.ModTime().UnixNano(), 10)
	}
	return bin, mtime
}

// keptSignIn is the answer kept under key, when this run may use it: the
// CLI's binary is the one that gave it, and either discovery.auto is off
// (the last answer stands until the next scan) or this run reuses
// answers and it is under five minutes old.
func (c *Core) keptSignIn(key string, a harness.Adapter, auto bool) (signInEntry, bool) {
	if auto && !c.ReuseSignIn {
		return signInEntry{}, false
	}
	e, ok := c.readSignIns()[key]
	if !ok || e.At <= 0 {
		return signInEntry{}, false
	}
	bin, mt := c.binOf(a)
	now := c.now().Unix()
	if bin == "" || e.Bin != bin || e.Mtime != mt || now < e.At {
		return signInEntry{}, false
	}
	if auto && now-e.At >= int64(signInTTL/time.Second) {
		return signInEntry{}, false
	}
	return e, true
}

// keepSignIn writes an answer down for later runs.
func (c *Core) keepSignIn(key string, a harness.Adapter, e signInEntry) {
	e.Bin, e.Mtime = c.binOf(a)
	if e.Bin == "" {
		return
	}
	e.At = c.now().Unix()
	c.signMu.Lock()
	defer c.signMu.Unlock()
	m := c.readSignIns()
	m[key] = e
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	p := signInPath(c.Home, c.Getenv)
	if os.MkdirAll(filepath.Dir(p), 0o700) == nil {
		_ = statefile.WriteJSON(p, b)
	}
}

// ForgetSignIns drops every kept sign-in answer, so each CLI is asked
// again: after a scan, and after a sign-in AFK ran.
func ForgetSignIns(home string, getenv func(string) string) error {
	err := os.Remove(signInPath(home, getenv))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
