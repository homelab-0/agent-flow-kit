package instructions

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Scan runs before every task and for every route card, so a file is
// planned once however many CLIs' rows name it. Before, a project with
// only a CLAUDE.md planned its adopt eight times, and a 200 KiB file took
// two seconds.
func TestScanPlansAFileOnce(t *testing.T) {
	all := builtin(func(string) bool { return true }, "2.1.200")
	for name, files := range map[string]map[string]string{
		"no source":     {"CLAUDE.md": "# mine\n"},
		"with a source": {"AGENTS.md": "# rules\n", "CLAUDE.md": "# mine\n", "GEMINI.md": "# gem\n"},
	} {
		root := project(t, files)
		made := map[string]int{}
		planning = func(fix, file string) { made[fix+" "+file]++ }
		st := Scan(root, all)
		planning = nil
		named := 0
		for _, r := range st.Rows {
			if r.Fix == FixAdopt || r.Fix == FixLink {
				named++
			}
		}
		if named < 2 {
			t.Fatalf("%s: setup: %d rows name a link or an adopt, and the test needs several", name, named)
		}
		if len(made) == 0 {
			t.Errorf("%s: nothing was planned, and %d rows name a fix", name, named)
		}
		for what, n := range made {
			if n != 1 {
				t.Errorf("%s: %s was planned %d times in one scan", name, what, n)
			}
		}
	}
}

// The quick way through a text with no include line gives what reading
// every line in every CLI's form gives.
func TestHandWrittenIsWhatReadingEveryLineGives(t *testing.T) {
	slow := func(body, rel string, readers []Reader) (string, string) {
		var keep []string
		var f fences
		commented, dropped := false, false
		inline := ""
		p := sourcePath(rel)
		for _, line := range strings.Split(body, "\n") {
			l := strings.TrimRight(line, "\r")
			own := false
			if commented || !f.in(l) {
				var vis string
				vis, commented = uncommented(l, commented)
				for _, r := range readers {
					if vis == "" || r.Include == "" || !includes(vis, r.Include, rel) {
						continue
					}
					if t := strings.TrimSpace(l); t == includeWith(r.Include, p) || t == includeWith(r.Include, "./"+p) {
						own = true
					} else if inline == "" {
						inline = strings.TrimSpace(l)
					}
				}
			}
			if !own {
				keep = append(keep, line)
			}
			dropped = dropped || own
		}
		if !dropped {
			return body, inline
		}
		return strings.TrimLeft(strings.Join(keep, "\n"), "\r\n"), inline
	}
	all := builtin(func(string) bool { return true }, "2.1.200")
	pieces := []string{
		"# head", "", "a line", "@AGENTS.md", "@./AGENTS.md", "@../AGENTS.md", "  @AGENTS.md  ", "See @AGENTS.md for the rest.",
		"(@AGENTS.md)", "x@AGENTS.md", "@AGENTS.mdx", "```", "~~~", "````", "<!--", "-->", "<!-- @AGENTS.md -->", "--> @AGENTS.md",
		"@AGENTS.md <!-- why -->", "AGENTS.md", "[rules](AGENTS.md)", "@agents.md", "\t@AGENTS.md\r",
	}
	rng := rand.New(rand.NewSource(5))
	same, differs := 0, 0
	for i := 0; i < 4000; i++ {
		var lines []string
		for n := rng.Intn(9); n >= 0; n-- {
			lines = append(lines, pieces[rng.Intn(len(pieces))])
		}
		nl := "\n"
		if rng.Intn(4) == 0 {
			nl = "\r\n"
		}
		body := strings.Join(lines, nl)
		for _, rel := range []string{"CLAUDE.md", ".claude/CLAUDE.md", Source} {
			wantText, wantInline := slow(body, rel, all)
			gotText, gotInline := handWritten(body, rel, all)
			if gotText != wantText || gotInline != wantInline {
				t.Fatalf("%s, %q:\n got %q, inline %q\nwant %q, inline %q", rel, body, gotText, gotInline, wantText, wantInline)
			}
			if wantText == body && wantInline == "" {
				same++
			} else {
				differs++
			}
			for _, r := range all {
				want := false
				if r.Include != "" {
					// Line by line, the way includes read it before.
					var f fences
					commented := false
					p := sourcePath(rel)
					for _, line := range strings.Split(body, "\n") {
						line = strings.TrimRight(line, "\r")
						if !commented && f.in(line) {
							continue
						}
						if line, commented = uncommented(line, commented); line != "" && includesIn(line, []string{includeWith(r.Include, p), includeWith(r.Include, "./"+p)}) {
							want = true
						}
					}
				}
				if got := includes(body, r.Include, rel); got != want {
					t.Fatalf("includes(%q, %q, %s) = %v, want %v", body, r.Include, rel, got, want)
				}
			}
		}
	}
	if same < 500 || differs < 500 {
		t.Fatalf("setup: %d texts with nothing to take out and %d with something; the test needs plenty of both", same, differs)
	}
}

