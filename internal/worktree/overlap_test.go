package worktree

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func comparisonPair(t *testing.T, edit func(Tree, string)) (*Candidate, *Candidate) {
	t.Helper()
	dir, root := repo(t), t.TempDir()
	side := func(letter string) *Candidate {
		tr, err := Create(t.Context(), root, dir, "r-"+letter, "race")
		if err != nil {
			t.Fatal(err)
		}
		edit(tr, letter)
		if _, _, err := Settle(t.Context(), root, &tr); err != nil {
			t.Fatal(err)
		}
		c, err := Capture(t.Context(), tr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		return c
	}
	return side("a"), side("b")
}

func TestResultComparison(t *testing.T) {
	a, b := comparisonPair(t, func(tr Tree, side string) {
		name := "same\nname"
		if runtime.GOOS == "windows" {
			name = "same name"
		}
		write(t, filepath.Join(tr.Path, name), "\x00abc")
		write(t, filepath.Join(tr.Path, "a.txt"), "result "+side+"\n")
		write(t, filepath.Join(tr.Path, side+" only"), "only here")
		if err := os.Remove(filepath.Join(tr.Path, "sub", "b.txt")); err != nil {
			t.Fatal(err)
		}
	})
	var diff bytes.Buffer
	result, err := CompareCandidates(t.Context(), a, b, &diff)
	if err != nil || result != (Overlap{OnlyA: 1, OnlyB: 1, Equal: 2, Different: 1}) {
		t.Fatal(result, err)
	}
	if !strings.Contains(diff.String(), "A/a.txt B/a.txt") || !strings.Contains(diff.String(), "-result a\n+result b") || strings.Contains(diff.String(), "same") || strings.Contains(diff.String(), "sub/b.txt") {
		t.Fatal(diff.String())
	}
	for _, dir := range []string{a.tree.Path, b.tree.Path, a.tree.Repo} {
		if got := run(t, dir, "diff", "--cached", "--name-only"); got != "" {
			t.Fatalf("staged %s", got)
		}
	}
	if got := run(t, a.tree.Repo, "status", "--porcelain"); got != "" {
		t.Fatal(got)
	}
	write(t, filepath.Join(b.tree.Path, "a.txt"), "late edit")
	diff.Reset()
	if _, err := CompareCandidates(t.Context(), a, b, &diff); err == nil || diff.Len() != 0 {
		t.Fatal("displayed stale patch")
	}
}

func TestComparisonSameAndMismatchedBase(t *testing.T) {
	a, b := comparisonPair(t, func(tr Tree, _ string) { write(t, filepath.Join(tr.Path, "a.txt"), "same\n") })
	var diff bytes.Buffer
	result, err := CompareCandidates(t.Context(), a, b, &diff)
	if err != nil || result != (Overlap{Equal: 1}) || diff.Len() != 0 {
		t.Fatal(result, err, diff.String())
	}
	b.tree.Base = strings.Repeat("1", 40)
	if _, err := CompareCandidates(t.Context(), a, b, nil); err == nil {
		t.Fatal("accepted different base")
	}
}
