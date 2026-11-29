package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The person's own /CLAUDE.md line right under the 0.5.0 block. 0.5.0 wrote
// no instruction files, so the line is theirs whichever command closes the
// block first, a skills change or a sync.
func TestYourExcludeLineUnderThe050BlockOutlastsASkillsChange(t *testing.T) {
	for _, name := range []string{"/CLAUDE.md", "/GEMINI.md"} {
		text := oldExcludeMark + "\n/.claude/skills/review/\n" + name + "\n"
		// afk skills adds a copy.
		got, _ := excludeEdit(text, []string{"/.claude/skills/b/"}, nil, true)
		// afk instructions sync: the file is there and is not AFK's.
		got2, _ := excludeEdit(got, nil, []string{name}, false)
		if !strings.Contains(got2, name+"\n") {
			t.Errorf("%s, which 0.5.0 can't have written, is gone after a skills change and a sync:\n%q\n-> %q\n-> %q", name, text, got, got2)
		}
	}
}

// The same when the first sync after 0.5.0 doesn't ask about that name
// (the private file isn't there yet) and a later one does.
func TestYourExcludeLineUnderThe050BlockOutlastsTwoSyncs(t *testing.T) {
	text := oldExcludeMark + "\n/.claude/skills/review/\n/GEMINI.md\n"
	// sync writes CLAUDE.md; GEMINI.md isn't in the project yet.
	got, _ := excludeEdit(text, []string{"/CLAUDE.md"}, nil, false)
	// the person writes their private GEMINI.md; sync again.
	got2, _ := excludeEdit(got, nil, []string{"/GEMINI.md"}, false)
	if !strings.Contains(got2, "/GEMINI.md\n") {
		t.Errorf("the person's /GEMINI.md line is gone after two syncs:\n%q\n-> %q\n-> %q", text, got, got2)
	}
}

func TestAPathWithDotDotIsTakenAsAShellTakesIt(t *testing.T) {
	root := t.TempDir()
	names := []string{"AGENTS.md", "CLAUDE.md", ".claude/CLAUDE.md", ".github/copilot-instructions.md"}
	for _, f := range []string{"CLAUDE.md", "pkg/CLAUDE.md", "pkg/sub/x"} {
		p := filepath.Join(root, f)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("# "+f+"\n"), 0o644)
	}
	// From pkg/, a shell takes sub/../CLAUDE.md as pkg/CLAUDE.md.
	got := fileArg(root, filepath.Join(root, "pkg"), "sub/../CLAUDE.md", names)
	abs := got
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, got)
	}
	if filepath.Clean(abs) != filepath.Join(root, "pkg", "CLAUDE.md") {
		t.Errorf("from pkg/, sub/../CLAUDE.md is taken as %s of the project, and a shell takes it as pkg/CLAUDE.md", got)
	}
}

// .claude is a link to another folder of the project. The name AFK prints
// works, and so does the same file as a shell names it (./.claude/CLAUDE.md,
// or the absolute path).
func TestAnExplicitPathThroughALinkedFolderOfTheProject(t *testing.T) {
	c, repo := instrCore(t, map[string]string{})
	_ = os.MkdirAll(filepath.Join(repo, "cfg"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, "cfg", "CLAUDE.md"), []byte("# mine\n"), 0o644)
	if err := os.Symlink("cfg", filepath.Join(repo, ".claude")); err != nil {
		t.Skip(err)
	}
	c.Cwd = repo
	rc, out, errOut := runInstr(t, c, "", false, "adopt", ".claude/CLAUDE.md", "--dry-run")
	if rc != 0 {
		t.Fatalf("setup: the printed name is refused: %d %s%s", rc, out, errOut)
	}
	// The same from a shell that got to the project through a link (on
	// macOS /var is one to /private/var, and git names the real folder).
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(filepath.Dir(repo), alias); err != nil {
		t.Skip(err)
	}
	through := filepath.Join(alias, filepath.Base(repo))
	for _, cwd := range []string{repo, through} {
		c.Cwd = cwd
		for _, arg := range []string{"./.claude/CLAUDE.md", filepath.Join(cwd, ".claude", "CLAUDE.md")} {
			rc2, out2, errOut2 := runInstr(t, c, "", false, "adopt", arg, "--dry-run")
			// The first line names the project by the folder asked from.
			if rc2 != 0 || !strings.Contains(out2, ".claude/CLAUDE.md") || strings.Contains(out2+errOut2, "cfg/CLAUDE.md") {
				t.Errorf("from %s, adopt %s: rc %d %s%s\nwhile adopt .claude/CLAUDE.md says:\n%s", cwd, arg, rc2, out2, errOut2, out)
			}
		}
	}
}

