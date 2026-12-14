package gitstat

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckpointFingerprints(t *testing.T) {
	d := reviewRepo(t, true, "tracked")
	take := func() Checkout {
		t.Helper()
		s, err := Inspect(d)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := take()
	if first != take() {
		t.Fatal("unstable clean reading")
	}
	gitIn(t, d, "checkout", "-q", "-b", "same-commit")
	if first.Ref == take().Ref {
		t.Fatal("missed branch")
	}
	write(t, d, "tracked", "first")
	gitIn(t, d, "add", "tracked")
	write(t, d, "tracked", "working")
	a := take()
	write(t, d, "tracked", "second")
	gitIn(t, d, "add", "tracked")
	write(t, d, "tracked", "working")
	if a.Index == take().Index {
		t.Fatal("missed changed staged bytes")
	}
	write(t, d, "untracked", "one")
	b := take()
	write(t, d, "untracked", "two")
	if b.Work == take().Work {
		t.Fatal("missed untracked change")
	}
	if err := os.Symlink("missing", filepath.Join(d, "link")); err == nil {
		before := take()
		if err := os.Remove(filepath.Join(d, "link")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("different", filepath.Join(d, "link")); err != nil {
			t.Fatal(err)
		}
		if before.Work == take().Work {
			t.Fatal("missed symlink")
		}
	}
	if _, err := Inspect(t.TempDir()); err == nil {
		t.Fatal("accepted non-checkout")
	}
}

func TestCheckpointRefusesEscapingDirectoryLink(t *testing.T) {
	d := reviewRepo(t, true, "tracked")
	if err := os.Mkdir(filepath.Join(d, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	write(t, d, "nested/file", "tracked")
	gitIn(t, d, "add", "nested/file")
	gitIn(t, d, "commit", "-qm", "nested")
	if err := os.RemoveAll(filepath.Join(d, "nested")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	write(t, outside, "file", "outside")
	if err := os.Symlink(outside, filepath.Join(d, "nested")); err != nil {
		t.Skip(err)
	}
	if Take(d).OK() {
		t.Fatal("session snapshot followed a directory link out of the checkout")
	}
	if _, err := Inspect(d); err == nil {
		t.Fatal("accepted tracked path through a directory link out of the checkout")
	}
}

func TestSnapshotLiteralFilename(t *testing.T) {
	d := reviewRepo(t, true, "tracked")
	name := "two\nlines"
	if err := os.WriteFile(filepath.Join(d, name), []byte("first"), 0600); err != nil {
		t.Skip(err)
	}
	snapshot := Take(d)
	write(t, d, name, "second")
	if names, ok := snapshot.ChangedFiles(); !ok || len(names) != 1 || names[0] != name {
		t.Fatal(names, ok)
	}
}

func TestNestedRepoOnlyBlocksStrictCheckpoint(t *testing.T) {
	d := reviewRepo(t, true, "tracked")
	nested := filepath.Join(d, "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	gitIn(t, nested, "init", "-q")
	write(t, nested, "file", "nested")
	gitIn(t, nested, "add", "file")
	gitIn(t, nested, "-c", "user.email=test@example.com", "-c", "user.name=Tester", "commit", "-qm", "nested")
	if _, err := Inspect(d); err == nil {
		t.Fatal("accepted nested repository")
	}
	snap := Take(d)
	write(t, d, "tracked", "next")
	if files, ok := snap.ChangedFiles(); !ok || len(files) != 1 || files[0] != "tracked" {
		t.Fatalf("lost unrelated change: %q %t", files, ok)
	}
}
