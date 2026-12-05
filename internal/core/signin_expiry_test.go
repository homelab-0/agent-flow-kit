package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// discovery.auto is off, so a kept answer is reused for as long as the
// login file is the same. Grok's token runs out without the file
// changing: the "signed in" kept from before then must not be given
// after it, or an expired login stays "available" and routes.
func TestASignInKeptBeforeTheTokenRanOutIsAskedAgain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	home, bin := t.TempDir(), t.TempDir()
	answer := filepath.Join(bin, "answer")
	stub := "#!/bin/sh\n[ \"$1\" = models ] && cat \"" + answer + "\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "grok"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	say := func(s string) {
		if err := os.WriteFile(answer, []byte(s+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Unix(1_800_000_000, 0)
	expires := now.Add(time.Hour).Unix()
	if err := os.MkdirAll(filepath.Join(home, ".grok"), 0o700); err != nil {
		t.Fatal(err)
	}
	login := fmt.Sprintf(`{"https://auth.x.ai":{"key":"tok-xxxxxxxxxxxxxxxxxxxxxxxx","user_id":"u1","expires_at":%d}}`, expires)
	if err := os.WriteFile(filepath.Join(home, ".grok", "auth.json"), []byte(login), 0o600); err != nil {
		t.Fatal(err)
	}
	mk := func() *Core {
		return &Core{Home: home, Live: true, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin}}
	}
	ctx := context.Background()
	say("You are logged in with grok.com.")
	if in, known := mk().signedIn(false)(ctx, "grok"); !in || !known {
		t.Fatalf("first answer: in %v known %v", in, known)
	}
	// Still before the expiry: the kept answer stands, Grok isn't asked.
	say("You are not authenticated.")
	if in, _ := mk().signedIn(false)(ctx, "grok"); !in {
		t.Fatal("a kept answer from before the expiry was not reused before it")
	}
	// Two hours on, the token has run out and Grok says so.
	now = now.Add(2 * time.Hour)
	if in, known := mk().signedIn(false)(ctx, "grok"); in || !known {
		t.Errorf("after the token ran out: in %v known %v, want Grok asked again and signed out", in, known)
	}
}
