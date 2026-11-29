package instructions

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func write(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func apply(t *testing.T, root string, plan []Action, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(root, plan); err != nil {
		t.Fatal(err)
	}
}

const (
	claudeForm = "@{path}"
	agyForm    = "@[{name}]({path})"
)

func TestIncludeForms(t *testing.T) {
	for _, c := range []struct {
		text, form, rel string
		want            bool
	}{
		{"@[AGENTS.md](./AGENTS.md)\n", agyForm, "GEMINI.md", true},
		{"@[AGENTS.md](AGENTS.md)\n", agyForm, "GEMINI.md", true},
		// A file that Windows checked out.
		{"# x\r\n@AGENTS.md\r\n", claudeForm, "CLAUDE.md", true},
		// An example in a code fence is not an include.
		{"```\n@AGENTS.md\n```\n", claudeForm, "CLAUDE.md", false},
		{"~~~\n@AGENTS.md\n~~~\nand then @AGENTS.md\n", claudeForm, "CLAUDE.md", true},
		// A CLI resolves an include from the file that holds it.
		{"@AGENTS.md\n", claudeForm, ".claude/CLAUDE.md", false},
		{"@../AGENTS.md\n", claudeForm, ".claude/CLAUDE.md", true},
		{"@./../AGENTS.md\n", claudeForm, ".claude/CLAUDE.md", true},
		// One CLI's form is not another's.
		{"@[AGENTS.md](AGENTS.md)\n", claudeForm, "GEMINI.md", false},
		{"@AGENTS.md\n", agyForm, "GEMINI.md", false},
		{"@AGENTS.md\n", "", "COPYCAT.md", false},
	} {
		if got := includes(c.text, c.form, c.rel); got != c.want {
			t.Errorf("includes(%q, %q, %s) = %v", c.text, c.form, c.rel, got)
		}
	}
}

// A file below the root includes the source by the path from where it is.
func TestANestedFilePointsUpToTheSource(t *testing.T) {
	rs := readers("2.1.332")
	root := project(t, map[string]string{".claude/CLAUDE.md": "# Rules\n"})
	plan, err := PlanAdopt(root, ".claude/CLAUDE.md", rs, false)
	apply(t, root, plan, err)
	got := mustRead(t, filepath.Join(root, ".claude", "CLAUDE.md"))
	if !strings.HasSuffix(got, "-->\n@../AGENTS.md\n") {
		t.Errorf(".claude/CLAUDE.md:\n%s", got)
	}
	st := Scan(root, rs)
	wantStates(t, st, map[string]string{"claude": OK, "codex": OK})
	if row, _ := st.Row("claude"); row.Via != ".claude/CLAUDE.md" {
		t.Errorf("row %+v", row)
	}
	// Written by hand: the right path is seen, the wrong one isn't.
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", ".claude/CLAUDE.md": "@../AGENTS.md\n"})
	wantStates(t, Scan(root, rs), map[string]string{"claude": OK})
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", ".claude/CLAUDE.md": "@AGENTS.md\n"})
	// AFK's own CLAUDE.md at the root fixes it without touching theirs.
	wantStates(t, Scan(root, rs), map[string]string{"claude": Missing + " sync CLAUDE.md"})
	plan, err = PlanLink(root, ".claude/CLAUDE.md", rs)
	apply(t, root, plan, err)
	if got := mustRead(t, filepath.Join(root, ".claude", "CLAUDE.md")); got != "@../AGENTS.md\n\n@AGENTS.md\n" {
		t.Errorf("linked: %q", got)
	}
}

// Each CLI gets the include line in its own form, and only a CLI that
// gets the source through the file counts.
func TestEachCLIGetsItsOwnForm(t *testing.T) {
	rs := readers("2.1.332")
	root := project(t, map[string]string{"GEMINI.md": "# Gemini rules\n"})
	plan, err := PlanAdopt(root, "GEMINI.md", rs, false)
	apply(t, root, plan, err)
	got := mustRead(t, filepath.Join(root, "GEMINI.md"))
	if !strings.HasSuffix(got, "-->\n@AGENTS.md\n") {
		t.Errorf("GEMINI.md after adopt:\n%s", got)
	}
	wantStates(t, Scan(root, rs), map[string]string{"gemini": OK, "agy": OK})

	// A pointer in another CLI's form doesn't reach Gemini CLI, and sync
	// writes AFK's own file again.
	write(t, filepath.Join(root, "GEMINI.md"), pointer("GEMINI.md", agyForm))
	st := Scan(root, rs)
	wantStates(t, st, map[string]string{"gemini": Stale + " sync GEMINI.md"})
	plan, err = Plan(root, rs)
	if err != nil || len(plan) == 0 || plan[0].Kind != "refresh" || plan[0].Path != "GEMINI.md" {
		t.Fatalf("%+v %v", plan, err)
	}
	apply(t, root, plan, nil)
	wantStates(t, Scan(root, rs), map[string]string{"gemini": OK})

	// Two CLIs that both get the source only through one file, with two
	// forms: both lines.
	two := []Reader{
		{Harness: "a", Installed: true, Include: claudeForm, Writes: "SHARED.md", Groups: [][]string{{"SHARED.md"}}},
		{Harness: "b", Installed: true, Include: agyForm, Groups: [][]string{{"SHARED.md"}}},
	}
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n"})
	plan, err = Plan(root, two)
	apply(t, root, plan, err)
	if got := mustRead(t, filepath.Join(root, "SHARED.md")); !strings.HasSuffix(got, "-->\n@AGENTS.md\n@[AGENTS.md](AGENTS.md)\n") {
		t.Errorf("SHARED.md:\n%s", got)
	}
	wantStates(t, Scan(root, two), map[string]string{"a": OK, "b": OK})
}

// A pointer AFK wrote before pointers carried a hash is still AFK's.
func TestAnOldPointerIsStillAFKs(t *testing.T) {
	rs := readers("2.1.332")
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n", "GEMINI.md": oldPointerMark + "\n@AGENTS.md\n"})
	st := Scan(root, rs)
	wantStates(t, st, map[string]string{"gemini": OK})
	if !WrittenByAFK(root, "GEMINI.md") {
		t.Error("an old pointer isn't seen as AFK's")
	}
	for _, a := range func() []Action { p, _ := Plan(root, rs); return p }() {
		if a.Path == "GEMINI.md" {
			t.Errorf("sync would rewrite an old pointer that works: %+v", a)
		}
	}
	// With a line of someone's own under it, it is theirs.
	write(t, filepath.Join(root, "GEMINI.md"), oldPointerMark+"\n@AGENTS.md\n\n# mine\n")
	if WrittenByAFK(root, "GEMINI.md") {
		t.Error("an edited old pointer is still called AFK's")
	}
}

// Line ends that a checkout changed don't make AFK's files someone else's.
func TestCRLF(t *testing.T) {
	rs := readers("2.1.332")
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	root := project(t, map[string]string{
		"AGENTS.md":  crlf("# Rules\n"),
		"GEMINI.md":  crlf(pointer("GEMINI.md", claudeForm)),
		"COPYCAT.md": crlf(copyOf([]byte("# Rules\n"))),
		"CLAUDE.md":  crlf("# Claude\n\n@AGENTS.md\n"),
	})
	st := Scan(root, rs)
	wantStates(t, st, map[string]string{"gemini": OK, "copycat": OK, "claude": OK})
	if !WrittenByAFK(root, "GEMINI.md") || !WrittenByAFK(root, "COPYCAT.md") {
		t.Errorf("files %+v", st.Files)
	}
	// A line added to a CRLF file ends like the others.
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": crlf("# Claude\nonly\n")})
	plan, err := PlanLink(root, "CLAUDE.md", rs)
	apply(t, root, plan, err)
	if got := mustRead(t, filepath.Join(root, "CLAUDE.md")); got != "@AGENTS.md\r\n\r\n# Claude\r\nonly\r\n" {
		t.Errorf("linked: %q", got)
	}
}

// A file that is AFK's by its first line and someone's by its text is
// never written over.
func TestApplyLeavesAnEditedFileOfAFKs(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n"})
	rs := readers("2.1.332")
	plan, _ := Plan(root, rs)
	mine := pointer("GEMINI.md", claudeForm) + "\n# and my own Gemini rules below\n"
	write(t, filepath.Join(root, "GEMINI.md"), mine)
	if k := classify(mine, []byte("# Rules\n")); k.by != "afk, edited" {
		t.Fatalf("by %q", k.by)
	}
	done, err := Apply(root, plan)
	if err == nil || len(done) != 0 {
		t.Errorf("apply: %+v %v", done, err)
	}
	if got := mustRead(t, filepath.Join(root, "GEMINI.md")); got != mine {
		t.Errorf("an edited file was overwritten: %q", got)
	}
	// Nothing else in the plan was written either.
	if _, err := os.Stat(filepath.Join(root, "COPYCAT.md")); err == nil {
		t.Error("part of a refused plan was written")
	}
	// Once it is theirs, sync leaves it and the row says how to share it.
	wantStates(t, Scan(root, rs), map[string]string{"gemini": OK})
	if plan, _ := Plan(root, rs); len(plan) != 1 || plan[0].Path != "COPYCAT.md" {
		t.Errorf("plan %+v", plan)
	}
}

// An edit made between the plan and the yes is never lost.
func TestApplyRefusesWhenAFileChangedSinceThePlan(t *testing.T) {
	rs := readers("2.1.332")
	// link: the file gets a new rule while AFK asks.
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": "# Claude only\n"})
	plan, err := PlanLink(root, "CLAUDE.md", rs)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "CLAUDE.md"), "# Claude only\nA NEW RULE\n")
	if _, err := Apply(root, plan); err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Errorf("link applied over an edit: %v", err)
	}
	if got := mustRead(t, filepath.Join(root, "CLAUDE.md")); got != "# Claude only\nA NEW RULE\n" {
		t.Errorf("CLAUDE.md %q", got)
	}
	// adopt: the file changes, and neither file is written.
	root = project(t, map[string]string{"CLAUDE.md": "# Rules\n"})
	plan, err = PlanAdopt(root, "CLAUDE.md", rs, false)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "CLAUDE.md"), "# Rules\nA NEW RULE\n")
	if _, err := Apply(root, plan); err == nil {
		t.Error("adopt applied over an edit")
	}
	if _, err := os.Stat(filepath.Join(root, "AGENTS.md")); err == nil {
		t.Error("AGENTS.md was created from text that is no longer the file's")
	}
	// adopt: a source appears (a git pull) after the plan said "created".
	root = project(t, map[string]string{"CLAUDE.md": "# Rules\n"})
	plan, _ = PlanAdopt(root, "CLAUDE.md", rs, false)
	write(t, filepath.Join(root, "AGENTS.md"), "# pulled from the team\n")
	if _, err := Apply(root, plan); err == nil {
		t.Error("adopt replaced a source that appeared")
	}
	if got := mustRead(t, filepath.Join(root, "AGENTS.md")) + mustRead(t, filepath.Join(root, "CLAUDE.md")); got != "# pulled from the team\n# Rules\n" {
		t.Errorf("files %q", got)
	}
	// adopt --replace: the source changes after the plan.
	root = project(t, map[string]string{"AGENTS.md": "# Old\n", "CLAUDE.md": "# New\n"})
	plan, _ = PlanAdopt(root, "CLAUDE.md", rs, true)
	write(t, filepath.Join(root, "AGENTS.md"), "# Old, with a new line\n")
	if _, err := Apply(root, plan); err == nil {
		t.Error("adopt --replace wrote over a source that changed")
	}
	// A plan made twice from the same files is the same plan; from other
	// files it is another.
	root = project(t, map[string]string{"CLAUDE.md": "# Rules\n"})
	a, _ := PlanAdopt(root, "CLAUDE.md", rs, false)
	b, _ := PlanAdopt(root, "CLAUDE.md", rs, false)
	write(t, filepath.Join(root, "CLAUDE.md"), "# Other rules\n")
	c, _ := PlanAdopt(root, "CLAUDE.md", rs, false)
	if Fingerprint(a) != Fingerprint(b) || Fingerprint(a) == Fingerprint(c) || Fingerprint(nil) == Fingerprint(a) {
		t.Error("fingerprints don't tell plans apart")
	}
}

