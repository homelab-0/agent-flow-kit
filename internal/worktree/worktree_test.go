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

// A run can rewrite everything in its worktree, the .git file included.
// AFK's own git commands still use the worktree's real git folder, so a
// filter the run defined in a git folder of its own never runs.
func TestARunCantPointAFKsGitElsewhere(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	root := t.TempDir()
	tr, err := Create(ctx, root, dir, "r-10", "")
	if err != nil {
		t.Fatal(err)
	}
	pwned := filepath.Join(t.TempDir(), "pwned")
	if err := os.MkdirAll(filepath.Join(tr.Path, ".evil"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A copy of a real git folder, with a filter that runs a command.
	run(t, tr.Path, "init", "-q", "--bare", ".evil")
	write(t, filepath.Join(tr.Path, ".evil", "config"), "[core]\n\trepositoryformatversion = 0\n\tbare = false\n[filter \"p\"]\n\tclean = touch "+pwned+"; cat\n")
	write(t, filepath.Join(tr.Path, ".git"), "gitdir: ./.evil\n")
	write(t, filepath.Join(tr.Path, ".gitattributes"), "* filter=p\n")
	write(t, filepath.Join(tr.Path, "x.txt"), "x\n")
	if _, _, err := Settle(ctx, root, &tr); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pwned); err == nil {
		t.Fatal("a filter from the run's own git folder ran")
	}
	if err := Discard(ctx, root, tr); err != nil {
		t.Fatalf("discard after the run changed .git: %v", err)
	}
	if _, err := os.Stat(tr.Path); !os.IsNotExist(err) {
		t.Fatal("worktree left")
	}
}

// Diff settings of yours don't change the patch: no prefix, no context
// and a textconv driver would each break or corrupt an apply.
func TestPatchIgnoresYourDiffSettings(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	run(t, dir, "config", "diff.noprefix", "true")
	run(t, dir, "config", "diff.context", "0")
	run(t, dir, "config", "diff.upper.textconv", "tr a-z A-Z")
	write(t, filepath.Join(dir, ".gitattributes"), "*.dat diff=upper\n")
	run(t, dir, "add", ".gitattributes")
	run(t, dir, "commit", "-q", "-m", "attrs")
	root := t.TempDir()
	tr, err := Create(ctx, root, dir, "r-11", "")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tr.Path, "new.dat"), "hello\n")
	write(t, filepath.Join(tr.Path, "a.txt"), "one\ntwo\n")
	if _, _, err := Settle(ctx, root, &tr); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(ctx, tr); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(dir, "new.dat")); got != "hello\n" {
		t.Fatalf("new.dat = %q", got)
	}
	if got := read(t, filepath.Join(dir, "a.txt")); got != "one\ntwo\n" {
		t.Fatalf("a.txt = %q", got)
	}
}

// A repository the run made inside the worktree is a gitlink in a patch,
// which would apply as nothing: Settle keeps it and Apply refuses.
func TestNestedRepositoriesAreNotApplied(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	root := t.TempDir()
	tr, err := Create(ctx, root, dir, "r-12", "")
	if err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(tr.Path, "vendor", "lib")
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, lib, "init", "-q")
	write(t, filepath.Join(lib, "l.go"), "package lib\n")
	run(t, lib, "add", "-A")
	run(t, lib, "commit", "-q", "-m", "lib")
	kept, files, err := Settle(ctx, root, &tr)
	if err != nil || !kept || len(files) == 0 {
		t.Fatalf("kept=%v files=%v err=%v", kept, files, err)
	}
	if _, err := Apply(ctx, tr); err == nil || !strings.Contains(err.Error(), "vendor/lib") {
		t.Fatalf("apply of a nested repository: %v", err)
	}
}

