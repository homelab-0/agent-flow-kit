package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// Review finding (items 3 and 12). docs/guides/pools.md, as rewritten in
// this commit: "calling this every minute starts a CLI at most once in
// five. With discovery.auto off the only thing it starts is each CLI's
// --version". Codex is installed and not signed in (or its status output
// names neither ChatGPT nor an API key). The pool probe asks for Codex's
// kind of sign-in whenever Codex is installed; "can't tell" is never kept,
// so `codex login status` is started on every run, with discovery.auto on
// or off.
func TestASignedOutCodexIsNotAskedForItsLoginKindEveryMinute(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	for _, auto := range []bool{true, false} {
		home, bin := t.TempDir(), t.TempDir()
		log := filepath.Join(bin, "calls")
		stub := "#!/bin/sh\necho \"$*\" >> \"" + log + "\"\nif [ \"$1 $2\" = \"login status\" ]; then echo 'Not logged in'; exit 1; fi\n"
		if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
		now := time.Unix(1_800_000_000, 0)
		mk := func() *Core {
			return &Core{Home: home, Live: true, ReuseSignIn: true, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin}}
		}
		calls := func() int {
			b, _ := os.ReadFile(log)
			return strings.Count(string(b), "login status")
		}
		ctx := context.Background()
		// One status-bar run: the probe asks both questions.
		run := func() {
			c := mk()
			c.signedIn(auto)(ctx, "codex")
			c.codexLoginMode(auto)(ctx)
		}
		run()
		first := calls()
		for i := 0; i < 4; i++ {
			now = now.Add(time.Minute)
			run()
		}
		t.Logf("discovery.auto %v: %d starts of `codex login status` on the first run, %d more on the next four runs a minute apart", auto, first, calls()-first)
		if calls() != first {
			t.Errorf("discovery.auto %v: a status bar started `codex login status` %d more times in four minutes, want 0", auto, calls()-first)
		}
	}
}

// loginStub is a `claude` whose `auth status` exits with the code in a
// file and, when touch is set, writes the login file first: a sign-in
// that finished while the CLI was being asked.
func loginStub(t *testing.T, touch bool) (home, bin string, signOut func(bool), calls func() int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	home, bin = t.TempDir(), t.TempDir()
	log, exit := filepath.Join(bin, "calls"), filepath.Join(bin, "exit")
	login := filepath.Join(home, ".claude", ".credentials.json")
	if err := os.MkdirAll(filepath.Dir(login), 0o700); err != nil {
		t.Fatal(err)
	}
	write := ""
	if touch {
		write = "echo stub-login-file >> \"" + login + "\"; "
	}
	stub := "#!/bin/sh\necho \"$*\" >> \"" + log + "\"\nif [ \"$1 $2\" = \"auth status\" ]; then " + write + "exit $(cat \"" + exit + "\"); fi\n"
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

// discovery.auto is off, so a kept answer stands until the next scan.
// It is an answer about one login file: when that file is written over,
// the CLI is asked again.
func TestAKeptAnswerEndsWhenTheLoginFileChanges(t *testing.T) {
	home, bin, signOut, calls := loginStub(t, false)
	now := time.Unix(1_800_000_000, 0)
	ask := func() bool {
		c := &Core{Home: home, Live: true, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin}}
		in, _ := c.signedIn(false)(context.Background(), "claude")
		return in
	}
	signOut(true)
	if first, second := ask(), ask(); first || second || calls() != 1 {
		t.Fatalf("signed out, asked twice: the CLI was started %d times, want 1", calls())
	}
	// The person signs in with the CLI itself: its login file appears.
	login := filepath.Join(home, ".claude", ".credentials.json")
	if err := os.WriteFile(login, []byte("stub-login-file-one"), 0o600); err != nil {
		t.Fatal(err)
	}
	signOut(false)
	now = now.Add(time.Hour)
	if !ask() || calls() != 2 {
		t.Errorf("after the login file appeared the kept \"signed out\" was given (the CLI was started %d times, want 2)", calls())
	}
	// Another account signs in: the same size, written later.
	fi, err := os.Stat(login)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(login, []byte("stub-login-file-two"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := fi.ModTime().Add(time.Second)
	if err := os.Chtimes(login, later, later); err != nil {
		t.Fatal(err)
	}
	signOut(true)
	now = now.Add(time.Hour)
	if ask() || calls() != 3 {
		t.Errorf("after the login file was written over the kept answer was given (the CLI was started %d times, want 3)", calls())
	}
}

// The login file changed while the CLI was being asked. Its answer is
// about a sign-in that may be gone, so it isn't kept and the next run
// asks again.
func TestAnAnswerGivenWhileTheLoginChangedIsNotKept(t *testing.T) {
	home, bin, signOut, calls := loginStub(t, true)
	now := time.Unix(1_800_000_000, 0)
	ask := func() {
		c := &Core{Home: home, Live: true, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin}}
		c.signedIn(false)(context.Background(), "claude")
	}
	signOut(true)
	ask()
	if got := readSignIns(signInPath(home, nil)).Answers; len(got) != 0 {
		t.Errorf("an answer given while the login file changed was kept: %+v", got)
	}
	now = now.Add(time.Minute)
	ask()
	if calls() != 2 {
		t.Errorf("the CLI was started %d times in two runs, want 2", calls())
	}
}

// A signin.json of another version is not read: its answers may mean
// something else.
func TestASignInFileOfAnotherVersionIsNotRead(t *testing.T) {
	home, bin, signOut, calls := loginStub(t, false)
	now := time.Unix(1_800_000_000, 0)
	ask := func() bool {
		c := &Core{Home: home, Live: true, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin}}
		in, _ := c.signedIn(false)(context.Background(), "claude")
		return in
	}
	signOut(false)
	if !ask() {
		t.Fatal("first")
	}
	path := signInPath(home, nil)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(string(b), signInSchema, "afk-signin/0", 1)
	if old == string(b) {
		t.Fatalf("no schema in %s", b)
	}
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	signOut(true)
	if ask() || calls() != 2 {
		t.Errorf("an answer from a signin.json of another version was given (the CLI was started %d times, want 2)", calls())
	}
	if got := readSignIns(path); got.Schema != signInSchema || len(got.Answers) != 1 {
		t.Errorf("the file wasn't started over: %+v", got)
	}
}