func TestLinksAreLeftAsTheyAre(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	rs := readers("2.1.332")
	// A link whose target isn't there (a submodule not fetched yet) is
	// still the person's: sync doesn't put AFK's file in its place.
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n"})
	link := filepath.Join(root, "GEMINI.md")
	if err := os.Symlink("../shared-rules/GEMINI.md", link); err != nil {
		t.Fatal(err)
	}
	st := Scan(root, rs)
	wantStates(t, st, map[string]string{"gemini": Missing})
	if row, _ := st.Row("gemini"); !strings.Contains(row.Note, "GEMINI.md is there and can't be read") {
		t.Errorf("note %q", row.Note)
	}
	plan, err := Plan(root, rs)
	apply(t, root, plan, err)
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link was replaced: %v", err)
	}
	// Even a plan made before the link was: Apply looks again.
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n"})
	plan, _ = Plan(root, rs)
	if err := os.Symlink("../shared-rules/GEMINI.md", filepath.Join(root, "GEMINI.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(root, plan); err == nil {
		t.Error("a link that appeared was written over")
	}

	// link and adopt don't turn a linked file into a regular one.
	shared := filepath.Join(t.TempDir(), "dotfiles-CLAUDE.md")
	write(t, shared, "# my shared claude rules\n")
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n"})
	claude := filepath.Join(root, "CLAUDE.md")
	if err := os.Symlink(shared, claude); err != nil {
		t.Fatal(err)
	}
	if plan, err := PlanLink(root, "CLAUDE.md", rs); err == nil {
		t.Errorf("link takes a linked file: %+v", plan)
	}
	if plan, err := PlanAdopt(root, "CLAUDE.md", rs, true); err == nil {
		t.Errorf("adopt takes a linked file: %+v", plan)
	}
	if fi, _ := os.Lstat(claude); fi.Mode()&os.ModeSymlink == 0 || mustRead(t, shared) != "# my shared claude rules\n" {
		t.Error("the linked file changed")
	}
}