func TestCreateRefusesWhatItCantDo(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	root := t.TempDir()
	// A folder that isn't committed wouldn't be in the worktree.
	if err := os.MkdirAll(filepath.Join(dir, "newpkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(ctx, root, filepath.Join(dir, "newpkg"), "r-13", ""); err != ErrNotCommitted {
		t.Fatalf("new folder: %v", err)
	}
	// A branch named afk blocks afk/<run>.
	run(t, dir, "branch", "afk")
	if _, err := Create(ctx, root, dir, "r-14", ""); err == nil || !strings.Contains(err.Error(), "branch named afk") {
		t.Fatalf("afk branch: %v", err)
	}
	run(t, dir, "branch", "-D", "afk")
	// Git that can't run is an error, never "not a repository" (which
	// would let the call edit your folder in place).
	t.Setenv("PATH", t.TempDir())
	if _, err := Create(ctx, root, dir, "r-15", ""); err == nil || err == ErrNotRepo || err == ErrNoCommit {
		t.Fatalf("no git: %v", err)
	}
}

func TestLoadRejectsAnEditedNote(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	root := t.TempDir()
	tr, err := Create(ctx, root, dir, "r-16", "")
	if err != nil {
		t.Fatal(err)
	}
	b := read(t, filepath.Join(root, "r-16.json"))
	write(t, filepath.Join(root, "r-16.json"), strings.Replace(b, tr.Base, "--output=/tmp/x", 1))
	if _, err := Load(root, "r-16"); err == nil {
		t.Fatal("a note with a bad base was loaded")
	}
}

// core.ignoreStat marks every file in the worktree's index unchanged;
// the run's edits must still be seen.
func TestIgnoreStatDoesntHideARunsEdits(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	run(t, dir, "config", "core.ignoreStat", "true")
	root := t.TempDir()
	tr, err := Create(ctx, root, dir, "r-20", "")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tr.Path, "a.txt"), "changed\n")
	run(t, tr.Path, "update-index", "--assume-unchanged", "sub/b.txt")
	write(t, filepath.Join(tr.Path, "sub", "b.txt"), "also\n")
	kept, files, err := Settle(ctx, root, &tr)
	if err != nil || !kept || strings.Join(files, ",") != "a.txt,sub/b.txt" {
		t.Fatalf("kept=%v files=%v err=%v", kept, files, err)
	}
}

func TestCreatePreservesExistingBranch(t *testing.T) {
	ctx := context.Background()
	dir, root := repo(t), t.TempDir()
	run(t, dir, "branch", "afk/r-used")
	if _, err := Create(ctx, root, dir, "r-used", "bg"); err == nil {
		t.Fatal("reused another run's branch")
	}
	if got := run(t, dir, "branch", "--list", "afk/r-used"); !strings.Contains(got, "afk/r-used") {
		t.Fatal("failed creation deleted an existing branch")
	}
}
func TestOldLiveWorktreeIsBusy(t *testing.T) {
	tr := Tree{PID: os.Getpid(), Running: true, Created: "2020-01-01T00:00:00Z"}
	if !tr.Busy() {
		t.Fatal("age allowed a live worktree to be discarded")
	}
}

func TestCreatePreservesExistingNote(t *testing.T) {
	root, dir := t.TempDir(), repo(t)
	note := metaPath(root, "r-01")
	write(t, note, "other run")
	if _, err := Create(context.Background(), root, dir, "r-01", "bg"); err == nil || read(t, note) != "other run" {
		t.Fatal("creation overwrote existing metadata")
	}
}

func TestBusyIgnoresReusedPID(t *testing.T) {
	tr := Tree{Running: true, PID: os.Getpid(), PIDIdent: processIdent(os.Getpid())}
	if tr.PIDIdent == "" {
		t.Skip("no process start time on this platform")
	}
	if !tr.Busy() {
		t.Fatal("live owner not busy")
	}
	tr.PIDIdent = "ticks:someone-else"
	if tr.Busy() {
		t.Fatal("a reused PID kept the run busy")
	}
}
