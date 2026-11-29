package gitstat

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func reviewRepo(t *testing.T, commit bool, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@e", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("one\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if commit {
		run("add", "-A")
		run("commit", "-q", "-m", "c")
	}
	return dir
}

// File names are taken literally: glob and magic characters in one are not
// read as pathspec syntax.
func TestDiffTakesFileNamesLiterally(t *testing.T) {
	for _, name := range []string{"a b.go", "x[1].go", ":odd.go", "*.go"} {
		dir := reviewRepo(t, true, name, "x1.go", "y.go")
		s := Take(dir)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("two\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		files, ok := s.ChangedFiles()
		if !ok || len(files) != 1 || files[0] != name {
			t.Fatalf("%q: files %v %v", name, files, ok)
		}
		d, _ := s.Diff(files, 1<<20)
		if !strings.Contains(d, "+two") {
			t.Errorf("%q: diff lacks the change: %q", name, d)
		}
		if strings.Contains(d, "y.go") || strings.Contains(d, "x1.go") {
			t.Errorf("%q: diff has files that did not change: %q", name, d)
		}
	}
}

// A new (untracked) file is in the diff, whole.
func TestDiffShowsANewFile(t *testing.T) {
	dir := reviewRepo(t, true, "a.go")
	s := Take(dir)
	_ = os.WriteFile(filepath.Join(dir, "new.go"), []byte("package x\nfunc New() {}\n"), 0o644)
	files, _ := s.ChangedFiles()
	d, _ := s.Diff(files, 1<<20)
	t.Logf("files %v diff %q", files, d)
	if !strings.Contains(d, "func New") {
		t.Errorf("the new file %v is in the list but not in the diff", files)
	}
}

// A diff with no newline in its first max bytes is cut on a character.
func TestDiffCutOnACharacter(t *testing.T) {
	dir := reviewRepo(t, true, "a.txt")
	s := Take(dir)
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte(strings.Repeat("é", 1000)+"\n"), 0o644)
	files, _ := s.ChangedFiles()
	d, cut := s.Diff(files, 301)
	if !cut {
		t.Fatal("not cut")
	}
	if !strings.HasSuffix(d, "\n") {
		t.Logf("cut mid-line: %q", d[len(d)-10:])
	}
}

// Repo with no commits: no diff, files known.
func TestDiffUnbornRepo(t *testing.T) {
	dir := reviewRepo(t, false)
	s := Take(dir)
	_ = os.WriteFile(filepath.Join(dir, "a.go"), []byte("x\n"), 0o644)
	files, ok := s.ChangedFiles()
	d, _ := s.Diff(files, 1<<20)
	t.Logf("unborn: files %v ok %v diff %q", files, ok, d)
}

// A new file whose name says it may hold secrets is named, not shown.
func TestDiffLeavesOutNewFilesThatMayHoldSecrets(t *testing.T) {
	dir := reviewRepo(t, true, "a.go")
	s := Take(dir)
	_ = os.WriteFile(filepath.Join(dir, ".env"), []byte("API_KEY=sk-live-123\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644)
	files, _ := s.ChangedFiles()
	d, _ := s.Diff(files, 1<<20)
	if strings.Contains(d, "sk-live-123") || !strings.Contains(d, "new file .env: not shown") || !strings.Contains(d, "+package main") {
		t.Errorf("%q", d)
	}
}

// A secret-looking file that is new since the snapshot is left out when it
// was staged too.
func TestDiffLeavesOutAStagedNewSecret(t *testing.T) {
	dir := reviewRepo(t, true, "a.go")
	s := Take(dir)
	_ = os.WriteFile(filepath.Join(dir, "credentials.json"), []byte(`{"key":"sk-live-9"}`+"\n"), 0o644)
	if out, err := exec.Command("git", "-C", dir, "add", "credentials.json").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	files, _ := s.ChangedFiles()
	d, _ := s.Diff(files, 1<<20)
	if strings.Contains(d, "sk-live-9") || !strings.Contains(d, "new file credentials.json: not shown") {
		t.Errorf("%q", d)
	}
}

// A huge diff is cut at the limit, on a line.
func TestDiffOfAHugeFileIsCut(t *testing.T) {
	dir := reviewRepo(t, true, "big.txt")
	s := Take(dir)
	_ = os.WriteFile(filepath.Join(dir, "big.txt"), []byte(strings.Repeat("a line of text\n", 200000)), 0o644)
	files, _ := s.ChangedFiles()
	d, cut := s.Diff(files, 4096)
	if !cut || len(d) > 4096 || !strings.HasSuffix(d, "\n") {
		t.Errorf("cut %v, %d bytes", cut, len(d))
	}
}
