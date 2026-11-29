package instructions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func installedOnly(names ...string) []Reader {
	return builtin(func(n string) bool { return contains(names, n) }, "2.1.332")
}

// everyNamedFixRuns checks that every fix a row names plans without a refusal.
func everyNamedFixRuns(t *testing.T, root string, rs []Reader) {
	t.Helper()
	st := Scan(root, rs)
	for _, r := range st.Rows {
		t.Logf("%-9s %-8s fix=%q file=%q  %s", r.Harness, r.State, r.Fix, r.File, r.Note)
		var err error
		switch r.Fix {
		case FixLink:
			_, err = PlanLink(root, r.File, rs)
		case FixAdopt:
			_, err = PlanAdopt(root, r.File, rs, true)
		case FixSync:
			var plan []Action
			plan, err = Plan(root, rs)
			found := false
			for _, a := range plan {
				found = found || a.Path == r.File
			}
			if err == nil && !found {
				t.Errorf("%s: row names sync for %s, and sync's plan does not write it", r.Harness, r.File)
			}
		}
		if err != nil {
			t.Errorf("%s: row names %s %s, which is refused: %v", r.Harness, r.Fix, r.File, err)
		}
	}
}

// A hand-written file in a linked folder: the row names "link", and link
// refuses every file in a linked folder.
func TestNoLinkIsNamedForAFileInALinkedFolder(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# rules\n", "cfg/deep/dir/CLAUDE.md": "# mine\n"})
	if err := os.Symlink("cfg/deep/dir", filepath.Join(root, ".claude")); err != nil {
		t.Skip(err)
	}
	everyNamedFixRuns(t, root, installedOnly("claude"))
}

// The same with a folder link of the same depth, where the include line is
// the same from both folders.
func TestNoLinkIsNamedForAFileInALinkedFolderOfTheSameDepth(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# rules\n", "cfg/CLAUDE.md": "# mine\n"})
	if err := os.Symlink("cfg", filepath.Join(root, ".claude")); err != nil {
		t.Skip(err)
	}
	everyNamedFixRuns(t, root, installedOnly("claude"))
}