// AFK writes a project's files, never one a linked folder leads to.
func TestNothingIsWrittenOutsideTheProject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	rs := readers("2.1.332")
	outside := t.TempDir()
	write(t, filepath.Join(outside, "CLAUDE.md"), "# my rules for every project\n")
	root := project(t, nil)
	if err := os.Symlink(outside, filepath.Join(root, ".claude")); err != nil {
		t.Fatal(err)
	}
	if plan, err := PlanAdopt(root, ".claude/CLAUDE.md", rs, false); err == nil || !strings.Contains(err.Error(), "leaves this project") {
		t.Errorf("adopt through a linked folder: %+v %v", plan, err)
	}
	write(t, filepath.Join(root, "AGENTS.md"), "# Rules\n")
	if plan, err := PlanLink(root, ".claude/CLAUDE.md", rs); err == nil {
		t.Errorf("link through a linked folder: %+v", plan)
	}
	// Apply checks for itself, whatever plan it is handed.
	for _, a := range []Action{{Kind: "write", Path: ".claude/CLAUDE.md", content: "x"}, {Kind: "write", Path: ".claude/new/NEW.md", content: "x"}} {
		if _, err := Apply(root, []Action{a}); err == nil {
			t.Errorf("apply wrote %s through a linked folder", a.Path)
		}
	}
	if got := mustRead(t, filepath.Join(outside, "CLAUDE.md")); got != "# my rules for every project\n" {
		t.Errorf("the file outside changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); err == nil {
		t.Error("a folder was made outside the project")
	}
	// A linked folder that stays inside the project is fine, and so is a
	// project reached through a link.
	root = project(t, map[string]string{"real/CLAUDE.md": "# Rules\n"})
	if err := os.Symlink("real", filepath.Join(root, ".claude")); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanAdopt(root, ".claude/CLAUDE.md", rs, false)
	apply(t, root, plan, err)
	via := filepath.Join(t.TempDir(), "link-to-project")
	if err := os.Symlink(root, via); err != nil {
		t.Fatal(err)
	}
	if st := Scan(via, rs); st.Source != Source {
		t.Errorf("source through a linked project: %q", st.Source)
	}
	if _, err := Plan(via, rs); err != nil {
		t.Error(err)
	}
}