// Many AFK processes keep an answer at once. None is written over.
func TestAnswersKeptAtOnceAreAllKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "signin.json")
	const n = 6 // few: a writer that finds the lock held looks again a tenth of a second later
	done := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			done <- updateSignIns(path, func(doc *signIns) bool {
				// Long enough between the read and the write that two
				// writers without the lock would overlap.
				time.Sleep(2 * time.Millisecond)
				doc.Answers["cli-"+strconv.Itoa(i)] = signInEntry{In: true, At: int64(i + 1)}
				return true
			})
		}(i)
	}
	for i := 0; i < n; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if got := len(readSignIns(path).Answers); got != n {
		t.Errorf("%d writers left %d answers", n, got)
	}
}

// Codex couldn't be started: that is no answer about its sign-in, and
// nothing is kept of it. Its "signed out" is one, and is kept without a
// kind of sign-in.
func TestOnlyAnAnswerAboutCodexsLoginIsKept(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	now := time.Unix(1_800_000_000, 0)
	for script, kept := range map[string]bool{
		"#!/nonexistent/interpreter\n":                false,
		"#!/bin/sh\necho 'Not logged in'\nexit 1\n":   true,
		"#!/bin/sh\necho 'Logged in using ChatGPT'\n": true,
	} {
		home, bin := t.TempDir(), t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		c := &Core{Home: home, Live: true, ReuseSignIn: true, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin}}
		mode := c.codexLoginMode(true)(context.Background())
		e, ok := readSignIns(signInPath(home, nil)).Answers["codex:login"]
		if ok != kept || e.Mode != mode {
			t.Errorf("%q: mode %q, kept %v as %q; want kept %v", script, mode, ok, e.Mode, kept)
		}
	}
	// A look that was called off is not kept either.
	home, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\necho 'Not logged in'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := &Core{Home: home, Live: true, ReuseSignIn: true, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin}}
	c.codexLoginMode(true)(ctx)
	if got := readSignIns(signInPath(home, nil)).Answers; len(got) != 0 {
		t.Errorf("a look that was called off was kept: %+v", got)
	}
}

// The CLI was replaced while it was being asked (an update finished).
// The answer is the old program's and isn't kept as the new one's.
func TestAnAnswerFromAReplacedCLIIsNotKept(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	home, bin := t.TempDir(), t.TempDir()
	self := filepath.Join(bin, "claude")
	// The stub sets its own time forward while it answers.
	stub := "#!/bin/sh\nif [ \"$1 $2\" = \"auth status\" ]; then touch -t 203001010000 \"" + self + "\"; exit 1; fi\n"
	if err := os.WriteFile(self, []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	c := &Core{Home: home, Live: true, Now: func() time.Time { return now }, Harness: harness.Env{Home: home, BinDir: bin}}
	if in, known := c.signedIn(false)(context.Background(), "claude"); in || !known {
		t.Fatalf("signed in %v, known %v", in, known)
	}
	if got := readSignIns(signInPath(home, nil)).Answers; len(got) != 0 {
		t.Errorf("an answer given while the CLI was replaced was kept: %+v", got)
	}
}
