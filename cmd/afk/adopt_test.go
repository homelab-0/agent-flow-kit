package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/skills"
)

// testAdopt is a machine where Claude Code and Codex already have an MCP
// server, skills and a global instruction file.
func testAdopt(t *testing.T) (adoptDeps, string) {
	t.Helper()
	m, home := testMCP(t, "")
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, ".claude.json"), `{"mcpServers":{"github":{"type":"http","url":"https://api.example/mcp"}}}`)
	claudeSkills, codexSkills := filepath.Join(home, ".claude", "skills"), filepath.Join(home, ".codex", "skills")
	write(filepath.Join(claudeSkills, "review", "SKILL.md"), "---\nname: review\n---\nsame\n")
	write(filepath.Join(codexSkills, "review", "SKILL.md"), "---\nname: review\n---\nsame\n")
	write(filepath.Join(claudeSkills, "deploy", "SKILL.md"), "claude's\n")
	write(filepath.Join(codexSkills, "deploy", "SKILL.md"), "codex's\n")
	f, tg := testFilesDeps(t)
	write(tg.Files.Instructions, "be terse\n")
	sk := skillsDeps{
		env:     skills.Env{Central: filepath.Join(home, ".config", "afk", "skills"), State: filepath.Join(home, "state", "skills.json")},
		targets: []skills.Target{{Harness: "claude", Dir: claudeSkills}, {Harness: "codex", Dir: codexSkills}},
	}
	return adoptDeps{mcp: m, skills: sk, files: f, in: strings.NewReader("")}, home
}

func adoptRun(d adoptDeps, args ...string) (string, string, int) {
	var out, errb strings.Builder
	code := runAdopt(d, args, &out, &errb)
	return out.String(), errb.String(), code
}

func TestAdoptDryRunListsAndChangesNothing(t *testing.T) {
	d, home := testAdopt(t)
	out, errs, code := adoptRun(d, "--dry-run")
	if code != 0 {
		t.Fatal(code, errs)
	}
	for _, want := range []string{"MCP servers to add to AFK's list (1)", "github", "Skills to copy into AFK's central skills (2)", "deploy", "the copies differ: pick one", "review", "Files to note as they are (1)", "dry run"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if b, _ := os.ReadFile(d.mcp.env.Config); strings.Contains(string(b), "github") {
		t.Error("dry run wrote mcp.toml")
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "afk", "skills", "review")); err == nil {
		t.Error("dry run copied a skill")
	}
}

func TestAdoptNeedsAYesWithoutATerminal(t *testing.T) {
	d, _ := testAdopt(t)
	if _, errs, code := adoptRun(d); code != 2 || !strings.Contains(errs, "-y") {
		t.Errorf("%d %q", code, errs)
	}
}