// The reason a fix isn't named quotes the line in the way. A paragraph
// written on one line is cut: the note goes into the status table, the
// Config tab's row and the warning before a run.
func TestARowsNoteQuotesTheStartOfALongLine(t *testing.T) {
	para := "See @AGENTS.md for the rest. " + strings.Repeat("And a sentence more of the same paragraph. ", 200)
	for name, files := range map[string]map[string]string{
		"an include in a sentence":      {"CLAUDE.md": "# mine\n" + para + "\n"},
		"a line that would name itself": {".claude/CLAUDE.md": "# mine\n" + strings.Replace(para, "@AGENTS.md", "@../AGENTS.md", 1) + "\n@AGENTS.md and more, so the line stays. " + para + "\n"},
	} {
		root := project(t, files)
		r, _ := Scan(root, installedOnly("claude", "codex")).Row("codex")
		if r.Fix != "" {
			t.Fatalf("%s: setup: codex's row names %s %s", name, r.Fix, r.File)
		}
		if !strings.Contains(r.Note, "…") || len(r.Note) > 600 {
			t.Errorf("%s: codex's note is %d bytes long: %.200s", name, len(r.Note), r.Note)
		}
		if !strings.Contains(r.Note, "AGENTS.md for the rest.") && !strings.Contains(r.Note, "and more, so the line stays.") {
			t.Errorf("%s: the note no longer shows which line it is: %.300s", name, r.Note)
		}
	}
	if got := cutLine(strings.Repeat("é", 80)); got != strings.Repeat("é", 80) {
		t.Errorf("a line of 80 letters is cut: %q", got)
	}
	if got := cutLine(strings.Repeat("é", 81)); got != strings.Repeat("é", 80)+"…" {
		t.Errorf("a line of 81 letters: %q", got)
	}
}

// With no source, the row names the first file adopt takes. CLAUDE.md
// can't be adopted for a sentence in it, and GEMINI.md can.
func TestAnotherFileThatAdoptTakesIsNamed(t *testing.T) {
	root := project(t, map[string]string{"CLAUDE.md": "# mine\nSee @AGENTS.md for the rest.\n", "GEMINI.md": "# gem\n"})
	rs := installedOnly("claude", "codex", "gemini")
	if _, err := PlanAdopt(root, "CLAUDE.md", rs, true); err == nil {
		t.Fatal("setup: adopt CLAUDE.md runs")
	}
	r, _ := Scan(root, rs).Row("codex")
	if r.Fix != FixAdopt || r.File != "GEMINI.md" || r.Adopt != AdoptPlain {
		t.Errorf("codex is %s with fix %q %q (%s), want adopt GEMINI.md: %s", r.State, r.Fix, r.File, r.Adopt, r.Note)
	}
	everyNamedFixRuns(t, root, rs)
	// With neither, the note gives the first file's reason and no fix.
	root = project(t, map[string]string{"CLAUDE.md": "# mine\nSee @AGENTS.md for the rest.\n", "GEMINI.md": "# gem\nAnd @AGENTS.md too.\n"})
	r, _ = Scan(root, rs).Row("codex")
	if r.Fix != "" || r.File != "" || !strings.Contains(r.Note, "no change to offer for CLAUDE.md") {
		t.Errorf("codex names %q %q: %s", r.Fix, r.File, r.Note)
	}
}

