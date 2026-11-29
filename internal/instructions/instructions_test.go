package instructions

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The readers the tests use, as the built-in manifests have them.
func readers(claudeVersion string) []Reader {
	return []Reader{
		{Harness: "claude", Installed: true, Version: claudeVersion, Pick: "first", Include: "@{path}", Writes: "CLAUDE.md",
			Groups: [][]string{{"CLAUDE.md", ".claude/CLAUDE.md", "CLAUDE.local.md"}, {"AGENTS.md", ".claude/AGENTS.md"}},
			Since:  map[string]string{"AGENTS.md": "2.1.277", ".claude/AGENTS.md": "2.1.277"}},
		{Harness: "codex", Installed: true, Pick: "first", Groups: [][]string{{"AGENTS.override.md"}, {"AGENTS.md"}}},
		{Harness: "opencode", Installed: true, Pick: "first", Groups: [][]string{{"AGENTS.md"}, {"CLAUDE.md"}}},
		{Harness: "agy", Installed: true, Include: "@[{name}]({path})", Groups: [][]string{{"AGENTS.md", "GEMINI.md"}}},
		{Harness: "gemini", Installed: true, Include: "@{path}", Writes: "GEMINI.md", Groups: [][]string{{"GEMINI.md"}}},
		{Harness: "copycat", Installed: true, Writes: "COPYCAT.md", Groups: [][]string{{"COPYCAT.md"}}},
		{Harness: "kiro", Installed: true},
		{Harness: "qwen", Groups: [][]string{{"QWEN.md", "AGENTS.md"}}}, // not installed
	}
}

func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func states(st Status) map[string]string {
	out := map[string]string{}
	for _, r := range st.Rows {
		out[r.Harness] = r.State
		if r.Fix != "" {
			out[r.Harness] += " " + r.Fix + " " + r.File
		}
	}
	return out
}

func wantStates(t *testing.T, st Status, want map[string]string) {
	t.Helper()
	got := states(st)
	for h, w := range want {
		if got[h] != w {
			row, _ := st.Row(h)
			t.Errorf("%s: %q, want %q (%s)", h, got[h], w, row.Note)
		}
	}
	if _, ok := got["qwen"]; ok {
		t.Error("a CLI that isn't installed has a row")
	}
}

func TestAProjectWithOnlyAgentsMD(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n"})
	st := Scan(root, readers("2.1.332"))
	if st.Source != Source {
		t.Fatalf("source %q", st.Source)
	}
	wantStates(t, st, map[string]string{
		"claude": OK, "codex": OK, "opencode": OK, "agy": OK,
		"gemini": Missing + " sync GEMINI.md", "copycat": Missing + " sync COPYCAT.md", "kiro": Unknown,
	})
	// An older Claude Code doesn't read AGENTS.md yet.
	old := Scan(root, readers("2.1.200"))
	wantStates(t, old, map[string]string{"claude": Missing + " sync CLAUDE.md"})
	if row, _ := old.Row("claude"); !strings.Contains(row.Note, "before version 2.1.277 (this is 2.1.200)") {
		t.Errorf("note %q", row.Note)
	}
	// One AFK couldn't ask is taken not to read it: an install before
	// 2.1.277 would start with nothing, and the pointer costs a newer one
	// nothing.
	unknown := Scan(root, readers(""))
	wantStates(t, unknown, map[string]string{"claude": Missing + " sync CLAUDE.md"})
	if row, _ := unknown.Row("claude"); !strings.Contains(row.Note, "AFK couldn't tell which version this is") {
		t.Errorf("note %q", row.Note)
	}
}

