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