// Personal and override files are never offered, linked or adopted.
func TestPersonalFilesAreNeverShared(t *testing.T) {
	rs := readers("2.1.332")
	// The only file is a personal one: nothing here is for the others.
	root := project(t, map[string]string{"CLAUDE.local.md": "mine\n"})
	st := Scan(root, rs)
	wantStates(t, st, map[string]string{"codex": None, "claude": OK})
	for _, r := range st.Rows {
		if r.File == "CLAUDE.local.md" || r.Starts() {
			t.Errorf("%s: %+v", r.Harness, r)
		}
	}
	if len(st.Files) != 1 || !st.Files[0].Personal {
		t.Errorf("files %+v", st.Files)
	}
	if plan, err := PlanAdopt(root, "CLAUDE.local.md", rs, false); err == nil {
		t.Errorf("adopt takes a personal file: %+v", plan)
	}
	// Beside a shared file, the shared one is what is offered.
	root = project(t, map[string]string{"CLAUDE.local.md": "mine\n", "CLAUDE.md": "# Rules\n"})
	wantStates(t, Scan(root, rs), map[string]string{"codex": Missing + " adopt CLAUDE.md"})
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", "AGENTS.override.md": "mine\n", "CLAUDE.local.md": "mine\n"})
	if plan, err := PlanLink(root, "CLAUDE.local.md", rs); err == nil {
		t.Errorf("link takes a personal file: %+v", plan)
	}
	if plan, err := PlanAdopt(root, "AGENTS.override.md", rs, true); err == nil {
		t.Errorf("adopt --replace takes an override file: %+v", plan)
	}
	for name, want := range map[string]bool{"CLAUDE.local.md": true, ".qwen/QWEN.local.md": true, "AGENTS.override.md": true, "CLAUDE.md": false, "local.md": false} {
		if Personal(name) != want {
			t.Errorf("Personal(%s) = %v", name, !want)
		}
	}
}