// With a source: a CLI that can't include a file reads two of the
// person's. The first can't be adopted, the second can, and the row names
// the second.
func TestTheSecondFileACLIReadsIsNamedWhenTheFirstIsRefused(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# rules\n", "X.md": "# x\nSee @AGENTS.md for the rest.\n", "Y.md": "# y\n"})
	rs := []Reader{
		{Harness: "claude", Groups: [][]string{{"CLAUDE.md"}}, Include: "@{path}", Writes: "CLAUDE.md", Installed: true},
		{Harness: "plain", Groups: [][]string{{"X.md", "Y.md"}}, Installed: true},
	}
	if _, err := PlanAdopt(root, "X.md", rs, true); err == nil {
		t.Fatal("setup: adopt X.md runs")
	}
	r, _ := Scan(root, rs).Row("plain")
	if r.State != Shadowed || r.Fix != FixAdopt || r.File != "Y.md" || r.Adopt != AdoptReplace {
		t.Errorf("plain is %s with fix %q %q (%s), want adopt Y.md with --replace: %s", r.State, r.Fix, r.File, r.Adopt, r.Note)
	}
	everyNamedFixRuns(t, root, rs)
}

// Claude reads a CLAUDE.md someone wrote and a .claude/CLAUDE.md that is
// a link to an old copy of AFK's outside the project. AFK leaves the link
// alone, and still names the line it can add to CLAUDE.md, which makes
// claude ok.
func TestAStaleLinkLeavesTheLinkFixThatWorks(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "proj")
	write(t, filepath.Join(root, "AGENTS.md"), "# rules\n")
	write(t, filepath.Join(root, "CLAUDE.md"), "# mine\n")
	write(t, filepath.Join(base, "outside", "afkcopy.md"), copyOf([]byte("# older\n")))
	_ = os.MkdirAll(filepath.Join(root, ".claude"), 0o755)
	if err := os.Symlink(filepath.Join(base, "outside", "afkcopy.md"), filepath.Join(root, ".claude", "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	rs := installedOnly("claude")
	before, _ := Scan(root, rs).Row("claude")
	if before.State != Shadowed || before.Fix != FixLink || before.File != "CLAUDE.md" {
		t.Fatalf("claude is %s with fix %q %q: %s", before.State, before.Fix, before.File, before.Note)
	}
	if !strings.Contains(before.Note, ".claude/CLAUDE.md is a link to AFK's copy of an older "+Source+", and AFK leaves links as they are") {
		t.Errorf("the note no longer says what the link is: %s", before.Note)
	}
	plan, err := PlanLink(root, "CLAUDE.md", rs)
	if err != nil || len(plan) == 0 {
		t.Fatalf("link CLAUDE.md: %d changes, %v", len(plan), err)
	}
	if _, err := Apply(root, plan); err != nil {
		t.Fatal(err)
	}
	if after, _ := Scan(root, rs).Row("claude"); after.State != OK {
		t.Errorf("after link CLAUDE.md claude is %s: %s", after.State, after.Note)
	}
	// With nothing of the person's beside the link there is still no fix.
	if err := os.Remove(filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if alone, _ := Scan(root, rs).Row("claude"); alone.State != Stale || alone.Fix != "" {
		t.Errorf("with only the link claude is %s with fix %q %q: %s", alone.State, alone.Fix, alone.File, alone.Note)
	}
}

// Link is refused (the file is in a linked folder) and so is adopt (the
// source is a link). The row names neither, and its note doesn't tell the
// person to run the adopt that is refused.
func TestTheNoteNamesNoAdoptThatIsRefused(t *testing.T) {
	root := project(t, map[string]string{"shared/rules.md": "# rules\n", "cfg/CLAUDE.md": "# mine\n"})
	if err := os.Symlink("shared/rules.md", filepath.Join(root, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	_ = os.Symlink("cfg", filepath.Join(root, ".claude"))
	_ = os.Symlink("nowhere.md", filepath.Join(root, "CLAUDE.md"))
	rs := installedOnly("claude")
	r, _ := Scan(root, rs).Row("claude")
	if _, err := PlanAdopt(root, ".claude/CLAUDE.md", rs, true); err == nil {
		t.Fatal("setup: adopt runs")
	}
	_, err := PlanLink(root, ".claude/CLAUDE.md", rs)
	if err == nil || !strings.Contains(err.Error(), "afk instructions adopt .claude/CLAUDE.md") {
		t.Fatalf("setup: link's own refusal no longer names adopt: %v", err)
	}
	if r.Fix != "" || r.File != "" || r.Adopt != "" {
		t.Errorf("the row names %q %q (%s), and both are refused: %s", r.Fix, r.File, r.Adopt, r.Note)
	}
	if strings.Contains(r.Note, "afk instructions adopt") {
		t.Errorf("the note names an adopt that is refused:\n%s", r.Note)
	}
	if !strings.Contains(r.Note, "no change to offer for .claude/CLAUDE.md") || !strings.Contains(r.Note, "through a link from another folder") {
		t.Errorf("the note no longer says why:\n%s", r.Note)
	}
}

// Two CLIs get the source only through the same hand-written file. The
// line for it is planned once for both rows.
func TestScanPlansALinkOnceForEveryRowThatNamesIt(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# rules\n", "X.md": "# x\n"})
	rs := []Reader{
		{Harness: "one", Groups: [][]string{{"X.md"}}, Include: "@{path}", Installed: true},
		{Harness: "two", Groups: [][]string{{"X.md"}}, Include: "@{path}", Installed: true},
		{Harness: "three", Groups: [][]string{{"X.md"}}, Include: "#include {path}", Installed: true},
	}
	made := map[string]int{}
	planning = func(fix, file string) { made[fix+" "+file]++ }
	st := Scan(root, rs)
	planning = nil
	for _, r := range st.Rows {
		if r.Fix != FixLink || r.File != "X.md" {
			t.Fatalf("setup: %s names %q %q: %s", r.Harness, r.Fix, r.File, r.Note)
		}
	}
	if made["link X.md"] != 1 || made["adopt X.md"] != 1 || len(made) != 2 {
		t.Errorf("three rows name link X.md, and the plans made were %v", made)
	}
}

// A CLI that can't include a file reads the same file as one that can. A
// line added to the file does nothing for the first, so its row names
// adopt, whatever the other's row names.
func TestACLIThatCannotIncludeIsNotOfferedALine(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# rules\n", "X.md": "# x\n"})
	rs := []Reader{
		{Harness: "can", Groups: [][]string{{"X.md"}}, Include: "@{path}", Installed: true},
		{Harness: "cannot", Groups: [][]string{{"X.md"}}, Installed: true},
	}
	if _, err := PlanLink(root, "X.md", rs); err != nil {
		t.Fatalf("setup: link X.md is refused: %v", err)
	}
	st := Scan(root, rs)
	if r, _ := st.Row("can"); r.Fix != FixLink || r.File != "X.md" {
		t.Errorf("can names %q %q: %s", r.Fix, r.File, r.Note)
	}
	if r, _ := st.Row("cannot"); r.Fix != FixAdopt || r.File != "X.md" || r.Adopt != AdoptReplace {
		t.Errorf("cannot names %q %q (%s): %s", r.Fix, r.File, r.Adopt, r.Note)
	}
}

// A line that would name the source itself once the file's text is at the
// root is quoted in the refusal, cut when it is a paragraph.
func TestTheLineThatWouldNameTheSourceIsCut(t *testing.T) {
	long := "See @AGENTS.md for the rest. " + strings.Repeat("And a sentence more of the same paragraph. ", 200)
	root := project(t, map[string]string{".claude/CLAUDE.md": "# mine\n" + long + "\n"})
	rs := installedOnly("claude", "codex")
	_, err := PlanAdopt(root, ".claude/CLAUDE.md", rs, true)
	if err == nil || !strings.Contains(err.Error(), "would include "+Source+" itself") {
		t.Fatalf("setup: adopt .claude/CLAUDE.md: %v", err)
	}
	if msg := err.Error(); len(msg) > 500 || !strings.Contains(msg, "See @AGENTS.md for the rest.") || !strings.Contains(msg, "…") {
		t.Errorf("the refusal is %d bytes: %.300s", len(msg), msg)
	}
}
