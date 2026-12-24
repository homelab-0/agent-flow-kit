package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// signInTTL is how long a kept sign-in answer is reused by a command
// that is run over and over.
const signInTTL = 5 * time.Minute

// signInSchema is the version of signin.json.
const signInSchema = "afk-signin/1"

// signInEntry is one kept answer and what it was an answer about:
// whether a CLI's status command said it is signed in, or (for Codex)
// which kind of sign-in it reported, with the binary that said so and a
// mark of the login it was looking at. Nothing of the login itself is in
// it.
type signInEntry struct {
	In    bool   `json:"signed_in,omitempty"`
	Mode  string `json:"mode,omitempty"`
	At    int64  `json:"at"`
	Bin   string `json:"bin"`
	Mtime string `json:"mtime"`
	// Login is harness.LoginMark when the CLI was asked.
	Login string `json:"login,omitempty"`
}

// signIns is signin.json.
type signIns struct {
	Schema string `json:"schema"`
	// Cleared counts how often the answers were dropped (a scan, a
	// sign-in AFK ran). An answer a CLI was asked for before the last
	// time is not kept.
	Cleared int64                  `json:"cleared"`
	Answers map[string]signInEntry `json:"answers"`
}

// signInPath is where sign-in answers are kept between runs:
// AFK_SIGNIN_FILE, else signin.json in AFK's state folder (package statedir).
func signInPath(home string, getenv func(string) string) string {
	if getenv != nil {
		if p := getenv("AFK_SIGNIN_FILE"); p != "" {
			return p
		}
	}
	return filepath.Join(statedir.Dir(home, getenv), "signin.json")
}

func readSignIns(path string) signIns {
	var doc signIns
	if b, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(b, &doc) != nil || doc.Schema != signInSchema {
			doc = signIns{}
		}
	}
	doc.Schema = signInSchema
	if doc.Answers == nil {
		doc.Answers = map[string]signInEntry{}
	}
	return doc
}

// Parallel CLI probes in this process can wake each other immediately.
// Only the current writer for a path competes for the on-disk lock.
var signInWriters sync.Map // path -> chan struct{}, closed on release