// The fix a row names is one that runs.
func TestTheNamedFixWorks(t *testing.T) {
	rs := readers("2.1.332")
	// AFK's pointer with someone's rules added under it, and no source:
	// their rules are what is adopted, without AFK's own lines.
	root := project(t, map[string]string{"GEMINI.md": pointer("GEMINI.md", claudeForm) + "\n# my Gemini rules\n"})
	st := Scan(root, rs)
	wantStates(t, st, map[string]string{"codex": Missing + " adopt GEMINI.md"})
	plan, err := PlanAdopt(root, "GEMINI.md", rs, false)
	apply(t, root, plan, err)
	if got := mustRead(t, filepath.Join(root, "AGENTS.md")); got != "# my Gemini rules\n" {
		t.Errorf("AGENTS.md %q", got)
	}
	wantStates(t, Scan(root, rs), map[string]string{"codex": OK, "gemini": OK})
	// One of AFK's own, untouched, has nothing to adopt and nothing to
	// add a line to.
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", "GEMINI.md": pointer("GEMINI.md", claudeForm)})
	if plan, err := PlanAdopt(root, "GEMINI.md", rs, true); err == nil {
		t.Errorf("adopt takes AFK's own file: %+v", plan)
	}
	if plan, err := PlanLink(root, "GEMINI.md", rs); err == nil {
		t.Errorf("link takes AFK's own file: %+v", plan)
	}
}

// A file whose text became the source is not left as a second copy for a
// CLI that reads the source anyway.
func TestAnAdoptedFileIsNotASecondCopy(t *testing.T) {
	copilot := Reader{Harness: "copilot", Installed: true,
		Groups: [][]string{{"AGENTS.md", ".github/copilot-instructions.md", "CLAUDE.md", ".claude/CLAUDE.md", "GEMINI.md"}}}
	rs := append(readers("2.1.332"), copilot)
	root := project(t, map[string]string{".github/copilot-instructions.md": "# v1\n"})
	plan, err := PlanAdopt(root, ".github/copilot-instructions.md", rs, false)
	if err != nil || len(plan) != 4 || !strings.Contains(plan[1].Note, "a one-line note that its text is in AGENTS.md") {
		t.Fatalf("%+v %v", plan, err)
	}
	apply(t, root, plan, nil)
	got := mustRead(t, filepath.Join(root, ".github", "copilot-instructions.md"))
	if strings.Contains(got, "# v1") || !strings.HasPrefix(got, markPrefix+"note about AGENTS.md sha256:") || strings.Count(got, "\n") != 1 {
		t.Errorf("the adopted file:\n%s", got)
	}
	write(t, filepath.Join(root, "AGENTS.md"), "# v2\n")
	st := Scan(root, rs)
	wantStates(t, st, map[string]string{"copilot": OK})
	for _, f := range st.Files {
		if f.Stale && f.Path == ".github/copilot-instructions.md" {
			t.Errorf("%s is called out of date", f.Path)
		}
	}
	if !WrittenByAFK(root, ".github/copilot-instructions.md") {
		t.Error("the note isn't seen as AFK's")
	}
}

