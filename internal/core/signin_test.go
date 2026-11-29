package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// A status bar runs afk pools --line every minute. Each run is a new
// process, and none of them starts a CLI's status command when another
// run asked in the last five minutes. An ordinary run still asks: the
// person may have signed in a moment ago.
func TestAPolledCommandReusesSignInAnswers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	home, bin := t.TempDir(), t.TempDir()
	log := filepath.Join(bin, "calls")
	exit := filepath.Join(bin, "exit")
	stub := "#!/bin/sh\necho \"$*\" >> \"" + log + "\"\nif [ \"$1 $2\" = \"auth status\" ]; then exit $(cat \"" + exit + "\"); fi\nif [ \"$1 $2\" = \"login status\" ]; then echo 'Logged in using ChatGPT'; fi\n"
	for _, n := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	signOut := func(out bool) {
		code := "0"
		if out {
			code = "1"
		}
		if err := os.WriteFile(exit, []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	signOut(false)
	now := time.Unix(1_800_000_000, 0)
	mk := func(reuse bool) *Core {
		return &Core{Home: home, Live: true, ReuseSignIn: reuse, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin}}
	}
	calls := func(what string) int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), what)
	}
	ctx := context.Background()
	ask := func(c *Core, auto bool) (bool, bool) { return c.signedIn(auto)(ctx, "claude") }

	if in, known := ask(mk(true), true); !in || !known || calls("auth status") != 1 {
		t.Fatalf("first: in %v known %v, %d calls", in, known, calls("auth status"))
	}
	// A minute later, another process: the answer is reused.
	now = now.Add(time.Minute)
	if in, known := ask(mk(true), true); !in || !known || calls("auth status") != 1 {
		t.Errorf("a minute later: in %v known %v, %d calls (want still 1)", in, known, calls("auth status"))
	}
	// An ordinary run asks the CLI itself.
	signOut(true)
	if in, known := ask(mk(false), true); in || !known || calls("auth status") != 2 {
		t.Errorf("an ordinary run: in %v known %v, %d calls (want 2)", in, known, calls("auth status"))
	}
	// And what it learned is what the next polled run sees.
	if in, _ := ask(mk(true), true); in || calls("auth status") != 2 {
		t.Errorf("the polled run after it: in %v, %d calls", in, calls("auth status"))
	}
	// Five minutes on, the answer is too old.
	now = now.Add(5 * time.Minute)
	if ask(mk(true), true); calls("auth status") != 3 {
		t.Errorf("after five minutes: %d calls (want 3)", calls("auth status"))
	}
	// A new binary is asked whatever was kept for the old one.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(bin, "claude"), later, later); err != nil {
		t.Fatal(err)
	}
	if ask(mk(true), true); calls("auth status") != 4 {
		t.Errorf("after the CLI was updated: %d calls (want 4)", calls("auth status"))
	}

	// With discovery.auto off the last answer stands for every run,
	// whatever its age, until a scan.
	now = now.Add(48 * time.Hour)
	signOut(false)
	if in, _ := ask(mk(false), false); in || calls("auth status") != 4 {
		t.Errorf("discovery.auto off: in %v, %d calls (want the kept answer and 4)", in, calls("auth status"))
	}
	if err := mk(false).ForgetAccounts(); err != nil {
		t.Fatal(err)
	}
	if in, _ := ask(mk(false), false); !in || calls("auth status") != 5 {
		t.Errorf("after a scan: in %v, %d calls (want 5)", in, calls("auth status"))
	}

	// Codex's kind of sign-in is kept the same way.
	mode := func(c *Core, auto bool) string { return c.codexLoginMode(auto)(ctx) }
	first := mode(mk(true), true)
	if first == "" || calls("login status") != 1 {
		t.Fatalf("codex: %q, %d calls", first, calls("login status"))
	}
	if got := mode(mk(true), true); got != first || calls("login status") != 1 {
		t.Errorf("codex again: %q, %d calls (want 1)", got, calls("login status"))
	}
	if mode(mk(false), true); calls("login status") != 2 {
		t.Errorf("codex, an ordinary run: %d calls (want 2)", calls("login status"))
	}
	// Nothing of a login is in the file: an answer, a time and the binary.
	b, err := os.ReadFile(filepath.Join(home, ".config", "afk", "state", "signin.json"))
	if err != nil || strings.Contains(string(b), "ChatGPT") {
		t.Errorf("signin.json: %v %s", err, b)
	}
}

// A CLI whose status command gave no answer (it was killed, or didn't
// answer in time) is asked again the next time: no answer is not an
// answer to keep.
func TestNoAnswerAboutASignInIsNotKept(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	home, bin := t.TempDir(), t.TempDir()
	log := filepath.Join(bin, "calls")
	// The status command dies without an exit code of its own.
	stub := "#!/bin/sh\necho \"$*\" >> \"" + log + "\"\nkill -9 $$\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	mk := func() *Core {
		return &Core{Home: home, Live: true, ReuseSignIn: true, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin}}
	}
	calls := func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), "auth status")
	}
	if in, known := mk().signedIn(true)(context.Background(), "claude"); in || known || calls() != 1 {
		t.Fatalf("a CLI that gave no answer: in %v known %v, %d calls", in, known, calls())
	}
	if b, err := os.ReadFile(filepath.Join(home, ".config", "afk", "state", "signin.json")); err == nil && strings.Contains(string(b), `"claude"`) {
		t.Errorf("kept an answer nobody gave: %s", b)
	}
	// The next run, a moment later, asks again.
	now = now.Add(time.Minute)
	if mk().signedIn(true)(context.Background(), "claude"); calls() != 2 {
		t.Errorf("the next run made %d calls in all, want 2", calls())
	}
}
