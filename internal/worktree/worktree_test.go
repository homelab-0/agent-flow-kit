package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "a.txt"), "one\n")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "sub", "b.txt"), "two\n")
	write(t, filepath.Join(dir, ".gitignore"), "*.log\n")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCreateApplyDiscard(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	root := t.TempDir()
	// Uncommitted work in your checkout is not in the worktree and is
	// left alone.
	write(t, filepath.Join(dir, "a.txt"), "mine\n")
	tr, err := Create(ctx, root, dir, "r-01", "serve")
	if err != nil {
		t.Fatal(err)
	}
	if tr.Branch != "afk/r-01" || tr.Path != filepath.Join(root, "r-01") {
		t.Fatalf("tree = %+v", tr)
	}
	if got := read(t, filepath.Join(tr.Dir(), "a.txt")); got != "one\n" {
		t.Fatalf("worktree a.txt = %q, want the committed one", got)
	}
	// The run edits, adds and commits; an ignored file stays out.
	write(t, filepath.Join(tr.Path, "sub", "b.txt"), "two\nthree\n")
	write(t, filepath.Join(tr.Path, "new.txt"), "new\n")
	write(t, filepath.Join(tr.Path, "debug.log"), "noise\n")
	write(t, filepath.Join(tr.Path, "c.txt"), "c\n")
	run(t, tr.Path, "add", "c.txt")
	run(t, tr.Path, "commit", "-q", "-m", "run")
	// Still running: afk runs leaves it alone.
	if _, err := Apply(ctx, tr); err != ErrBusy {
		t.Fatalf("apply while running: %v", err)
	}
	if err := Discard(ctx, root, tr); err != ErrBusy {
		t.Fatalf("discard while running: %v", err)
	}
	kept, files, err := Settle(ctx, root, &tr)
	if err != nil || !kept {
		t.Fatal(kept, err)
	}
	if l, _ := Load(root, "r-01"); l.Running {
		t.Fatal("settled run still marked running")
	}
	if strings.Join(files, ",") != "c.txt,new.txt,sub/b.txt" {
		t.Fatalf("changes = %v", files)
	}
	// AFK staged nothing in the worktree's own index.
	if st := run(t, tr.Path, "status", "--porcelain"); !strings.Contains(st, "?? new.txt") || !strings.Contains(st, " M sub/b.txt") {
		t.Fatalf("worktree status changed:\n%s", st)
	}
	list, err := List(root)
	if err != nil || len(list) != 1 || list[0].Run != "r-01" {
		t.Fatalf("list = %v, %v", list, err)
	}
	got, err := Apply(ctx, tr)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("applied %v", got)
	}
	if read(t, filepath.Join(dir, "sub", "b.txt")) != "two\nthree\n" || read(t, filepath.Join(dir, "new.txt")) != "new\n" || read(t, filepath.Join(dir, "a.txt")) != "mine\n" {
		t.Fatal("apply didn't bring the changes in, or touched your own edit")
	}
	if _, err := os.Stat(filepath.Join(dir, "debug.log")); err == nil {
		t.Fatal("an ignored file was applied")
	}
	if err := Discard(ctx, root, tr); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tr.Path); !os.IsNotExist(err) {
		t.Fatal("worktree still there")
	}
	if br := run(t, dir, "branch", "--list", "afk/*"); strings.TrimSpace(br) != "" {
		t.Fatalf("branch left: %s", br)
	}
	if list, _ := List(root); len(list) != 0 {
		t.Fatalf("list after discard = %v", list)
	}
}

func TestApplyAllOrNothing(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	root := t.TempDir()
	tr, err := Create(ctx, root, dir, "r-02", "")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tr.Path, "new.txt"), "new\n")
	write(t, filepath.Join(tr.Path, "a.txt"), "theirs\n")
	// Your copy of a.txt moved on meanwhile: the patch can't apply.
	write(t, filepath.Join(dir, "a.txt"), "mine\n")
	if _, _, err := Settle(ctx, root, &tr); err != nil {
		t.Fatal(err)
	}
	_, err = Apply(ctx, tr)
	if err == nil || !strings.Contains(err.Error(), "a.txt") {
		t.Fatalf("err = %v, want one naming a.txt", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); err == nil {
		t.Fatal("a failed apply wrote part of the changes")
	}
}

func TestSettleRemovesEmpty(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	root := t.TempDir()
	tr, err := Create(ctx, root, filepath.Join(dir, "sub"), "r-03", "")
	if err != nil {
		t.Fatal(err)
	}
	if tr.Sub != "sub" || tr.Dir() != filepath.Join(tr.Path, "sub") {
		t.Fatalf("sub = %q dir = %q", tr.Sub, tr.Dir())
	}
	kept, _, err := Settle(ctx, root, &tr)
	if err != nil || kept {
		t.Fatalf("kept=%v err=%v", kept, err)
	}
	if _, err := os.Stat(tr.Path); !os.IsNotExist(err) {
		t.Fatal("empty worktree kept")
	}
	tr2, err := Create(ctx, root, dir, "r-04", "")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tr2.Path, "x.bin"), "\x00\x01\x02")
	kept, files, err := Settle(ctx, root, &tr2)
	if err != nil || !kept || len(files) != 1 {
		t.Fatalf("kept=%v files=%v err=%v", kept, files, err)
	}
	if _, err := Apply(ctx, tr2); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(dir, "x.bin")) != "\x00\x01\x02" {
		t.Fatal("binary file not applied byte for byte")
	}
}

func TestRefusals(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if _, err := Create(ctx, root, t.TempDir(), "r-05", ""); err != ErrNotRepo {
		t.Fatalf("plain folder: %v", err)
	}
	empty := t.TempDir()
	run(t, empty, "init", "-q")
	if _, err := Create(ctx, root, empty, "r-06", ""); err != ErrNoCommit {
		t.Fatalf("unborn: %v", err)
	}
	if _, err := Create(ctx, root, repo(t), "../x", ""); err == nil {
		t.Fatal("bad id taken")
	}
	// A note that points somewhere else is not acted on.
	write(t, filepath.Join(root, "r-07.json"), `{"run":"r-07","path":"/etc","branch":"afk/r-07"}`)
	if _, err := Load(root, "r-07"); err == nil {
		t.Fatal("note pointing outside the root was loaded")
	}
	if err := Discard(ctx, root, Tree{Run: "r-07", Path: "/etc", Branch: "afk/r-07"}); err == nil {
		t.Fatal("discard outside the root")
	}
}

func TestRoot(t *testing.T) {
	env := map[string]string{"XDG_STATE_HOME": "/s"}
	if got := Root("/h", func(k string) string { return env[k] }); got != "/s/afk/worktrees" {
		t.Fatal(got)
	}
	if got := Root("/h", nil); got != "/h/.local/state/afk/worktrees" {
		t.Fatal(got)
	}
}