func TestAdoptTakesEverythingItCan(t *testing.T) {
	d, home := testAdopt(t)
	out, errs, code := adoptRun(d, "-y")
	if code != 0 {
		t.Fatal(code, errs, out)
	}
	if b, _ := os.ReadFile(d.mcp.env.Config); !strings.Contains(string(b), "github") {
		t.Errorf("mcp.toml: %s", b)
	}
	central := filepath.Join(home, ".config", "afk", "skills")
	if b, err := os.ReadFile(filepath.Join(central, "review", "SKILL.md")); err != nil || !strings.Contains(string(b), "same") {
		t.Errorf("review: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(central, "deploy")); err == nil {
		t.Error("deploy's copies differ and none was picked, yet it was copied")
	}
	if !strings.Contains(out, "Skipped skill deploy: its copies differ") || !strings.Contains(out, "Noted 1 file") {
		t.Errorf("out:\n%s", out)
	}
	// The identical copies now count as AFK's: skills sync has nothing to do for review.
	st, err := d.skills.env.Scan(d.skills.targets)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range st.Skills {
		if s.Name == "review" && (s.Cells["claude"] != skills.Synced || s.Cells["codex"] != skills.Synced) {
			t.Errorf("review cells: %v", s.Cells)
		}
	}
	// A second run finds only the skipped skill.
	out, _, _ = adoptRun(d, "--dry-run")
	if strings.Contains(out, "github") || strings.Contains(out, "review") || !strings.Contains(out, "deploy") {
		t.Errorf("second run:\n%s", out)
	}
}

func TestAdoptPickDecidesADifferingSkill(t *testing.T) {
	d, home := testAdopt(t)
	if _, errs, code := adoptRun(d, "-y", "--only", "skills", "--pick", "deploy=codex"); code != 0 {
		t.Fatal(errs)
	}
	b, err := os.ReadFile(filepath.Join(home, ".config", "afk", "skills", "deploy", "SKILL.md"))
	if err != nil || string(b) != "codex's\n" {
		t.Errorf("%q %v", b, err)
	}
	// Claude's own copy is left alone and shows as a conflict.
	if b, _ := os.ReadFile(filepath.Join(home, ".claude", "skills", "deploy", "SKILL.md")); string(b) != "claude's\n" {
		t.Error("claude's copy changed")
	}
	st, _ := d.skills.env.Scan(d.skills.targets)
	for _, s := range st.Skills {
		if s.Name == "deploy" && (s.Cells["claude"] != skills.Conflict || s.Cells["codex"] != skills.Synced) {
			t.Errorf("deploy cells: %v", s.Cells)
		}
	}
	if b, _ := os.ReadFile(d.mcp.env.Config); strings.Contains(string(b), "github") {
		t.Error("--only skills added an MCP server")
	}
}

func TestAdoptAsksInATerminal(t *testing.T) {
	d, home := testAdopt(t)
	d.interactive = true
	d.in = strings.NewReader("2\ny\n") // deploy: codex's copy; then yes
	out, errs, code := adoptRun(d)
	if code != 0 {
		t.Fatal(errs)
	}
	if !strings.Contains(out, "The copies of deploy differ") {
		t.Errorf("no question:\n%s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".config", "afk", "skills", "deploy", "SKILL.md")); string(b) != "codex's\n" {
		t.Errorf("deploy: %q", b)
	}
	d2, _ := testAdopt(t)
	d2.interactive = true
	d2.in = strings.NewReader("\nn\n")
	out, _, _ = adoptRun(d2)
	if !strings.Contains(out, "Nothing changed") {
		t.Errorf("no:\n%s", out)
	}
}

func TestAdoptJSON(t *testing.T) {
	d, _ := testAdopt(t)
	out, errs, code := adoptRun(d, "--dry-run", "--json")
	if code != 0 || !strings.Contains(out, `"schema":"afk-adopt/1"`) || !strings.Contains(out, `"differs":true`) {
		t.Errorf("%d %s %s", code, out, errs)
	}
	out, _, code = adoptRun(d, "-y", "--json")
	if code != 0 || !strings.Contains(out, `"done":`) || !strings.Contains(out, `"skills":["review"]`) {
		t.Errorf("%d %s", code, out)
	}
}

func TestAdoptUsage(t *testing.T) {
	d, _ := testAdopt(t)
	for _, args := range [][]string{{"--only", "plugins"}, {"--pick", "x"}, {"--nope"}} {
		if _, _, code := adoptRun(d, args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
}

func TestAdoptYesNeverAsksAndJSONStaysClean(t *testing.T) {
	d, _ := testAdopt(t)
	d.interactive = true
	out, errs, code := adoptRun(d, "-y", "--json")
	if code != 0 || !strings.HasPrefix(strings.TrimSpace(out), "{") || strings.Contains(out, "Keep which one") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Errorf("not JSON: %v", err)
	}
	d2, _ := testAdopt(t)
	d2.interactive = true
	if _, errs, code := adoptRun(d2, "--json"); code != 2 || !strings.Contains(errs, "--json needs -y") {
		t.Errorf("%d %q", code, errs)
	}
}

func TestAdoptRefusesAPickWithNoCopy(t *testing.T) {
	d, _ := testAdopt(t)
	for _, pick := range []string{"deploy=gemini", "nope=claude"} {
		if _, errs, code := adoptRun(d, "--dry-run", "--pick", pick); code != 2 || !strings.Contains(errs, "--pick") {
			t.Errorf("%s: %d %q", pick, code, errs)
		}
	}
}

func TestAdoptReportsAFailureAndCarriesOn(t *testing.T) {
	d, home := testAdopt(t)
	// A folder in the way of the central copy: the plan says so, nothing fails.
	if err := os.MkdirAll(filepath.Join(home, ".config", "afk", "skills", "review"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, _, code := adoptRun(d, "-y")
	if code != 0 || !strings.Contains(out, "already has a folder called review") || !strings.Contains(out, "Noted 1 file") {
		t.Errorf("%d\n%s", code, out)
	}
}

func TestAdoptCountsAServerAddedMeanwhileAsThere(t *testing.T) {
	d, _ := testAdopt(t)
	p, err := d.plan(map[string]bool{"mcp": true})
	if err != nil || len(p.MCP) != 1 {
		t.Fatal(p, err)
	}
	if _, err := d.mcp.env.Import(d.mcp.targets, []string{"github"}); err != nil {
		t.Fatal(err)
	}
	done, _ := d.apply(p)
	if len(done.Failed) != 0 || len(done.Skipped) != 1 || !strings.Contains(done.Skipped[0], "already") {
		t.Errorf("%+v", done)
	}
}

func TestAdoptListsASymlinkedSkill(t *testing.T) {
	d, home := testAdopt(t)
	real := filepath.Join(home, "dotfiles", "lint")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(real, "SKILL.md"), []byte("x"), 0o644)
	if err := os.Symlink(real, filepath.Join(home, ".claude", "skills", "lint")); err != nil {
		t.Skip(err)
	}
	out, _, _ := adoptRun(d, "--dry-run", "--only", "skills")
	if !strings.Contains(out, "lint") || !strings.Contains(out, "symlink") {
		t.Errorf("%s", out)
	}
}
