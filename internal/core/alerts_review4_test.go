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

// discovery.auto is off, so a kept answer stands until the next scan.
// `codex login status` is killed once (a crash, the OOM killer). That is
// kept as "Codex names neither kind of sign-in", and from then on every
// run binds Codex to neither its plan nor an API key, without asking
// Codex again, though Codex would say "ChatGPT" the next time.
func TestACodexThatCrashedOnceIsAskedAgain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	home, bin := t.TempDir(), t.TempDir()
	log, crash := filepath.Join(bin, "calls"), filepath.Join(bin, "crash")
	stub := "#!/bin/sh\necho \"$*\" >> \"" + log + "\"\nif [ -e \"" + crash + "\" ]; then kill -9 $$; fi\necho 'Logged in using ChatGPT'\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	// Codex has a login file all along; it never changes.
	login := filepath.Join(home, ".codex", "auth.json")
	if err := os.MkdirAll(filepath.Dir(login), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(login, []byte("stub-login-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	ask := func() string {
		c := &Core{Home: home, Live: true, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin}}
		return c.codexLoginMode(false)(context.Background())
	}
	calls := func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), "login status")
	}
	if err := os.WriteFile(crash, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ask(); got != "" {
		t.Fatalf("a killed codex said %q", got)
	}
	if err := os.Remove(crash); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		now = now.Add(time.Hour)
		if got := ask(); got != "chatgpt" {
			t.Errorf("%d hours after `codex login status` was killed once, Codex's kind of sign-in is %q (codex was started %d times in all), want it asked again and \"chatgpt\"", i, got, calls())
		}
	}
}
