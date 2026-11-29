package instructions

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// adopt of a file that says what AGENTS.md already says turns the file
// into a pointer. When AGENTS.md changes or goes while AFK asks, the text
// would be in no file: the plan holds AGENTS.md to what it said.
func TestAdoptHoldsTheSourceToWhatItSaid(t *testing.T) {
	rs := readers("2.1.332")
	for _, c := range []struct {
		name string
		then func(root string)
	}{
		{"source rewritten", func(root string) { write(t, filepath.Join(root, "AGENTS.md"), "# something else entirely\n") }},
		{"source deleted", func(root string) { _ = os.Remove(filepath.Join(root, "AGENTS.md")) }},
	} {
		root := project(t, map[string]string{"AGENTS.md": "# The rules\nrule one\n", "CLAUDE.md": "# The rules\nrule one\n"})
		plan, err := PlanAdopt(root, "CLAUDE.md", rs, false)
		if err != nil {
			t.Fatal(err)
		}
		c.then(root) // while "Go ahead? [y/N]" waits
		done, err := Apply(root, plan)
		if err == nil || len(done) != 0 {
			t.Errorf("%s: apply wrote %+v, err %v", c.name, done, err)
		}
		if got := mustRead(t, filepath.Join(root, "CLAUDE.md")); !strings.Contains(got, "rule one") {
			t.Errorf("%s: CLAUDE.md lost its text:\n%s", c.name, got)
		}
		if _, err := os.Stat(filepath.Join(root, "GEMINI.md")); err == nil {
			t.Errorf("%s: GEMINI.md was written", c.name)
		}
	}
}

// adopt plans every file a yes writes: with a source in place, the files
// afk instructions sync would write are part of the same plan, checked
// before anything is written.
func TestAdoptPlansWhatSyncWouldWrite(t *testing.T) {
	rs := readers("2.1.332")
	root := project(t, map[string]string{"AGENTS.md": "# Old\n", "CLAUDE.md": "# New\n", "COPYCAT.md": copyOf([]byte("# Old\n"))})
	plan, err := PlanAdopt(root, "CLAUDE.md", rs, true)
	if err != nil {
		t.Fatal(err)
	}
	var says []string
	for _, a := range plan {
		says = append(says, a.Says())
	}
	want := []string{
		"AGENTS.md is replaced with the text of CLAUDE.md",
		"CLAUDE.md becomes a pointer to AGENTS.md",
		"GEMINI.md is written for gemini: a pointer to AGENTS.md",
		"COPYCAT.md is written again for copycat: AFK's file, brought up to date with AGENTS.md",
	}
	if strings.Join(says, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the plan says:\n%s", strings.Join(says, "\n"))
	}
	// A file that turns up where one of them would go stops all of it.
	write(t, filepath.Join(root, "GEMINI.md"), "# mine, written meanwhile\n")
	if done, err := Apply(root, plan); err == nil || len(done) != 0 {
		t.Fatalf("apply wrote %+v, err %v", done, err)
	}
	if got := mustRead(t, filepath.Join(root, "AGENTS.md")) + mustRead(t, filepath.Join(root, "CLAUDE.md")); got != "# Old\n# New\n" {
		t.Errorf("files changed: %q", got)
	}
	// Without it the plan runs, and sync has nothing left to do.
	if err := os.Remove(filepath.Join(root, "GEMINI.md")); err != nil {
		t.Fatal(err)
	}
	apply(t, root, plan, nil)
	if got := mustRead(t, filepath.Join(root, "COPYCAT.md")); got != copyOf([]byte("# New\n")) {
		t.Errorf("COPYCAT.md:\n%s", got)
	}
	if more, err := Plan(root, rs); err != nil || len(more) != 0 {
		t.Errorf("sync still plans %+v %v", more, err)
	}
	// link adds its line and nothing else.
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": "# Claude only\n"})
	plan, err = PlanLink(root, "CLAUDE.md", rs)
	if err != nil || len(plan) != 1 || plan[0].Says() != "CLAUDE.md gets the line @AGENTS.md at its top" {
		t.Fatalf("%+v %v", plan, err)
	}
}

// A fence is closed only by the same character, at least as long, and a
// line that starts with a code span opens none.
func TestFences(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       bool
	}{
		{"~~~ inside a ``` block", "```\n~~~\n@AGENTS.md\n```\n", false},
		{"``` inside a ```` block", "````\n```\n@AGENTS.md\n```\n````\n", false},
		{"``` inside a ~~~ block", "~~~md\n```\n@AGENTS.md\n~~~\n", false},
		{"a fence in a list", "- like this:\n\n    ```\n    @AGENTS.md\n    ```\n", false},
		{"a line that starts with a ```code span```", "```afk instructions sync``` writes the file.\n\n@AGENTS.md\n", true},
		{"include after a block that holds ~~~", "```\n~~~\n```\n@AGENTS.md\n", true},
		{"include after a closed block", "```sh\nmake\n```\n\n@AGENTS.md\n", true},
		{"an include commented out", "<!-- @AGENTS.md -->\n", false},
		{"commented out over lines", "<!--\n@AGENTS.md\n-->\n", false},
		{"after a comment", "<!-- see --> @AGENTS.md\n", true},
		{"a comment between two words", "see<!-- -->@AGENTS.md\n", true},
	} {
		if got := includes(c.text, claudeForm, "CLAUDE.md"); got != c.want {
			t.Errorf("%s: includes = %v, want %v", c.name, got, c.want)
		}
	}
}