// Root CLAUDE.md hand-written, and .claude/CLAUDE.md a link to it.
func TestTheFixNamedWhenAnotherFolderLinksToTheFileRuns(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# rules\n", "CLAUDE.md": "# mine\n"})
	_ = os.MkdirAll(filepath.Join(root, ".claude"), 0o755)
	if err := os.Symlink("../CLAUDE.md", filepath.Join(root, ".claude", "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	everyNamedFixRuns(t, root, installedOnly("claude"))
}

// CLAUDE.md is a dangling link, .claude is a linked folder with a
// hand-written CLAUDE.md.
func TestTheFixNamedInALinkedFolderBesideADanglingLinkRuns(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# rules\n", "cfg/deep/dir/CLAUDE.md": "# mine\n"})
	if err := os.Symlink("cfg/deep/dir", filepath.Join(root, ".claude")); err != nil {
		t.Skip(err)
	}
	_ = os.Symlink("nowhere.md", filepath.Join(root, "CLAUDE.md"))
	everyNamedFixRuns(t, root, installedOnly("claude"))
}

// A link that leaves the project: the include line names AGENTS.md from the
// link's folder only, and AFK can't say what it names from where the file
// really is. The CLI is not called ok on the strength of that line, in the
// project or out of it.
func TestALinkOutOfTheProjectIsNotCalledOK(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "proj")
	write(t, filepath.Join(root, "AGENTS.md"), "# rules\n")
	write(t, filepath.Join(base, "dotfiles", "CLAUDE.md"), "@AGENTS.md\n# mine\n")
	if err := os.Symlink("../dotfiles/CLAUDE.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	r, _ := Scan(root, installedOnly("claude")).Row("claude")
	// The same file inside the project.
	root2 := project(t, map[string]string{"AGENTS.md": "# rules\n", "dotfiles/CLAUDE.md": "@AGENTS.md\n# mine\n"})
	_ = os.Symlink("dotfiles/CLAUDE.md", filepath.Join(root2, "CLAUDE.md"))
	r2, _ := Scan(root2, installedOnly("claude")).Row("claude")
	for where, row := range map[string]Row{"outside the project": r, "in another folder of it": r2} {
		if row.State != Shadowed || !strings.Contains(row.Note, "AFK can't tell which of the two the line is read from") {
			t.Errorf("a link to a file %s: claude is %s (%s), want %s and a note that AFK can't tell", where, row.State, row.Note, Shadowed)
		}
		if row.Fix != "" {
			t.Errorf("a link to a file %s: the row names %s %s, and AFK writes through no link", where, row.Fix, row.File)
		}
	}
}

// A file in a linked folder gets no include line: the line would name one
// file from the folder's name and another from where the folder really
// is. Link says so. Where sync can't write the CLI a file of its own
// either (the name is taken by a link to nothing), the row names making
// the file the source, with --replace since AGENTS.md says something else.
func TestLinkAddsNoLineToAFileInALinkedFolder(t *testing.T) {
	for _, to := range []string{"cfg", "cfg/deep/dir"} {
		root := project(t, map[string]string{"AGENTS.md": "# rules\n", to + "/CLAUDE.md": "# mine\n"})
		if err := os.Symlink(to, filepath.Join(root, ".claude")); err != nil {
			t.Skip(err)
		}
		rs := installedOnly("claude")
		plan, err := PlanLink(root, ".claude/CLAUDE.md", rs)
		if err == nil || !strings.Contains(err.Error(), "through a link from another folder") {
			t.Errorf(".claude -> %s: link plans %d changes, err %v", to, len(plan), err)
		}
		if r, _ := Scan(root, rs).Row("claude"); r.Fix != FixSync || r.File != "CLAUDE.md" {
			t.Errorf(".claude -> %s: the row names %q %q, want sync to write CLAUDE.md: %s", to, r.Fix, r.File, r.Note)
		}
		_ = os.Symlink("nowhere.md", filepath.Join(root, "CLAUDE.md"))
		if r, _ := Scan(root, rs).Row("claude"); r.Fix != FixAdopt || r.File != ".claude/CLAUDE.md" || r.Adopt != AdoptReplace {
			t.Errorf(".claude -> %s, CLAUDE.md a link to nothing: the row names %q %q (adopt %q), want adopt with --replace: %s", to, r.Fix, r.File, r.Adopt, r.Note)
		}
	}
}

// AGENTS.md is a link to a copy AFK made of an older AGENTS.md. That file
// is the source now, whatever its first line says: sync never takes it for
// a copy that is out of date and never writes it.
func TestASourceThatIsOneOfAFKsOldCopiesIsNeverRefreshed(t *testing.T) {
	rs := builtin(func(string) bool { return true }, "2.1.332")
	const copyAt = "GEMINI.md"
	root := project(t, map[string]string{copyAt: copyOf([]byte("# rules\n"))})
	if err := os.Symlink(copyAt, filepath.Join(root, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	before := mustRead(t, filepath.Join(root, "AGENTS.md"))
	for i := 0; i < 3; i++ {
		plan, err := Plan(root, rs)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range plan {
			if a.Path == copyAt {
				t.Errorf("sync %d plans to write %s, which is the source: %s", i+1, copyAt, a.Says())
			}
		}
		if _, err := Apply(root, plan); err != nil {
			t.Fatal(err)
		}
		if after := mustRead(t, filepath.Join(root, "AGENTS.md")); after != before {
			t.Fatalf("sync %d changed what AGENTS.md says:\n--- before\n%s--- after\n%s", i+1, before, after)
		}
	}
	if more, _ := Plan(root, rs); len(more) != 0 {
		t.Errorf("sync is never done: %s", more[0].Says())
	}
	// And no CLI is told its copy is out of date, with a sync that would
	// then write nothing.
	for _, r := range Scan(root, rs).Rows {
		if r.State == Stale || (r.Fix == FixSync && r.File == copyAt) {
			t.Errorf("%s is %s (%s), with %s %s to fix it: %s is the source itself", r.Harness, r.State, r.Note, r.Fix, r.File, copyAt)
		}
	}
}

// No source yet. The row names adopt for a file adopt then refuses for
// what the file says: the check for a line that would include the source
// from the root is new, and status doesn't know of it.
func TestNoAdoptIsNamedForAFileAdoptRefuses(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"a line that means .claude/AGENTS.md": {".claude/CLAUDE.md": "@AGENTS.md\n# mine\n", ".claude/AGENTS.md": "# more\n"},
		"an include beside a comment":         {"CLAUDE.md": "# mine\n@AGENTS.md <!-- the shared rules -->\n"},
		"an include in a sentence":            {"CLAUDE.md": "# mine\nSee @AGENTS.md for the rest.\n"},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, files)
			everyNamedFixRuns(t, root, installedOnly("claude", "gemini"))
		})
	}
}

// .agents is a link to the root, so .agents/GEMINI.md is GEMINI.md.
func TestAdoptThroughAFolderLinkedToTheRoot(t *testing.T) {
	root := project(t, map[string]string{"GEMINI.md": "# mine\n"})
	if err := os.Symlink(".", filepath.Join(root, ".agents")); err != nil {
		t.Skip(err)
	}
	rs := installedOnly("gemini", "agy")
	plan, err := PlanAdopt(root, ".agents/GEMINI.md", rs, false)
	if err != nil {
		t.Skip(err)
	}
	for _, a := range plan {
		t.Log(a.Says())
	}
	if _, err := Apply(root, plan); err != nil {
		t.Fatal(err)
	}
	st := Scan(root, rs)
	for _, r := range st.Rows {
		t.Logf("%s %s %s", r.Harness, r.State, r.Note)
		if r.State != OK {
			t.Errorf("after adopt %s is %s: %s", r.Harness, r.State, r.Note)
		}
	}
	if more, _ := Plan(root, rs); len(more) > 0 {
		t.Errorf("sync has work the adopt plan didn't show: %s", more[0].Says())
	}
}

// inPlan takes a path for planned when a planned name leads to it. A plan
// never names a link (Apply refuses one), so a write to the file a planned
// link leads to is a write through the link, and the walk would not see it.
func TestTheWalkSeesAWriteThroughAPlannedLink(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# rules\n", "docs/mine.md": "# mine\n"})
	if err := os.Symlink("docs/mine.md", filepath.Join(root, "GEMINI.md")); err != nil {
		t.Skip(err)
	}
	if inPlan(root, map[string]bool{"GEMINI.md": true}, filepath.FromSlash("docs/mine.md")) {
		t.Error("a change to docs/mine.md counts as planned because the plan names GEMINI.md, a link to it: the walk's \"wrote a path not in its plan\" check can't see a write through a link")
	}
}
