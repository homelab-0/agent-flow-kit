package harness

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// codexStub is an Env whose only CLI is a `codex` that is the given
// script.
func codexStub(t *testing.T, script string) Env {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	home, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return Env{Home: home, BinDir: bin}
}

// Codex saying it is signed out is an answer, with no kind of sign-in in
// it. A codex that can't be started, a look that was called off, and
// words AFK doesn't know are no answer.
func TestCodexLoginTellsAnAnswerFromNone(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name, script, mode string
		answered           bool
	}{
		{"signed out", "#!/bin/sh\necho 'Not logged in'\nexit 1\n", "", true},
		{"the plan", "#!/bin/sh\necho 'Logged in using ChatGPT'\n", "chatgpt", true},
		{"a key", "#!/bin/sh\necho 'Logged in using an API key - sk-***'\n", "apikey", true},
		{"signed out, exit 0", "#!/bin/sh\necho 'Not logged in'\n", "", true},
		{"words it doesn't know", "#!/bin/sh\necho 'status: fine'\n", "", false},
		{"an error it doesn't know", "#!/bin/sh\necho \"error: unexpected argument 'status'\" >&2\nexit 2\n", "", false},
		{"can't start", "#!/nonexistent/interpreter\n", "", false},
	} {
		mode, answered := CodexLogin(ctx, codexStub(t, c.script))
		if mode != c.mode || answered != c.answered {
			t.Errorf("%s: mode %q answered %v, want %q %v", c.name, mode, answered, c.mode, c.answered)
		}
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if mode, answered := CodexLogin(stopped, codexStub(t, "#!/bin/sh\necho 'Logged in using ChatGPT'\n")); answered {
		t.Errorf("a look that was called off counts as an answer (mode %q)", mode)
	}
	if _, answered := CodexLogin(ctx, Env{Home: t.TempDir(), BinDir: t.TempDir()}); answered {
		t.Errorf("no codex installed counts as an answer")
	}
}

// The mark of a login is its file's path, size and time, so a login
// written over in place is another login.
func TestLoginMarkFollowsTheFile(t *testing.T) {
	home := t.TempDir()
	e := Env{Home: home}
	a, ok := Lookup("codex")
	if !ok {
		t.Fatal("no codex adapter")
	}
	none := LoginMark(e, a)
	file := filepath.Join(home, ".codex", "auth.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(body string) string {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoginMark(e, a)
	}
	first := write(`{"stub":"one"}`)
	if first == none {
		t.Errorf("a login that appeared has the mark of none: %q", first)
	}
	fi, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	// Same size, written a second later.
	if err := os.WriteFile(file, []byte(`{"stub":"two"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	later := fi.ModTime().Add(1e9)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	second := LoginMark(e, a)
	if second == first {
		t.Errorf("a login written over with the same size has the same mark")
	}
	// Another size, with the time put back.
	if err := os.WriteFile(file, []byte(`{"stub":"three"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	if third := LoginMark(e, a); third == second {
		t.Errorf("a login of another size at the same time has the same mark")
	}
	if got := LoginMark(Env{Home: home, Getenv: func(k string) string {
		if k == "CODEX_HOME" {
			return filepath.Join(home, "other")
		}
		return ""
	}}, a); got == LoginMark(e, a) {
		t.Errorf("another CODEX_HOME has the same mark")
	}
}