// The fix a row names is one that runs: none is named for a link.
func TestNoFixIsNamedForALink(t *testing.T) {
	rs := readers("2.1.332")
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n", "docs/CLAUDE.md": "# Claude only\n"})
	if err := os.Symlink("docs/CLAUDE.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	row, _ := Scan(root, rs).Row("claude")
	if row.State != Shadowed || row.Fix != "" || row.File != "" || !strings.Contains(row.Note, "CLAUDE.md is a link to another file, and AFK leaves links as they are") {
		t.Errorf("claude: %+v", row)
	}
	// And without a source: there is nothing AFK would make one from.
	root = project(t, map[string]string{"docs/CLAUDE.md": "# Claude only\n"})
	if err := os.Symlink("docs/CLAUDE.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	row, _ = Scan(root, rs).Row("codex")
	if row.State != Missing || row.Fix != "" || !strings.Contains(row.Note, "is a link to another file") {
		t.Errorf("codex: %+v", row)
	}
	// With a file beside the link, that file is the one named.
	write(t, filepath.Join(root, "GEMINI.md"), "# Gemini only\n")
	row, _ = Scan(root, rs).Row("codex")
	if row.Fix != FixAdopt || row.File != "GEMINI.md" {
		t.Errorf("codex: %+v", row)
	}
	if _, err := PlanAdopt(root, row.File, rs, false); err != nil {
		t.Errorf("the row says adopt %s, and running it says: %v", row.File, err)
	}
}

// The first line of a pointer AFK wrote before pointers carried a hash,
// with a line of someone's own under it, is not AFK's file.
func TestAnEditedOldPointerIsItsEditors(t *testing.T) {
	rs := readers("2.1.332")
	for _, body := range oldPointers {
		if k := classify(oldPointerMark+"\n"+body+"\n", []byte("# Rules\n")); k.by != "afk" || k.what != whatPointer {
			t.Errorf("%q: %+v", body, k)
		}
	}
	mine := oldPointerMark + "\nGemini: answer in German (the rest is in AGENTS.md)\n"
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n", "GEMINI.md": mine})
	if WrittenByAFK(root, "GEMINI.md") {
		t.Error("an edited old pointer is called AFK's")
	}
	plan, err := Plan(root, rs)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = Apply(root, plan)
	if got := mustRead(t, filepath.Join(root, "GEMINI.md")); got != mine {
		t.Errorf("sync wrote over a line someone wrote:\n%s", got)
	}
}

// A file that can't be written is found before anything is written: here
// a folder that is a link to nowhere.
func TestApplyWritesNothingWhenOneFileCantBeWritten(t *testing.T) {
	rs := []Reader{
		{Harness: "a", Installed: true, Include: claudeForm, Writes: "A.md", Groups: [][]string{{"A.md"}}},
		{Harness: "b", Installed: true, Include: claudeForm, Writes: ".d/B.md", Groups: [][]string{{".d/B.md"}}},
	}
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n"})
	if err := os.Symlink(filepath.Join(root, "nowhere", "at", "all"), filepath.Join(root, ".d")); err != nil {
		t.Skip(err)
	}
	plan, err := Plan(root, rs)
	if err != nil || len(plan) != 2 {
		t.Fatalf("%+v %v", plan, err)
	}
	done, err := Apply(root, plan)
	if _, statErr := os.Stat(filepath.Join(root, "A.md")); err == nil || len(done) != 0 || statErr == nil {
		t.Errorf("apply err %v, done %+v, A.md there: %v", err, done, statErr == nil)
	}
	// A file where a folder would go is no folder of the project.
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", ".f": "x"})
	if p, err := inProject(root, ".f/B.md"); err == nil {
		t.Errorf("inProject gave %s", p)
	}
}

// A project at the root of a file system (a container's /, a drive).
func TestInProjectAtTheFileSystemRoot(t *testing.T) {
	if _, err := inProject(string(filepath.Separator), "no-such-folder-for-this-test/CLAUDE.md"); err != nil {
		t.Errorf("a folder under the root is refused: %v", err)
	}
}

// A CLI too old to read a name (or one AFK couldn't ask) gets no pointer
// under that name.
func TestNoPointerForAFileThisInstallDoesNotRead(t *testing.T) {
	rs := readers("") // a Claude Code AFK couldn't ask
	root := project(t, map[string]string{".claude/AGENTS.md": "# Rules\n"})
	plan, err := PlanAdopt(root, ".claude/AGENTS.md", rs, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range plan {
		if a.Path == ".claude/AGENTS.md" && contains(a.For, "claude") {
			t.Errorf("%s for %v: this Claude Code is taken not to read it", a.Says(), a.For)
		}
	}
	// It gets its own file in the same plan, and ends up with the rules.
	apply(t, root, plan, nil)
	wantStates(t, Scan(root, rs), map[string]string{"claude": OK})
}

// A file AFK can't read brings the source to nobody, even when the source
// is empty too.
func TestAnUnreadableFileBringsNothing(t *testing.T) {
	rs := readers("2.1.332")
	root := project(t, map[string]string{"AGENTS.md": "", "CLAUDE.md": strings.Repeat("x", MaxFile+1)})
	if row, _ := Scan(root, rs).Row("claude"); row.State == OK {
		t.Errorf("claude: %s (%s)", row.State, row.Note)
	}
}

// A copy AFK made when it hashed the source byte for byte, from a source
// with CRLF line ends, is still AFK's.
func TestACopyHashedByItsBytes(t *testing.T) {
	src := "# Rules\r\nrule\r\n"
	old := markPrefix + "copy of " + Source + " sha256:" + rawHash([]byte(src)) + ". " + editSource + " -->\n" + src
	root := project(t, map[string]string{"AGENTS.md": src, "COPYCAT.md": old})
	if k := classify(old, []byte(src)); k.by != "afk" || !k.current {
		t.Errorf("%+v", k)
	}
	if !WrittenByAFK(root, "COPYCAT.md") {
		t.Error("not AFK's")
	}
	write(t, filepath.Join(root, "AGENTS.md"), "# Rules\r\nanother\r\n")
	if k := classify(old, []byte("# Rules\r\nanother\r\n")); k.by != "afk" || !k.stale {
		t.Errorf("after the source moved on: %+v", k)
	}
}

// A file written for no CLI on this machine doesn't say "for :".
func TestAnActionForNobody(t *testing.T) {
	rs := []Reader{{Harness: "copycat", Writes: "COPYCAT.md", Groups: [][]string{{"COPYCAT.md"}}}, {Harness: "codex", Installed: true, Groups: [][]string{{"AGENTS.md"}}}}
	root := project(t, map[string]string{"AGENTS.md": "# v2\n", "COPYCAT.md": copyOf([]byte("# v1\n"))})
	plan, err := Plan(root, rs)
	if err != nil || len(plan) != 1 {
		t.Fatalf("%+v %v", plan, err)
	}
	if got := plan[0].Wrote("Wrote"); got != "Wrote COPYCAT.md: AFK's file, brought up to date with AGENTS.md" {
		t.Error(got)
	}
	if got := plan[0].Says(); got != "COPYCAT.md is written again: AFK's file, brought up to date with AGENTS.md" {
		t.Error(got)
	}
}

// link, then adopt --replace of the same file: the line link added stays
// out of the source, which would include itself.
func TestAdoptLeavesTheIncludeLineOut(t *testing.T) {
	rs := readers("2.1.332")
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": "# Claude only\n\n```\n@AGENTS.md\n```\n"})
	plan, err := PlanLink(root, "CLAUDE.md", rs)
	apply(t, root, plan, err)
	plan, err = PlanAdopt(root, "CLAUDE.md", rs, true)
	apply(t, root, plan, err)
	got := mustRead(t, filepath.Join(root, "AGENTS.md"))
	if includes(got, claudeForm, "AGENTS.md") {
		t.Errorf("AGENTS.md includes AGENTS.md:\n%s", got)
	}
	// The example inside the fence is the file's own text and stays.
	if got != "# Claude only\n\n```\n@AGENTS.md\n```\n" {
		t.Errorf("AGENTS.md:\n%q", got)
	}
	// A file that only includes the source has nothing to adopt.
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": "@AGENTS.md\n"})
	if plan, err := PlanAdopt(root, "CLAUDE.md", rs, true); err == nil {
		t.Errorf("planned %+v", plan)
	}
}

// oneFile reports whether two names in a project are one file, as two
// spellings are on a file system that ignores case.
func oneFile(root, a, b string) bool {
	fa, err1 := os.Stat(filepath.Join(root, filepath.FromSlash(a)))
	fb, err2 := os.Stat(filepath.Join(root, filepath.FromSlash(b)))
	return err1 == nil && err2 == nil && os.SameFile(fa, fb)
}

// builtin is every CLI as its built-in manifest has it.
func builtin(installed func(string) bool, claudeVersion string) []Reader {
	var out []Reader
	for _, a := range harness.All() {
		in := a.Manifest.Instructions
		r := Reader{Harness: a.Name, Groups: in.Reads, Pick: in.Pick, Since: in.Since, Include: in.Include, Writes: in.Writes, Installed: installed(a.Name)}
		if a.Name == "claude" {
			r.Version = claudeVersion
		}
		out = append(out, r)
	}
	return out
}

// With the built-in manifests: after sync nothing is left for sync to do
// and no CLI is still waiting for it. After adopt, which plans the sync
// that follows it, every CLI that reads anything is ok. After link, the
// CLI the row was for is ok.
func TestBuiltinManifestsConverge(t *testing.T) {
	all := builtin(func(string) bool { return true }, "2.1.332")
	var names []string
	for _, n := range Names(all) {
		if n != Source {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	sets := map[string]func(string) bool{
		"all":             func(string) bool { return true },
		"only claude":     func(h string) bool { return h == "claude" },
		"only gemini":     func(h string) bool { return h == "gemini" },
		"all but claude":  func(h string) bool { return h != "claude" },
		"all but gemini":  func(h string) bool { return h != "gemini" },
		"codex and agy":   func(h string) bool { return h == "codex" || h == "agy" },
		"copilot and pi":  func(h string) bool { return h == "copilot" || h == "pi" },
		"grok and cursor": func(h string) bool { return h == "grok" || h == "cursor" },
	}
	settled := func(t *testing.T, what, root string, rs []Reader) {
		t.Helper()
		if plan, err := Plan(root, rs); err != nil || len(plan) != 0 {
			t.Errorf("%s: sync still plans %+v %v", what, plan, err)
		}
		for _, row := range Scan(root, rs).Rows {
			if row.Fix == FixSync || row.State == Stale || (row.State == Missing && row.Fix == "") {
				t.Errorf("%s: %s is %s (%s) fix=%q file=%q", what, row.Harness, row.State, row.Note, row.Fix, row.File)
			}
		}
	}
	sync := func(t *testing.T, what, root string, rs []Reader) {
		t.Helper()
		plan, err := Plan(root, rs)
		if err != nil {
			t.Errorf("%s: plan: %v", what, err)
			return
		}
		if _, err := Apply(root, plan); err != nil {
			t.Errorf("%s: apply: %v", what, err)
			return
		}
		settled(t, what+" after sync", root, rs)
	}
	for _, ver := range []string{"", "2.1.200", "2.1.332"} {
		for set, inst := range sets {
			rs := builtin(inst, ver)
			sync(t, fmt.Sprintf("claude %q, %s, AGENTS.md", ver, set), project(t, map[string]string{"AGENTS.md": "# Rules\n"}), rs)
			for _, n := range names {
				what := fmt.Sprintf("claude %q, %s, %s", ver, set, n)
				// A source and a hand-written file beside it.
				root := project(t, map[string]string{"AGENTS.md": "# Rules\n", n: "# mine\n"})
				if oneFile(root, Source, n) {
					continue // a file system that ignores case: n is the source
				}
				sync(t, what+" beside AGENTS.md", root, rs)
				if got := mustRead(t, filepath.Join(root, filepath.FromSlash(n))); got != "# mine\n" {
					t.Errorf("%s: sync changed the hand-written file: %q", what, got)
				}
				// Linked, where a row offers it.
				for _, row := range Scan(root, rs).Rows {
					if row.Fix != FixLink {
						continue
					}
					plan, err := PlanLink(root, row.File, rs)
					if err != nil {
						t.Errorf("%s: %s is offered link %s: %v", what, row.Harness, row.File, err)
						continue
					}
					if _, err := Apply(root, plan); err != nil {
						t.Errorf("%s: link apply: %v", what, err)
					}
					if after, _ := Scan(root, rs).Row(row.Harness); after.State != OK {
						t.Errorf("%s: after link %s, %s is %s (%s)", what, row.File, row.Harness, after.State, after.Note)
					}
				}
				if Personal(n) {
					continue
				}
				// The hand-written file alone, adopted: one plan, and
				// nothing is left for sync.
				root = project(t, map[string]string{n: "# mine\n"})
				if _, err := os.Stat(filepath.Join(root, Source)); err == nil {
					continue // a file system that ignores case: n is the source
				}
				plan, err := PlanAdopt(root, n, rs, false)
				if err != nil {
					t.Errorf("%s: adopt: %v", what, err)
					continue
				}
				if _, err := Apply(root, plan); err != nil {
					t.Errorf("%s: adopt apply: %v", what, err)
					continue
				}
				settled(t, what+" adopted", root, rs)
				for _, row := range Scan(root, rs).Rows {
					if row.State != OK && row.State != Unknown {
						t.Errorf("%s adopted: %s is %s (%s)", what, row.Harness, row.State, row.Note)
					}
				}
			}
		}
	}
}

// Every file of AFK's, in every state, under every name, alone and beside
// a hand-written file: sync settles in two runs, leaves no CLI waiting
// for sync, and leaves the hand-written file as it is.
func TestSyncSettlesFromAFKsOwnFiles(t *testing.T) {
	all := builtin(func(string) bool { return true }, "2.1.332")
	var names []string
	for _, n := range Names(all) {
		if n != Source {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, ver := range []string{"", "2.1.332"} {
		for _, set := range []func(string) bool{
			func(string) bool { return true },
			func(h string) bool { return h == "claude" || h == "codex" },
			func(h string) bool { return h != "claude" && h != "gemini" },
		} {
			rs := builtin(set, ver)
			for _, name := range names {
				for what, text := range map[string]string{
					"agy pointer":     pointer(name, agyForm),
					"claude pointer":  pointer(name, claudeForm),
					"stale copy":      copyOf([]byte("# old\n")),
					"note":            noteOf(),
					"old pointer":     oldPointerMark + "\n@AGENTS.md\n",
					"old agy pointer": oldPointerMark + "\n@[AGENTS.md](AGENTS.md)\n",
				} {
					for _, other := range []string{"", "CLAUDE.md", "GEMINI.md", ".github/copilot-instructions.md"} {
						if other == name {
							continue
						}
						files := map[string]string{"AGENTS.md": "# Rules\n", name: text}
						if other != "" {
							files[other] = "# mine\n"
						}
						root := project(t, files)
						if oneFile(root, Source, name) || (other != "" && (oneFile(root, name, other) || oneFile(root, Source, other))) {
							continue // two of the names are one file here
						}
						label := fmt.Sprintf("claude %q, %s as %s beside %q", ver, name, what, other)
						for i := 0; ; i++ {
							plan, err := Plan(root, rs)
							if err != nil {
								t.Errorf("%s: %v", label, err)
								break
							}
							if len(plan) == 0 {
								break
							}
							if i == 2 {
								t.Errorf("%s: sync still plans %+v", label, plan)
								break
							}
							if _, err := Apply(root, plan); err != nil {
								t.Errorf("%s: apply: %v", label, err)
								break
							}
						}
						if other != "" {
							if got := mustRead(t, filepath.Join(root, filepath.FromSlash(other))); got != "# mine\n" {
								t.Errorf("%s: the hand-written file changed: %q", label, got)
							}
						}
						for _, row := range Scan(root, rs).Rows {
							if row.Fix == FixSync || row.State == Stale {
								t.Errorf("%s: %s is %s after sync (%s)", label, row.Harness, row.State, row.Note)
							}
						}
					}
				}
			}
		}
	}
}

// Where two spellings are one file (a file system that ignores case; a
// hard link stands in for it here), a CLI that reads the one reads the
// other. Adopting CLAUDE.MD leaves what the CLI that reads CLAUDE.md
// needs, in the one plan.
func TestTwoSpellingsOfOneFile(t *testing.T) {
	rs := builtin(func(string) bool { return true }, "2.1.200")
	root := project(t, map[string]string{"CLAUDE.MD": "# mine\n"})
	if err := os.Link(filepath.Join(root, "CLAUDE.MD"), filepath.Join(root, "CLAUDE.md")); err != nil {
		if !oneFile(root, "CLAUDE.MD", "CLAUDE.md") {
			t.Skip("no hard links here:", err)
		}
	}
	if got := spellings(root, rs, "CLAUDE.MD"); got[0] != "CLAUDE.MD" || !contains(got, "CLAUDE.md") {
		t.Fatalf("spellings = %v", got)
	}
	plan, err := PlanAdopt(root, "CLAUDE.MD", rs, false)
	if err != nil {
		t.Fatal(err)
	}
	var point *Action
	for i := range plan {
		switch {
		case plan[i].Path == "CLAUDE.MD":
			point = &plan[i]
		case plan[i].Path == "CLAUDE.md":
			t.Errorf("the same file is planned twice: %+v", plan[i])
		}
	}
	if point == nil || !contains(point.For, "claude") || !includes(point.content, claudeForm, "CLAUDE.MD") {
		t.Errorf("CLAUDE.MD doesn't become a pointer for claude: %+v", point)
	}
	// Beside a source, link adds the line claude needs.
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.MD": "# mine\n"})
	if err := os.Link(filepath.Join(root, "CLAUDE.MD"), filepath.Join(root, "CLAUDE.md")); err != nil && !oneFile(root, "CLAUDE.MD", "CLAUDE.md") {
		t.Skip("no hard links here:", err)
	}
	link, err := PlanLink(root, "CLAUDE.MD", rs)
	if err != nil || len(link) != 1 || !contains(link[0].For, "claude") {
		t.Errorf("link = %+v, %v", link, err)
	}
}

// twoSpellings makes one file reachable as both names, as it is on a
// file system that ignores case (macOS, Windows). On Linux a hard link
// stands in: Stat, Lstat, SameFile and a read behave the same for both
// names, which is all the planning code asks of the disk.
func twoSpellings(t *testing.T, root, a, b, text string) {
	t.Helper()
	write(t, filepath.Join(root, a), text)
	if _, err := os.Stat(filepath.Join(root, b)); err == nil {
		return // the real thing
	}
	if err := os.Link(filepath.Join(root, a), filepath.Join(root, b)); err != nil {
		t.Skip(err)
	}
}

// Grok's manifest lists Claude.md, so that spelling is "listed" exactly.
// Where case is ignored the file is also Claude Code's CLAUDE.md, and
// Claude Code gets AGENTS.md only through it.
func TestAdoptByAnotherListedSpelling(t *testing.T) {
	rs := builtin(func(string) bool { return true }, "2.1.332")
	plans := map[string]string{}
	for _, typed := range []string{"CLAUDE.md", "Claude.md"} {
		root := t.TempDir()
		twoSpellings(t, root, "Claude.md", "CLAUDE.md", "# The rules\n")
		if row, _ := Scan(root, rs).Row("claude"); row.State != OK || len(row.Reads) != 1 {
			t.Fatalf("setup: claude %+v", row)
		}
		plan, err := PlanAdopt(root, typed, rs, false)
		if err != nil {
			t.Fatalf("adopt %s: %v", typed, err)
		}
		var says []string
		for _, a := range plan {
			says = append(says, a.Says())
			if a.Kind == "point" {
				plans[typed] = a.content
			}
		}
		t.Logf("afk instructions adopt %s:\n  %s", typed, strings.Join(says, "\n  "))
		// The plan, carried out as it would be where the two names are one
		// file: the file gets the new text under both names.
		for _, a := range plan {
			p := filepath.Join(root, filepath.FromSlash(a.Path))
			if err := os.WriteFile(p, []byte(a.content), 0o644); err != nil { // in place: both names keep one file
				t.Fatal(err)
			}
		}
		if row, _ := Scan(root, rs).Row("claude"); row.State != OK {
			t.Errorf("after adopt %s, claude is %s: %s", typed, row.State, row.Note)
		}
		if more, _ := Plan(root, rs); len(more) != 0 {
			t.Errorf("after adopt %s, sync has work the plan did not show: %s", typed, more[0].Says())
		}
	}
	if plans["CLAUDE.md"] != plans["Claude.md"] {
		t.Errorf("one file, two plans:\nas CLAUDE.md it becomes:\n%s\nas Claude.md it becomes:\n%s", plans["CLAUDE.md"], plans["Claude.md"])
	}
}

func TestLinkByAnotherListedSpelling(t *testing.T) {
	rs := builtin(func(string) bool { return true }, "2.1.332")
	root := t.TempDir()
	write(t, filepath.Join(root, "AGENTS.md"), "# Team rules\n")
	twoSpellings(t, root, "Claude.md", "CLAUDE.md", "# Claude only\n")
	row, _ := Scan(root, rs).Row("claude")
	if row.State != Shadowed || row.Fix != FixLink {
		t.Fatalf("setup: claude %+v", row)
	}
	if _, err := PlanLink(root, "CLAUDE.md", rs); err != nil {
		t.Fatalf("link CLAUDE.md: %v", err)
	}
	if _, err := PlanLink(root, "Claude.md", rs); err != nil {
		t.Errorf("claude is shadowed by this very file (%s), and link Claude.md says: %v", row.Note, err)
	}
}

// A CLI's own file that is a link to one of AFK's files: the fix is for
// the file the link leads to, never for the link, so sync's plan applies
// and the CLI is ok after it. A link AFK can do nothing about (its target
// is someone's own file) gets no fix.
func TestALinkToAFKsFileIsNeverWritten(t *testing.T) {
	rs := readers("2.1.332")
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n", "COPYCAT.md": copyOf([]byte("# Rules\n"))})
	if err := os.Symlink("COPYCAT.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	write(t, filepath.Join(root, "AGENTS.md"), "# Rules\nand a new one\n")
	row, _ := Scan(root, rs).Row("claude")
	if row.State != Stale || row.Fix != FixSync || row.File != "COPYCAT.md" {
		t.Errorf("claude: %s, fix %q for %q (%s)", row.State, row.Fix, row.File, row.Note)
	}
	plan, err := Plan(root, rs)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range plan {
		if a.Path == "CLAUDE.md" {
			t.Errorf("the link is in the plan: %+v", a)
		}
	}
	if done, err := Apply(root, plan); err != nil {
		t.Fatalf("sync's own plan: %v (wrote %d files)", err, len(done))
	}
	if fi, err := os.Lstat(filepath.Join(root, "CLAUDE.md")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link is no longer a link")
	}
	if row, _ := Scan(root, rs).Row("claude"); row.State != OK {
		t.Errorf("after sync claude is %s (%s)", row.State, row.Note)
	}
	if more, _ := Plan(root, rs); len(more) != 0 {
		t.Errorf("sync has more to do: %+v", more)
	}
	// A link that leads out of the project to one of AFK's files: there
	// is nothing in the project to write, and no fix is named.
	out := t.TempDir()
	write(t, filepath.Join(out, "elsewhere.md"), copyOf([]byte("# older\n")))
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n"})
	if err := os.Symlink(filepath.Join(out, "elsewhere.md"), filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	row, _ = Scan(root, rs).Row("claude")
	if row.State != Stale || row.Fix != "" || !strings.Contains(row.Note, "AFK leaves links as they are") {
		t.Errorf("a link out of the project: %s, fix %q (%s)", row.State, row.Fix, row.Note)
	}
	plan, err = Plan(root, rs)
	for _, a := range plan {
		if a.Path == "CLAUDE.md" {
			t.Errorf("the link is in the plan: %+v", a)
		}
	}
	if _, aerr := Apply(root, plan); err != nil || aerr != nil {
		t.Errorf("sync beside that link: %v %v", err, aerr)
	}
}

// The rules are in one CLI's file and another CLI's file is a link to
// it, in another folder. Adopting the file leaves the source's text
// there, not an include line: AFK can't tell which folder the CLI that
// comes through the link would start from. Both CLIs keep their rules,
// and a change to the source reaches them with the next sync.
func TestAdoptOfAFileAnotherNameLinksTo(t *testing.T) {
	rs := builtin(func(string) bool { return true }, "2.1.200")
	root := project(t, map[string]string{".github/copilot-instructions.md": "# The rules\n"})
	if err := os.Symlink(".github/copilot-instructions.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	if got := spellings(root, rs, ".github/copilot-instructions.md"); !contains(got, "CLAUDE.md") {
		t.Fatalf("names %v", got)
	}
	plan, err := PlanAdopt(root, ".github/copilot-instructions.md", rs, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range plan {
		if a.Path == "CLAUDE.md" {
			t.Errorf("the link is in the plan: %+v", a)
		}
		if a.Path == ".github/copilot-instructions.md" && (!contains(a.For, "claude") || !strings.Contains(a.Says(), "AFK's copy of AGENTS.md")) {
			t.Errorf("the file claude reads through the link: %s (for %v)", a.Says(), a.For)
		}
	}
	apply(t, root, plan, nil)
	if got := mustRead(t, filepath.Join(root, "CLAUDE.md")); !strings.Contains(got, "# The rules") {
		t.Errorf("claude reads:\n%s", got)
	}
	if row, _ := Scan(root, rs).Row("claude"); row.State != OK {
		t.Errorf("claude is %s (%s)", row.State, row.Note)
	}
	if more, _ := Plan(root, rs); len(more) != 0 {
		t.Errorf("sync has work the plan did not show: %+v", more)
	}
	write(t, filepath.Join(root, "AGENTS.md"), "# The rules\nand one more\n")
	plan, err = Plan(root, rs)
	apply(t, root, plan, err)
	if got := mustRead(t, filepath.Join(root, "CLAUDE.md")); !strings.Contains(got, "and one more") {
		t.Errorf("after a change to the source claude reads:\n%s", got)
	}
	// Linking is not offered for a CLI that comes through a link from
	// another folder, and is refused when asked for.
	root = project(t, map[string]string{"AGENTS.md": "# Team\n", ".github/copilot-instructions.md": "# Mine\n"})
	if err := os.Symlink(".github/copilot-instructions.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	if row, _ := Scan(root, rs).Row("claude"); row.Fix != "" {
		t.Errorf("a fix is named for a link: %s %s", row.Fix, row.File)
	}
	if plan, err := PlanLink(root, ".github/copilot-instructions.md", rs); err == nil && len(plan) != 0 {
		for _, a := range plan {
			if contains(a.For, "claude") {
				t.Errorf("an include line for claude in a file it reads from another folder: %+v", a)
			}
		}
	}
}

// Every form AFK counts as an include is kept out of the source. A line
// that is only the include is left out. One that includes the source in
// the middle of a sentence is the person's to change: adopt says which
// line and writes nothing.
func TestAdoptNeverLeavesTheSourceIncludingItself(t *testing.T) {
	rs := readers("2.1.332")
	root := project(t, map[string]string{"AGENTS.md": "# Team\n", "CLAUDE.md": "@./AGENTS.md\n\n# Claude only\n"})
	if row, _ := Scan(root, rs).Row("claude"); row.State != OK {
		t.Fatal("setup: @./AGENTS.md isn't counted as an include")
	}
	plan, err := PlanAdopt(root, "CLAUDE.md", rs, true)
	apply(t, root, plan, err)
	if got := mustRead(t, filepath.Join(root, "AGENTS.md")); got != "# Claude only\n" {
		t.Errorf("AGENTS.md:\n%q", got)
	}
	root = project(t, map[string]string{"AGENTS.md": "# Team\n", "CLAUDE.md": "See @AGENTS.md for the rest.\n\n# Claude only\n"})
	if row, _ := Scan(root, rs).Row("claude"); row.State != OK {
		t.Fatal("setup: an include in a sentence isn't counted as one")
	}
	if plan, err := PlanAdopt(root, "CLAUDE.md", rs, true); err == nil || !strings.Contains(err.Error(), `"See @AGENTS.md for the rest."`) {
		t.Errorf("planned %+v, %v", plan, err)
	}
	// Inside a comment or a code fence it is not an include, and stays.
	root = project(t, map[string]string{"CLAUDE.md": "# Claude\n<!-- see @AGENTS.md -->\n```\n@AGENTS.md\n```\n"})
	plan, err = PlanAdopt(root, "CLAUDE.md", rs, false)
	apply(t, root, plan, err)
	if got := mustRead(t, filepath.Join(root, "AGENTS.md")); got != "# Claude\n<!-- see @AGENTS.md -->\n```\n@AGENTS.md\n```\n" {
		t.Errorf("AGENTS.md:\n%q", got)
	}
}

// With the built-in manifests. The rules were adopted from
// .github/copilot-instructions.md while CLAUDE.md was a link to it, so
// that file is now AFK's copy of AGENTS.md. Someone then makes that file
// the real one again: AGENTS.md (and the CLAUDE.md link) are removed and
// AGENTS.md is linked to it. The file AGENTS.md leads to is now the
// source, and it still carries AFK's first line. It is the source all
// the same: sync, which never asks, must not take it for one of AFK's
// stale copies and write a note in its place.
func TestSyncNeverWritesTheFileAGENTSmdLeadsTo(t *testing.T) {
	rs := builtin(func(string) bool { return true }, "2.1.332")
	root := project(t, map[string]string{".github/copilot-instructions.md": "# The rules\nnever force-push\n"})
	if err := os.Symlink(".github/copilot-instructions.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	plan, err := PlanAdopt(root, ".github/copilot-instructions.md", rs, false)
	apply(t, root, plan, err)
	if got := mustRead(t, filepath.Join(root, ".github/copilot-instructions.md")); !strings.HasPrefix(got, markPrefix+whatCopy) {
		t.Fatalf("setup: the adopted file isn't AFK's copy:\n%s", got)
	}
	for _, n := range []string{"AGENTS.md", "CLAUDE.md"} {
		if err := os.Remove(filepath.Join(root, n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(".github/copilot-instructions.md", filepath.Join(root, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	if src, _ := readSource(root); !strings.Contains(string(src), "never force-push") {
		t.Fatalf("setup: the source doesn't hold the rules:\n%s", src)
	}
	plan, err = Plan(root, rs)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range plan {
		if isSource(root, a.Path) {
			t.Errorf("sync plans to write the source itself (%s is the file AGENTS.md leads to): %s", a.Path, a.Says())
		}
	}
	if _, err := Apply(root, plan); err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, filepath.Join(root, "AGENTS.md")); !strings.Contains(got, "never force-push") {
		t.Errorf("after sync the rules are gone. AGENTS.md reads:\n%s", got)
	}
}

// The same with the CLAUDE.md link left in place: sync changes nothing
// in the source, however often it runs, and is done.
func TestSyncLeavesALinkedSourceAloneOnEveryRun(t *testing.T) {
	rs := builtin(func(string) bool { return true }, "2.1.332")
	root := project(t, map[string]string{".github/copilot-instructions.md": "# The rules\nnever force-push\n"})
	if err := os.Symlink(".github/copilot-instructions.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	plan, err := PlanAdopt(root, ".github/copilot-instructions.md", rs, false)
	apply(t, root, plan, err)
	if err := os.Remove(filepath.Join(root, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".github/copilot-instructions.md", filepath.Join(root, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	before := mustRead(t, filepath.Join(root, "AGENTS.md"))
	for i := 0; i < 2; i++ {
		plan, err := Plan(root, rs)
		apply(t, root, plan, err)
	}
	if after := mustRead(t, filepath.Join(root, "AGENTS.md")); after != before {
		t.Errorf("sync changed what AGENTS.md says:\n--- before\n%s--- after two syncs\n%s", before, after)
	}
	if more, _ := Plan(root, rs); len(more) != 0 {
		t.Errorf("sync is never done: %s", more[0].Says())
	}
}

// adopt of a file in a folder: a line "@AGENTS.md" there is not an include
// of the root's AGENTS.md (from .claude/ it names .claude/AGENTS.md). The
// text moves to the root, where that very line would include the file it
// is in, so adopt stops and shows the line, with and without --replace.
func TestAdoptFromAFolderNeverLeavesTheSourceIncludingItself(t *testing.T) {
	rs := readers("2.1.332")
	for _, files := range []map[string]string{
		{".claude/CLAUDE.md": "@AGENTS.md\n\n# Claude rules\nnever force-push\n"},
		{"AGENTS.md": "# Team\n", ".claude/CLAUDE.md": "@AGENTS.md\n\n# Claude rules\n"},
		{".claude/CLAUDE.md": "# Claude rules\nsee @./AGENTS.md too\n"},
	} {
		root := project(t, files)
		plan, err := PlanAdopt(root, ".claude/CLAUDE.md", rs, true)
		if err == nil || !strings.Contains(err.Error(), "would include AGENTS.md itself") || !strings.Contains(err.Error(), "AGENTS.md") {
			t.Errorf("%v: planned %+v, %v", files, plan, err)
		}
		if got := mustRead(t, filepath.Join(root, ".claude/CLAUDE.md")); got != files[".claude/CLAUDE.md"] {
			t.Errorf("the file changed: %q", got)
		}
	}
	// The include of the source as the folder names it is the one link
	// adds: it is left out, and the rest becomes the source.
	root := project(t, map[string]string{".claude/CLAUDE.md": "@../AGENTS.md\n\n# Claude rules\n"})
	plan, err := PlanAdopt(root, ".claude/CLAUDE.md", rs, false)
	apply(t, root, plan, err)
	if got := mustRead(t, filepath.Join(root, "AGENTS.md")); got != "# Claude rules\n" {
		t.Errorf("AGENTS.md: %q", got)
	}
}

// A line is the include and nothing else only as it was written. With a
// comment beside it, or one that it closes, taking the line out would
// take the person's words with it or leave a comment open over the whole
// new source: adopt stops and shows the line.
func TestAdoptKeepsWhatSharesALineWithAnInclude(t *testing.T) {
	rs := readers("2.1.332")
	for _, text := range []string{
		"@AGENTS.md <!-- keep: legal asked for this wording, see ticket 4411 -->\n\n# Claude only\n",
		"<!-- maintainers: keep this short\n--> @AGENTS.md\n# Claude only\nnever force-push\n",
	} {
		root := project(t, map[string]string{"AGENTS.md": "# Team\n", "CLAUDE.md": text})
		if row, _ := Scan(root, rs).Row("claude"); row.State != OK {
			t.Fatalf("setup: the line isn't counted as an include: %+v", row)
		}
		plan, err := PlanAdopt(root, "CLAUDE.md", rs, true)
		if err == nil || !strings.Contains(err.Error(), "@AGENTS.md") {
			t.Errorf("%q: planned %+v, %v", text, plan, err)
		}
		if got := mustRead(t, filepath.Join(root, "AGENTS.md")); got != "# Team\n" {
			t.Errorf("AGENTS.md changed: %q", got)
		}
	}
	// A comment that opens and closes on lines of its own doesn't stand in
	// the way: the include line between them is just the include.
	root := project(t, map[string]string{"AGENTS.md": "# Team\n", "CLAUDE.md": "<!--\nnote\n-->\n@AGENTS.md\n# Claude only\n"})
	plan, err := PlanAdopt(root, "CLAUDE.md", rs, true)
	apply(t, root, plan, err)
	if got := mustRead(t, filepath.Join(root, "AGENTS.md")); got != "<!--\nnote\n-->\n# Claude only\n" {
		t.Errorf("AGENTS.md: %q", got)
	}
}

// .claude is a link to a folder of this project at another depth. A
// pointer written through it with the path from .claude/ (../AGENTS.md)
// would, from the folder the file is really in, name a file that isn't
// the source. AFK writes a copy there, as it does for a linked file.
func TestAFileInALinkedFolderGetsACopy(t *testing.T) {
	rs := builtin(func(string) bool { return true }, "2.1.200")
	root := project(t, map[string]string{"config/agents/claude/CLAUDE.md": "# The rules\n"})
	if err := os.Symlink("config/agents/claude", filepath.Join(root, ".claude")); err != nil {
		t.Skip(err)
	}
	plan, err := PlanAdopt(root, ".claude/CLAUDE.md", rs, false)
	apply(t, root, plan, err)
	real := filepath.Join(root, "config", "agents", "claude", "CLAUDE.md")
	got := mustRead(t, real)
	if !strings.HasPrefix(got, markPrefix+whatCopy) || !strings.Contains(got, "# The rules") {
		t.Errorf("config/agents/claude/CLAUDE.md is not AFK's copy:\n%s", got)
	}
	if row, _ := Scan(root, rs).Row("claude"); row.State != OK {
		t.Errorf("claude after adopt: %+v", row)
	}
	// A pointer: the path in it must lead to the source from the folder the
	// file is in, too.
	for _, l := range strings.Split(got, "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(l), "@"); ok {
			if _, err := os.Stat(filepath.Join(filepath.Dir(real), filepath.FromSlash(p))); err != nil {
				t.Errorf("the pointer AFK left at config/agents/claude/CLAUDE.md says %q, which from that folder is no file: %v", l, err)
			}
		}
	}
}

// AFK itself names this adopt (no AGENTS.md; the rules are in
// .claude/CLAUDE.md and CLAUDE.md is a link to it, for the CLIs that read
// the root). Claude Code reads the file under both names. A pointer
// "@../AGENTS.md" is right from .claude/ and, from the root where the
// link is, names the AGENTS.md of the folder above the project, so the
// file gets a copy.
func TestAFileOneCLIReadsFromTwoFoldersGetsACopy(t *testing.T) {
	rs := builtin(func(string) bool { return true }, "2.1.332")
	root := project(t, map[string]string{".claude/CLAUDE.md": "# The rules\n"})
	if err := os.Symlink(".claude/CLAUDE.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	named := false
	for _, r := range Scan(root, rs).Rows {
		named = named || (r.Fix == FixAdopt && r.File == ".claude/CLAUDE.md")
	}
	if !named {
		t.Fatal("setup: no row names adopt .claude/CLAUDE.md")
	}
	plan, err := PlanAdopt(root, ".claude/CLAUDE.md", rs, false)
	apply(t, root, plan, err)
	got := mustRead(t, filepath.Join(root, "CLAUDE.md")) // what claude reads at the root
	if !strings.HasPrefix(got, markPrefix+whatCopy) || !strings.Contains(got, "# The rules") {
		t.Errorf("claude reads CLAUDE.md at the root, and it is not AFK's copy:\n%s", got)
	}
}

// link on a file a CLI reaches only by a link from another folder is
// refused, and for that reason: claude can include a file, so "no CLI
// can include one" would be wrong.
func TestLinkSaysWhyItAddsNoLineForALinkFromAnotherFolder(t *testing.T) {
	rs := builtin(func(string) bool { return true }, "2.1.332")
	root := project(t, map[string]string{"AGENTS.md": "# Team\n", ".github/copilot-instructions.md": "# Mine\n"})
	if err := os.Symlink(".github/copilot-instructions.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	_, err := PlanLink(root, ".github/copilot-instructions.md", rs)
	if err == nil || !strings.Contains(err.Error(), "through a link from another folder") || strings.Contains(err.Error(), "can include another file") {
		t.Errorf("link: %v", err)
	}
}

// The fix a row names is one that runs. With an AGENTS.md that is a link
// to nothing the project has no source, and adopt would be refused
// because AGENTS.md is a link: no row names it, and the note says why.
func TestNoRowNamesAnAdoptThatIsRefused(t *testing.T) {
	rs := builtin(func(string) bool { return true }, "2.1.332")
	root := project(t, map[string]string{"CLAUDE.md": "# The rules\n"})
	if err := os.Symlink("nowhere.md", filepath.Join(root, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	said := false
	for _, r := range Scan(root, rs).Rows {
		if r.Fix == FixAdopt {
			t.Errorf("%s's row names adopt %s, which is refused", r.Harness, r.File)
		}
		said = said || strings.Contains(r.Note, "AGENTS.md is there and can't be read as instructions")
	}
	if !said || CanAdopt(root) {
		t.Errorf("no row says why: %+v", Scan(root, rs).Rows)
	}
	if _, err := PlanAdopt(root, "CLAUDE.md", rs, false); err == nil {
		t.Error("setup: adopt is planned")
	}
	// A source that is a link to a file is read, and adopt still leaves
	// the link: a CLI that can't include a file is offered nothing.
	root = project(t, map[string]string{"docs/rules.md": "# Team\n", "X.md": "# x only\n"})
	if err := os.Symlink("docs/rules.md", filepath.Join(root, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	plain := []Reader{{Harness: "x", Installed: true, Writes: "X.md", Groups: [][]string{{"X.md"}}}}
	row, _ := Scan(root, plain).Row("x")
	if row.State != Shadowed || row.Fix != "" || !strings.Contains(row.Note, "AGENTS.md is a link") {
		t.Errorf("x: %+v", row)
	}
}

// A plan's follow-up is worked out on the files as the plan leaves them,
// and a link to a file the plan changes reads as the changed file.
func TestAPlannedFileIsReadThroughALinkToIt(t *testing.T) {
	root := project(t, map[string]string{"docs/claude.md": "old\n"})
	if err := os.Symlink("docs/claude.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	tr := tree{root: root, over: map[string]string{"docs/claude.md": "new\n"}}
	if got, ok := tr.read("CLAUDE.md"); !ok || got != "new\n" {
		t.Errorf("through the link: %q %v", got, ok)
	}
	if got, ok := (tree{root: root}).read("CLAUDE.md"); !ok || got != "old\n" {
		t.Errorf("with no plan: %q %v", got, ok)
	}
}

// What AFK writes to change the file a name is read as: never a link,
// never the source under another name, never a personal file.
func TestWritable(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# Team\n", "docs/copy.md": "x\n", "CLAUDE.local.md": "mine\n", "PLAIN.md": "p\n"})
	for name, target := range map[string]string{"TOCOPY.md": "docs/copy.md", "TOSOURCE.md": "AGENTS.md", "TOMINE.md": "CLAUDE.local.md", "TONOTHING.md": "nowhere.md", "OUT.md": filepath.Join(filepath.Dir(root), "outside.md")} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Skip(err)
		}
	}
	if err := os.Link(filepath.Join(root, "AGENTS.md"), filepath.Join(root, "HARD.md")); err != nil {
		t.Skip(err)
	}
	tr := tree{root: root}
	for name, want := range map[string]string{"PLAIN.md": "PLAIN.md", "NEW.md": "NEW.md", "TOCOPY.md": "docs/copy.md", "TOSOURCE.md": "", "TOMINE.md": "", "TONOTHING.md": "", "OUT.md": "", "HARD.md": ""} {
		if got := tr.writable(name); got != want {
			t.Errorf("writable(%s) = %q, want %q", name, got, want)
		}
	}
}

// AFK's pointer, moved into another folder and linked back under its
// name: its line names the source from the name's folder and another file
// from the folder it is really in. AFK doesn't call that ok; sync turns
// the file into a copy, which is right from both.
func TestAPointerMovedToAnotherFolderIsNotCalledOK(t *testing.T) {
	rs := builtin(func(n string) bool { return n == "gemini" }, "2.1.332")
	root := project(t, map[string]string{"AGENTS.md": "# Team\n"})
	plan, err := Plan(root, rs)
	apply(t, root, plan, err)
	if row, _ := Scan(root, rs).Row("gemini"); row.State != OK || row.Via != "GEMINI.md" {
		t.Fatalf("setup: %+v", row)
	}
	if err := os.MkdirAll(filepath.Join(root, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "GEMINI.md"), filepath.Join(root, "notes", "gemini.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("notes/gemini.md", filepath.Join(root, "GEMINI.md")); err != nil {
		t.Skip(err)
	}
	row, _ := Scan(root, rs).Row("gemini")
	if row.State != Stale || row.Fix != FixSync || row.File != "notes/gemini.md" || !strings.Contains(row.Note, "in another folder") {
		t.Fatalf("moved and linked: %+v", row)
	}
	plan, err = Plan(root, rs)
	apply(t, root, plan, err)
	if got := mustRead(t, filepath.Join(root, "notes", "gemini.md")); !strings.HasPrefix(got, markPrefix+whatCopy) {
		t.Errorf("notes/gemini.md:\n%s", got)
	}
	if fi, err := os.Lstat(filepath.Join(root, "GEMINI.md")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
	if row, _ := Scan(root, rs).Row("gemini"); row.State != OK {
		t.Errorf("after sync: %+v", row)
	}
	// A file someone wrote, read through such a link: the note says what
	// AFK can't tell, and no fix is named for a link.
	root = project(t, map[string]string{"AGENTS.md": "# Team\n", "notes/gemini.md": "@AGENTS.md\n# mine\n"})
	if err := os.Symlink("notes/gemini.md", filepath.Join(root, "GEMINI.md")); err != nil {
		t.Skip(err)
	}
	row, _ = Scan(root, rs).Row("gemini")
	if row.State != Shadowed || row.Fix != "" || !strings.Contains(row.Note, "can't tell which of the two") {
		t.Errorf("hand-written through a link: %+v", row)
	}
}