func updateSignIns(ctx context.Context, path string, fn func(doc *signIns) bool) error {
	deadline := time.Now().Add(2 * time.Second)
	done := make(chan struct{})
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Until(deadline) <= 0 {
			return statefile.ErrBusy
		}
		other, loaded := signInWriters.LoadOrStore(path, done)
		if !loaded {
			break
		}
		select {
		case <-other.(chan struct{}):
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Until(deadline)):
			return statefile.ErrBusy
		}
	}
	defer func() {
		signInWriters.Delete(path)
		close(done)
	}()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	lk, err := statefile.AcquireContext(ctx, path+".lock", time.Until(deadline), 10*time.Second)
	if err != nil {
		return err
	}
	defer lk.Release()
	doc := readSignIns(path)
	if err := ctx.Err(); err != nil {
		return err
	}
	if !fn(&doc) {
		return nil
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return statefile.WriteJSON(path, b)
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

// signInAsk is what was so just before a CLI was asked about its
// sign-in. Its answer is kept only if all of it still is afterwards.
type signInAsk struct {
	cleared    int64
	login      string
	bin, mtime string
}

// beforeSignIn notes what is so now, before the CLI is asked.
func (c *Core) beforeSignIn(a harness.Adapter) signInAsk {
	ask := signInAsk{cleared: readSignIns(signInPath(c.Home, c.Getenv)).Cleared, login: harness.LoginMark(c.Harness, a)}
	ask.bin, ask.mtime = c.binOf(a)
	return ask
}

// keptSignIn is the answer kept under key, when this run may use it: the
// CLI's binary is the one that gave it, the login it looks at is the one
// it was asked about (the same file, unchanged), and either
// discovery.auto is off (the last answer stands until the next scan) or
// this run reuses answers and it is under five minutes old.
func (c *Core) keptSignIn(key string, a harness.Adapter, auto bool) (signInEntry, bool) {
	if auto && !c.ReuseSignIn {
		return signInEntry{}, false
	}
	e, ok := readSignIns(signInPath(c.Home, c.Getenv)).Answers[key]
	if !ok || e.At <= 0 {
		return signInEntry{}, false
	}
	bin, mt := c.binOf(a)
	now := c.now().Unix()
	if bin == "" || e.Bin != bin || e.Mtime != mt || now < e.At {
		return signInEntry{}, false
	}
	if e.Login != harness.LoginMark(c.Harness, a) {
		return signInEntry{}, false
	}
	if auto && now-e.At >= int64(signInTTL/time.Second) {
		return signInEntry{}, false
	}
	// A "signed in" given before the saved login's token ran out says
	// nothing about now: the CLI is asked again. With discovery.auto off
	// the answer was otherwise reused for as long as the file stayed
	// the same, so an expired Grok login stayed "available".
	if e.In {
		if exp := harness.LoginExpires(c.Harness, a.Name); exp > 0 && exp <= now && e.At < exp {
			return signInEntry{}, false
		}
	}
	return e, true
}

// keepSignIn writes an answer down for later runs. An answer the CLI was
// asked for before the answers were last dropped, or while its login
// file changed, is about a sign-in that may be gone: it isn't kept. Nor
// is one given while the CLI itself was replaced (an update): it is the
// old program's answer, and would be kept as the new one's. Return whether
// the answer is fresh for the in-memory memo, even if saving it failed.
func (c *Core) keepSignIn(ctx context.Context, key string, a harness.Adapter, e signInEntry, asked signInAsk) bool {
	e.At = c.now().Unix()
	// Check both boundaries. A transient change visible now can be
	// reversed during the wait, or the login can change while queued.
	e.Bin = harness.Locate(c.Harness, a)
	before, err := os.Stat(e.Bin)
	if err != nil || !before.Mode().IsRegular() {
		return false
	}
	e.Mtime = strconv.FormatInt(before.ModTime().UnixNano(), 10)
	e.Login = harness.LoginMark(c.Harness, a)
	if e.Bin != asked.bin || e.Mtime != asked.mtime || e.Login != asked.login {
		return false
	}
	fresh := false
	err = updateSignIns(ctx, signInPath(c.Home, c.Getenv), func(doc *signIns) bool {
		// Recheck the resolved file directly. Resolving the CLI again here
		// could run mise while every other writer waits for us.
		fi, err := os.Stat(e.Bin)
		if doc.Cleared != asked.cleared || err != nil || !os.SameFile(before, fi) ||
			fi.Mode() != before.Mode() || !fi.ModTime().Equal(before.ModTime()) ||
			harness.LoginMark(c.Harness, a) != e.Login || ctx.Err() != nil {
			return false
		}
		fresh = true
		doc.Answers[key] = e
		return true
	})
	if err != nil && !fresh && ctx.Err() == nil {
		// No lock was acquired. A read-only cache can still use a fresh
		// memo. Any slow executable lookup is outside both locks.
		fresh = c.beforeSignIn(a) == asked
	}
	// Disk readers resolve the current CLI themselves. The memo must
	// also reject an earlier PATH match installed while we were queued.
	return fresh && ctx.Err() == nil && harness.Locate(c.Harness, a) == e.Bin && ctx.Err() == nil
}

// ForgetSignIns drops every kept sign-in answer, so each CLI is asked
// again: after a scan, and after a sign-in AFK ran. An answer a CLI is
// being asked for right now is not kept either.
func ForgetSignIns(home string, getenv func(string) string) error {
	return updateSignIns(context.Background(), signInPath(home, getenv), func(doc *signIns) bool {
		doc.Cleared++
		doc.Answers = map[string]signInEntry{}
		return true
	})
}
