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

func statusStub(t *testing.T, slow bool) (home, bin string, signOut func(bool), calls func() int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	home, bin = t.TempDir(), t.TempDir()
	log := filepath.Join(bin, "calls")
	exit := filepath.Join(bin, "exit")
	sleep := ""
	if slow {
		sleep = "sleep 1; "
	}
	// The status command answers from the state it found when it started.
	stub := "#!/bin/sh\necho \"$*\" >> \"" + log + "\"\nif [ \"$1 $2\" = \"auth status\" ]; then code=$(cat \"" + exit + "\"); " + sleep + "exit $code; fi\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	signOut = func(out bool) {
		code := "0"
		if out {
			code = "1"
		}
		if err := os.WriteFile(exit, []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	calls = func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), "auth status")
	}
	return
}

// discovery.auto is off. The person signs in with `afk harness login`
// while a status bar's afk pools --line is in the middle of asking the
// CLI. The status bar's run got "signed out" (true when it asked) and
// writes it down after the login cleared the file. From then on every
// command says the CLI is signed out, without asking, until a scan.
func TestAnAnswerFromBeforeASignInIsNotKept(t *testing.T) {
	home, bin, signOut, calls := statusStub(t, true)
	signOut(true)
	now := time.Unix(1_800_000_000, 0)
	mk := func(reuse bool) *Core {
		return &Core{Home: home, Live: true, ReuseSignIn: reuse, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin}}
	}
	ctx := context.Background()
	done := make(chan bool)
	go func() {
		in, _ := mk(true).signedIn(false)(ctx, "claude") // the status bar
		done <- in
	}()
	time.Sleep(300 * time.Millisecond)
	// afk harness login: the CLI's own sign-in finishes, AFK forgets.
	signOut(false)
	if err := ForgetSignIns(home, nil); err != nil {
		t.Fatal(err)
	}
	<-done
	now = now.Add(24 * time.Hour)
	before := calls()
	in, known := mk(false).signedIn(false)(ctx, "claude") // plain afk, a day later
	t.Logf("a day after signing in: signed in %v, known %v, CLI asked %d more times", in, known, calls()-before)
	if !in {
		t.Errorf("a day after afk harness login, AFK says the CLI is signed out and did not ask it")
	}
}

// The kept answer is for whichever login the CLI was looking at. With
// CLAUDE_CONFIG_DIR pointing at another account's folder, the answer
// kept for the first one is given.
func TestAKeptAnswerIsForOneConfigDir(t *testing.T) {
	home, bin, signOut, calls := statusStub(t, false)
	now := time.Unix(1_800_000_000, 0)
	mk := func(dir string) *Core {
		env := func(k string) string {
			if k == "CLAUDE_CONFIG_DIR" {
				return dir
			}
			return ""
		}
		return &Core{Home: home, Getenv: env, Live: true, ReuseSignIn: true, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin, Getenv: env}}
	}
	ctx := context.Background()
	signOut(false) // the personal account is signed in
	if in, _ := mk("").signedIn(true)(ctx, "claude"); !in {
		t.Fatal("first")
	}
	signOut(true) // the work account's folder has no login
	in, _ := mk(filepath.Join(home, "work")).signedIn(true)(ctx, "claude")
	t.Logf("other config dir: signed in %v, CLI asked %d times in all", in, calls())
	if in {
		t.Errorf("the answer for one config dir was given for another")
	}
}