// A copy of AFK's is brought up to date even when no installed CLI's row
// complains about it: a CLI that reads the source and the copy would get
// two versions of the rules.
func TestEveryStaleCopyIsRefreshed(t *testing.T) {
	both := Reader{Harness: "both", Installed: true, Groups: [][]string{{"AGENTS.md", "COPYCAT.md"}}}
	rs := []Reader{{Harness: "copycat", Installed: true, Writes: "COPYCAT.md", Groups: [][]string{{"COPYCAT.md"}}}, both}
	root := project(t, map[string]string{"AGENTS.md": "# v1\n"})
	plan, err := Plan(root, rs)
	apply(t, root, plan, err)
	write(t, filepath.Join(root, "AGENTS.md"), "# v2\n")
	// The CLI the copy was for is gone from this machine.
	rs[0].Installed = false
	st := Scan(root, rs)
	wantStates(t, st, map[string]string{"both": OK})
	if len(st.Files) != 2 || !st.Files[1].Stale {
		t.Errorf("files %+v", st.Files)
	}
	plan, err = Plan(root, rs)
	if err != nil || len(plan) != 1 || plan[0].Kind != "refresh" || plan[0].Path != "COPYCAT.md" || strings.Join(plan[0].For, ",") != "both" {
		t.Fatalf("%+v %v", plan, err)
	}
	apply(t, root, plan, nil)
	if got := mustRead(t, filepath.Join(root, "COPYCAT.md")); !strings.HasSuffix(got, "-->\n# v2\n") {
		t.Errorf("copy:\n%s", got)
	}
	if plan, _ := Plan(root, rs); len(plan) != 0 {
		t.Errorf("a second sync plans %+v", plan)
	}
}

// An instructions file is small text. AFK doesn't wait on a pipe or read
// a device to its end.
func TestOnlySmallRegularFilesAreRead(t *testing.T) {
	rs := readers("2.1.332")
	big := strings.Repeat("x", MaxFile+1)
	root := project(t, map[string]string{"AGENTS.md": big})
	if st := Scan(root, rs); st.Source != "" {
		t.Errorf("a source over 1 MiB is read: %q", st.Source)
	}
	if _, err := Plan(root, rs); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Errorf("plan: %v", err)
	}
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": big})
	if _, err := PlanLink(root, "CLAUDE.md", rs); err == nil {
		t.Error("a 1 MiB file is linked")
	}
	root = project(t, map[string]string{"AGENTS.md": strings.Repeat("x", MaxFile)})
	if st := Scan(root, rs); st.Source != Source {
		t.Error("a source of exactly 1 MiB isn't read")
	}
}

// On a file system that ignores case, claude.md is CLAUDE.md.
func TestAFileUnderAnotherSpelling(t *testing.T) {
	rs := readers("2.1.332")
	root := project(t, map[string]string{"CLAUDE.md": "# Rules\n"})
	if _, err := os.Stat(filepath.Join(root, "claude.md")); err != nil {
		// Here they are two names: the other one is no instructions file.
		if _, err := PlanAdopt(root, "claude.md", rs, false); err == nil {
			t.Error("adopt takes a name no CLI reads")
		}
		return
	}
	plan, err := PlanAdopt(root, "claude.md", rs, false)
	apply(t, root, plan, err)
	if got := mustRead(t, filepath.Join(root, "AGENTS.md")); got != "# Rules\n" {
		t.Errorf("AGENTS.md %q", got)
	}
	wantStates(t, Scan(root, rs), map[string]string{"claude": OK, "codex": OK})
}

// A new file of AFK's is a project file like the ones beside it, not one
// only its owner can read.
func TestANewFileIsReadable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no permission bits")
	}
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n"})
	plan, err := Plan(root, readers("2.1.332"))
	apply(t, root, plan, err)
	fi, err := os.Stat(filepath.Join(root, "GEMINI.md"))
	if err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("mode %v %v", fi.Mode(), err)
	}
}

func TestApplyWritesNothingTwice(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n"})
	rs := readers("2.1.332")
	plan, err := Plan(root, rs)
	apply(t, root, plan, err)
	// The same plan again: the files are already what it would write.
	done, err := Apply(root, plan)
	if err != nil || len(done) != 0 {
		t.Errorf("%+v %v", done, err)
	}
	names := strings.Join(Names(rs), " ") + " "
	if !strings.Contains(names, "GEMINI.md ") || strings.Count(names, " AGENTS.md ") != 1 {
		t.Errorf("names %q", names)
	}
}