func TestAHandWrittenClaudeMDShadowsTheSource(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": "# Claude only\n"})
	st := Scan(root, readers("2.1.332"))
	wantStates(t, st, map[string]string{"claude": Shadowed + " link CLAUDE.md", "codex": OK, "opencode": OK})
	row, _ := st.Row("claude")
	if !row.Starts() || !strings.Contains(row.Note, "reads CLAUDE.md, which doesn't include AGENTS.md") {
		t.Errorf("row %+v", row)
	}
	// One that includes it is fine, wherever the line is.
	for _, text := range []string{"@AGENTS.md\n", "# Claude\n\nSee @./AGENTS.md for the rules.\n", "- @AGENTS.md\n"} {
		root := project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": text})
		wantStates(t, Scan(root, readers("2.1.332")), map[string]string{"claude": OK})
	}
	// A mention that isn't an include is not one.
	for _, text := range []string{"mail me@AGENTS.md\n", "see @AGENTS.mdx\n", "AGENTS.md has the rules\n"} {
		root := project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": text})
		wantStates(t, Scan(root, readers("2.1.332")), map[string]string{"claude": Shadowed + " link CLAUDE.md"})
	}
}

func TestPersonalAndOverrideFiles(t *testing.T) {
	// Only a CLAUDE.local.md: Claude Code stops reading AGENTS.md, and
	// AFK's pointer brings it back without touching the personal file.
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.local.md": "mine\n"})
	wantStates(t, Scan(root, readers("2.1.332")), map[string]string{"claude": Missing + " sync CLAUDE.md"})
	plan, err := Plan(root, readers("2.1.332"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(root, plan); err != nil {
		t.Fatal(err)
	}
	wantStates(t, Scan(root, readers("2.1.332")), map[string]string{"claude": OK})
	if b, _ := os.ReadFile(filepath.Join(root, "CLAUDE.local.md")); string(b) != "mine\n" {
		t.Errorf("the personal file changed: %q", b)
	}
	// An override is said, and nothing is offered for it.
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", "AGENTS.override.md": "mine\n"})
	st := Scan(root, readers("2.1.332"))
	wantStates(t, st, map[string]string{"codex": Shadowed})
}

func TestASymlinkToTheSourceCarriesIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n"})
	if err := os.Symlink("AGENTS.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	st := Scan(root, readers("2.1.332"))
	wantStates(t, st, map[string]string{"claude": OK})
	if len(st.Files) != 2 || st.Files[0].Path != "AGENTS.md" || st.Files[1].Path != "CLAUDE.md" {
		t.Errorf("files %+v", st.Files)
	}
}

func TestAProjectWithoutASource(t *testing.T) {
	// Nothing at all: nothing to say.
	st := Scan(project(t, nil), readers("2.1.332"))
	wantStates(t, st, map[string]string{"claude": None, "codex": None, "kiro": Unknown})
	for _, r := range st.Rows {
		if r.Starts() {
			t.Errorf("%s is warned about in a project with no instructions", r.Harness)
		}
	}
	// Only a CLAUDE.md: the CLIs that don't read it start without it.
	root := project(t, map[string]string{"CLAUDE.md": "# Rules\n"})
	st = Scan(root, readers("2.1.332"))
	if st.Source != "" {
		t.Errorf("source %q", st.Source)
	}
	wantStates(t, st, map[string]string{"claude": OK, "opencode": OK, "codex": Missing + " adopt CLAUDE.md", "agy": Missing + " adopt CLAUDE.md"})
	if plan, err := Plan(root, readers("2.1.332")); err != nil || len(plan) != 0 {
		t.Errorf("sync without a source plans %v %v", plan, err)
	}
}

func TestSyncWritesOnlyWhatIsMissingAndNeverOverwrites(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": "# Claude only\n"})
	rs := readers("2.1.332")
	plan, err := Plan(root, rs)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, a := range plan {
		paths = append(paths, a.Kind+" "+a.Path)
	}
	if got := strings.Join(paths, ", "); got != "write GEMINI.md, write COPYCAT.md" {
		t.Fatalf("plan: %s", got)
	}
	done, err := Apply(root, plan)
	if err != nil || len(done) != 2 {
		t.Fatalf("%v %v", done, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "CLAUDE.md")); string(b) != "# Claude only\n" {
		t.Errorf("a hand-written file changed: %q", b)
	}
	gem, _ := os.ReadFile(filepath.Join(root, "GEMINI.md"))
	if !strings.HasPrefix(string(gem), "<!-- afk:instructions pointer to AGENTS.md sha256:") || !strings.Contains(string(gem), ". AFK wrote this file") || !strings.HasSuffix(string(gem), "-->\n@AGENTS.md\n") {
		t.Errorf("pointer:\n%s", gem)
	}
	cp, _ := os.ReadFile(filepath.Join(root, "COPYCAT.md"))
	if !strings.HasPrefix(string(cp), "<!-- afk:instructions copy of AGENTS.md sha256:") || !strings.HasSuffix(string(cp), "-->\n# Rules\n") {
		t.Errorf("copy:\n%s", cp)
	}
	st := Scan(root, rs)
	wantStates(t, st, map[string]string{"gemini": OK, "copycat": OK, "agy": OK})
	if row, _ := st.Row("copycat"); row.Via != "COPYCAT.md" || !strings.Contains(row.Note, "AFK's copy") {
		t.Errorf("row %+v", row)
	}
	if !WrittenByAFK(root, "GEMINI.md") || WrittenByAFK(root, "CLAUDE.md") {
		t.Error("who wrote which file is wrong")
	}
	// Nothing more to do.
	if plan, _ := Plan(root, rs); len(plan) != 0 {
		t.Errorf("a second sync plans %v", plan)
	}

	// The source moves on: the copy is stale, the pointer is not.
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("# Rules\n\nNew rule.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantStates(t, Scan(root, rs), map[string]string{"gemini": OK, "copycat": Stale + " sync COPYCAT.md"})
	plan, _ = Plan(root, rs)
	if len(plan) != 1 || plan[0].Kind != "refresh" || plan[0].Path != "COPYCAT.md" {
		t.Fatalf("plan %+v", plan)
	}
	if _, err := Apply(root, plan); err != nil {
		t.Fatal(err)
	}
	wantStates(t, Scan(root, rs), map[string]string{"copycat": OK})

	// Someone edits AFK's copy: it is theirs now, and sync leaves it.
	if err := os.WriteFile(filepath.Join(root, "COPYCAT.md"), append(cp, []byte("my own line\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	st = Scan(root, rs)
	wantStates(t, st, map[string]string{"copycat": Shadowed + " adopt COPYCAT.md"})
	if plan, _ := Plan(root, rs); len(plan) != 0 {
		t.Errorf("sync would overwrite an edited file: %+v", plan)
	}
}

func TestApplyLeavesAFileThatAppeared(t *testing.T) {
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n"})
	rs := readers("2.1.332")
	plan, _ := Plan(root, rs)
	if err := os.WriteFile(filepath.Join(root, "GEMINI.md"), []byte("written meanwhile\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(root, plan); err == nil {
		t.Fatal("a file written since the plan was overwritten")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "GEMINI.md")); string(b) != "written meanwhile\n" {
		t.Errorf("%q", b)
	}
}

func TestAdopt(t *testing.T) {
	rs := readers("2.1.332")
	// No source yet: the file becomes it, and a pointer takes its place.
	root := project(t, map[string]string{"CLAUDE.md": "# Rules\n"})
	plan, err := PlanAdopt(root, "CLAUDE.md", rs, false)
	// And with a source in place, the CLIs that read another name get
	// their file in the same plan.
	if err != nil || len(plan) != 4 || plan[0].Kind != "source" || plan[1].Kind != "point" || plan[2].Kind != "write" || plan[2].Path != "GEMINI.md" || plan[3].Path != "COPYCAT.md" {
		t.Fatalf("%+v %v", plan, err)
	}
	if _, err := Apply(root, plan); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "AGENTS.md")); string(b) != "# Rules\n" {
		t.Errorf("source %q", b)
	}
	wantStates(t, Scan(root, rs), map[string]string{"claude": OK, "codex": OK, "agy": OK, "opencode": OK})

	// A source that says something else is kept unless asked.
	root = project(t, map[string]string{"AGENTS.md": "# Old\n", "CLAUDE.md": "# New\n"})
	if _, err := PlanAdopt(root, "CLAUDE.md", rs, false); !errors.Is(err, ErrDiffers) {
		t.Fatalf("want ErrDiffers, got %v", err)
	}
	plan, err = PlanAdopt(root, "CLAUDE.md", rs, true)
	if err != nil || len(plan) != 4 || plan[0].Kind != "source" || plan[0].was == "" {
		t.Fatalf("%+v %v", plan, err)
	}
	if _, err := Apply(root, plan); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "AGENTS.md")); string(b) != "# New\n" {
		t.Errorf("source %q", b)
	}
	// The same text: the source stays, and the plan holds it to that.
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": "# Rules\n\n"})
	plan, err = PlanAdopt(root, "CLAUDE.md", rs, false)
	if err != nil || len(plan) != 4 || plan[0].Kind != "keep" || plan[0].Path != Source || plan[1].Kind != "point" {
		t.Fatalf("%+v %v", plan, err)
	}
	done, err := Apply(root, plan)
	if err != nil || len(done) != 3 || mustRead(t, filepath.Join(root, "AGENTS.md")) != "# Rules\n" {
		t.Fatalf("%+v %v", done, err)
	}
	// What can't be adopted.
	root = project(t, map[string]string{"AGENTS.md": "# Rules\n", "README.md": "hi\n", "GEMINI.md": pointer("GEMINI.md", "@{path}")})
	for _, f := range []string{"AGENTS.md", "README.md", "../outside.md", "NOPE.md", "GEMINI.md"} {
		if plan, err := PlanAdopt(root, f, rs, true); err == nil {
			t.Errorf("adopt %s planned %+v", f, plan)
		}
	}
}

func TestLink(t *testing.T) {
	rs := readers("2.1.332")
	root := project(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": "# Claude only\n", "GEMINI.md": "# Gemini\n"})
	plan, err := PlanLink(root, "CLAUDE.md", rs)
	if err != nil || len(plan) != 1 || plan[0].Kind != "link" {
		t.Fatalf("%+v %v", plan, err)
	}
	if _, err := Apply(root, plan); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "CLAUDE.md")); string(b) != "@AGENTS.md\n\n# Claude only\n" {
		t.Errorf("linked file %q", b)
	}
	wantStates(t, Scan(root, rs), map[string]string{"claude": OK})
	// Linking again changes nothing.
	if plan, err := PlanLink(root, "CLAUDE.md", rs); err != nil || len(plan) != 0 {
		t.Errorf("%+v %v", plan, err)
	}
	// GEMINI.md is read by two CLIs. Antigravity reads AGENTS.md itself,
	// so only Gemini CLI needs the line, in its own form.
	plan, err = PlanLink(root, "GEMINI.md", rs)
	if err != nil || len(plan) != 1 || plan[0].content != "@AGENTS.md\n\n# Gemini\n" || strings.Join(plan[0].For, ",") != "gemini" {
		t.Fatalf("%+v %v", plan, err)
	}
	// What can't be linked.
	for _, f := range []string{"AGENTS.md", "README.md", "COPYCAT.md"} {
		if plan, err := PlanLink(root, f, rs); err == nil {
			t.Errorf("link %s planned %+v", f, plan)
		}
	}
	if _, err := PlanLink(project(t, map[string]string{"CLAUDE.md": "x\n"}), "CLAUDE.md", rs); err == nil {
		t.Error("linked to a source that isn't there")
	}
}

func TestVersionLess(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"2.1.200", "2.1.277", true}, {"2.1.277", "2.1.277", false}, {"2.2", "2.1.277", false}, {"2.1", "2.1.1", true}, {"v1.9.0", "1.10.0", true},
		// A suffix doesn't make a version older than a lower number, and
		// a pre-release comes before its release.
		{"2.1.300-beta.1", "2.1.277", false}, {"2.1.300-nightly", "2.1.277", false}, {"2.2.0-beta.1", "2.1.277", false},
		{"2.1.277-rc.1", "2.1.277", true}, {"2.1.277", "2.1.277-rc.1", false}, {"2.1.277+build5", "2.1.277", false}} {
		if got := versionLess(c.a, c.b); got != c.want {
			t.Errorf("versionLess(%s, %s) = %v", c.a, c.b, got)
		}
	}
}