// End to end: a 0.5.0 exclude file with the person's own /CLAUDE.md right
// under AFK's block. The first sync writes GEMINI.md and closes the block;
// once their private CLAUDE.md is there, the next sync leaves their line.
func TestSyncKeepsYourExcludeLineOnTheSecondRun(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Rules\n"})
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	_ = os.MkdirAll(filepath.Dir(exclude), 0o755)
	before := oldExcludeMark + "\n/.claude/skills/review/\n/CLAUDE.md\n"
	if err := os.WriteFile(exclude, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc, out, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Fatalf("rc %d %s %s", rc, out, errOut)
	}
	mid := read(t, exclude)
	if err := os.WriteFile(filepath.Join(repo, "CLAUDE.md"), []byte("# my private notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc, out, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Fatalf("rc %d %s %s", rc, out, errOut)
	}
	if got := read(t, exclude); !strings.Contains(got, "/CLAUDE.md\n") {
		t.Errorf("the person's /CLAUDE.md line is gone:\n--- before\n%s--- after the first sync\n%s--- after the second\n%s", before, mid, got)
	}
}

// The adopt status prints beside the link runs as printed: the source says
// something else, so the command carries --replace.
func TestTheAdoptStatusPrintsBesideALinkRuns(t *testing.T) {
	c, _ := instrCore(t, map[string]string{"AGENTS.md": "# Team\n", "CLAUDE.md": "# Claude only\n"})
	_, out, _ := runInstr(t, c, "", false)
	const hint = "afk instructions adopt CLAUDE.md --replace makes it the source instead"
	if !strings.Contains(out, hint) {
		t.Fatalf("status doesn't say %q:\n%s", hint, out)
	}
	if rc, _, errOut := runInstr(t, c, "", false, "adopt", "CLAUDE.md", "--replace", "--dry-run"); rc != 0 {
		t.Errorf("afk instructions adopt CLAUDE.md --replace, as status printed it: rc %d %s", rc, errOut)
	}
	// Without --replace it is refused, which is why status names the flag.
	if rc, _, _ := runInstr(t, c, "", false, "adopt", "CLAUDE.md", "--dry-run"); rc == 0 {
		t.Error("adopt CLAUDE.md without --replace went ahead over a source that says something else")
	}
}

// A file in a linked folder can't be given an include line, and here sync
// can't write Claude Code a file of its own (the name is a link to
// nothing). Status names adopt alone, with --replace since AGENTS.md says
// something else. As printed, it runs.
func TestStatusNamesAdoptWithReplaceForAFileInALinkedFolder(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Team\n"})
	_ = os.MkdirAll(filepath.Join(repo, "cfg"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, "cfg", "CLAUDE.md"), []byte("# mine\n"), 0o644)
	if err := os.Symlink("cfg", filepath.Join(repo, ".claude")); err != nil {
		t.Skip(err)
	}
	_ = os.Symlink("nowhere.md", filepath.Join(repo, "CLAUDE.md"))
	_, out, _ := runInstr(t, c, "", false)
	const hint = "afk instructions adopt .claude/CLAUDE.md --replace makes .claude/CLAUDE.md the source, in place of what AGENTS.md says now, for claude.\n"
	if !strings.Contains(out, hint) || strings.Contains(out, "afk instructions link") {
		t.Fatalf("status:\n%s\nwant the line:\n%s", out, hint)
	}
	if rc, _, errOut := runInstr(t, c, "", false, "adopt", ".claude/CLAUDE.md", "--replace", "--dry-run"); rc != 0 {
		t.Errorf("the command status printed is refused: rc %d %s", rc, errOut)
	}
}
