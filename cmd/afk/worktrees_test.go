package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

func TestPagerDoesNotHideVerificationFailure(t *testing.T) {
	// A successful pager with no input must not turn a failed
	// comparison into an empty (identical) result.
	cmd := exec.CommandContext(t.Context(), "git", "--version")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stale := errors.New("stale patch")
	if err := writePaged(cmd, in, func(io.Writer) error { return stale }); !errors.Is(err, stale) {
		t.Fatal(err)
	}
	r, w := io.Pipe()
	_ = r.Close()
	defer w.Close()
	p := &pagerInput{dst: w}
	for range 2 {
		if n, err := p.Write([]byte("patch")); err != nil || n != 5 {
			t.Fatal(n, err)
		}
	}
}

func TestWorktreesAndRunsCommands(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "init"}} {
		if args[0] == "add" {
			if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	root := worktree.Root("", os.Getenv)
	tr, err := worktree.Create(context.Background(), root, repo, "r-77", "serve")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tr.Path, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	// While the run is going, afk runs leaves it alone.
	if code := worktreesCmd(nil, &out, &errb); code != 0 || !strings.Contains(out.String(), "still running") {
		t.Fatalf("worktrees while running: %q", out.String())
	}
	if code := runsCmd([]string{"discard", "r-77"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "still going") {
		t.Fatalf("discard while running: %d %q", code, errb.String())
	}
	if _, _, err := worktree.Settle(context.Background(), root, &tr); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errb.Reset()
	if code := worktreesCmd(nil, &out, &errb); code != 0 || !strings.Contains(out.String(), "r-77  afk/r-77") || !strings.Contains(out.String(), "1 file changed") {
		t.Fatalf("worktrees: %d %q %q", code, out.String(), errb.String())
	}
	out.Reset()
	if code := runsCmd([]string{"diff", "r-77"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "+++ b/b.txt") {
		t.Fatalf("diff: %d %q %q", code, out.String(), errb.String())
	}
	out.Reset()
	if code := runsCmd([]string{"apply", "r-77", "--discard"}, &out, &errb); code != 0 {
		t.Fatalf("apply: %d %q %q", code, out.String(), errb.String())
	}
	if b, err := os.ReadFile(filepath.Join(repo, "b.txt")); err != nil || string(b) != "b\n" {
		t.Fatalf("b.txt = %q, %v", b, err)
	}
	if !strings.Contains(out.String(), "Removed the worktree and afk/r-77") {
		t.Fatalf("apply output %q", out.String())
	}
	out.Reset()
	errb.Reset()
	if code := runsCmd([]string{"discard", "r-77"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "no worktree for r-77") {
		t.Fatalf("discard after apply --discard: %d %q", code, errb.String())
	}
	if code := runsCmd([]string{"apply"}, &out, &errb); code != 2 {
		t.Fatalf("apply with no id: %d", code)
	}
	if code := runsCmd([]string{"merge", "r-1"}, &out, &errb); code != 2 {
		t.Fatalf("unknown command: %d", code)
	}
}
