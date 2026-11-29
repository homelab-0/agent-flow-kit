package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/instructions"
)

// instrCore is a machine with every CLI installed (Claude Code at the
// given version), in a project with the given files.
func instrCore(t *testing.T, claude string, files map[string]string) (*Core, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c := rulesCore(t, "")
	if err := os.WriteFile(filepath.Join(c.Harness.BinDir, "claude"), []byte("#!/bin/sh\necho '"+claude+" (Claude Code)'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(c.Home, "repos", "app")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c.Cwd = repo
	return c, repo
}

func TestExplainSaysWhichCLIStartsWithoutTheInstructions(t *testing.T) {
	c, _ := instrCore(t, "2.1.332", map[string]string{"CLAUDE.md": "# Rules\n"})
	ctx := context.Background()
	ex, err := c.Explain(ctx, engine.RouteFlags{}, "fix the failing test")
	if err != nil {
		t.Fatal(err)
	}
	in := ex.Instructions
	if in == nil || in.Source != "" || !in.Warn || len(in.Harnesses) == 0 {
		t.Fatalf("instructions: %+v", in)
	}
	if w := ex.InstructionsWarning("claude"); w != "" {
		t.Errorf("claude reads CLAUDE.md, yet: %q", w)
	}
	want := "codex would start without this project's instructions: it reads none of this project's instructions (CLAUDE.md) (afk instructions adopt CLAUDE.md shares them)"
	if w := ex.InstructionsWarning("codex"); w != want {
		t.Errorf("codex: %q", w)
	}
	// The launch plan carries the same line, for a run with no card.
	codex := engine.Route{Harness: "codex", Model: "gpt", LaunchClass: "codex", CostClass: "subscription", EntitlementPool: "openai-plus"}
	p, err := c.LaunchPlan(ctx, codex, "print", "ask", nil, "x")
	if err != nil || p.InstructionsNote != want {
		t.Fatalf("plan note %q %v", p.InstructionsNote, err)
	}
	claude := engine.Route{Harness: "claude", Model: "opus", LaunchClass: "claude", CostClass: "subscription", EntitlementPool: "anthropic-max"}
	if p, err := c.LaunchPlan(ctx, claude, "print", "ask", nil, "x"); err != nil || p.InstructionsNote != "" {
		t.Fatalf("claude's plan note %q %v", p.InstructionsNote, err)
	}

	// instructions.warn off: the state is still reported, the warning isn't.
	if _, err := config.SetKey(config.PathsFor(c.Home, c.Getenv), "instructions.warn", "false", false); err != nil {
		t.Fatal(err)
	}
	ex, err = c.Explain(ctx, engine.RouteFlags{}, "fix the failing test")
	if err != nil {
		t.Fatal(err)
	}
	if ex.Instructions.Warn || ex.InstructionsWarning("codex") != "" {
		t.Errorf("warned with instructions.warn off: %+v", ex.Instructions)
	}
	if p, _ := c.LaunchPlan(ctx, codex, "print", "ask", nil, "x"); p.InstructionsNote != "" {
		t.Errorf("plan note with instructions.warn off: %q", p.InstructionsNote)
	}
}

func TestAProjectWithNoInstructionsWarnsAboutNothing(t *testing.T) {
	c, _ := instrCore(t, "2.1.332", nil)
	ex, err := c.Explain(context.Background(), engine.RouteFlags{}, "fix the failing test")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range ex.Instructions.Harnesses {
		if r.Warning != "" || r.State != instructions.None {
			t.Errorf("%s: %+v", r.Harness, r)
		}
	}
}

// Claude Code reads AGENTS.md from 2.1.277. The version is asked once and
// kept until the executable changes.
func TestTheInstalledVersionDecidesAndIsAskedOnce(t *testing.T) {
	c, _ := instrCore(t, "2.1.200", map[string]string{"AGENTS.md": "# Rules\n"})
	ctx := context.Background()
	row := func() instructions.Row {
		t.Helper()
		r, ok := c.Instructions(ctx, "").Row("claude")
		if !ok {
			t.Fatal("no row for claude")
		}
		return r
	}
	if r := row(); r.State != instructions.Missing || r.Fix != instructions.FixSync || !strings.Contains(r.Note, "before version 2.1.277 (this is 2.1.200)") {
		t.Fatalf("old Claude Code: %+v", r)
	}
	if r, _ := c.Instructions(ctx, "").Row("codex"); r.State != instructions.OK {
		t.Errorf("codex: %+v", r)
	}
	// The answer is kept for the next run.
	bin := filepath.Join(c.Harness.BinDir, "claude")
	kept, err := os.ReadFile(c.cliVersionsPath())
	if err != nil || !strings.Contains(string(kept), `"version":"2.1.200"`) {
		t.Fatalf("kept versions: %s %v", kept, err)
	}
	// A new executable is asked again.
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho '2.1.332 (Claude Code) and more'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := row(); r.State != instructions.OK || r.Note != "reads AGENTS.md" {
		t.Fatalf("new Claude Code: %+v", r)
	}
}

// Every CLI AFK routes to says what it reads, so none of them shows as
// unknown.
func TestTheRoutableCLIsSayWhatTheyRead(t *testing.T) {
	for _, h := range Routable {
		m, ok := harness.ManifestFor(h)
		if !ok || !m.Instructions.Known() || m.Instructions.Checked == "" {
			t.Errorf("%s: its manifest has no instructions table (or no checked note)", h)
		}
	}
}

// Asking a CLI for its version takes a moment, so the answer is kept: for
// a day, because a version manager's shim stays the same file while the
// CLI behind it changes, and for ten minutes when the CLI wouldn't say.
func TestTheVersionIsAskedOnceADay(t *testing.T) {
	c, _ := instrCore(t, "2.1.200", map[string]string{"AGENTS.md": "# Rules\n"})
	now := time.Unix(1764158400, 0)
	c.Now = func() time.Time { return now }
	asked, answer := 0, "2.1.200"
	old := askVersion
	askVersion = func(context.Context, string) string { asked++; return answer }
	t.Cleanup(func() { askVersion = old })
	ctx := context.Background()
	version := func() string {
		t.Helper()
		for _, r := range c.InstructionReaders(ctx) {
			if r.Harness == "claude" {
				return r.Version
			}
		}
		t.Fatal("no claude")
		return ""
	}
	for i := 0; i < 3; i++ {
		if v := version(); v != "2.1.200" {
			t.Fatalf("version %q", v)
		}
	}
	if asked != 1 {
		t.Fatalf("asked %d times in one day", asked)
	}
	// The next day it is asked again: the same file may be another CLI.
	now = now.Add(25 * time.Hour)
	answer = "2.1.332"
	if v := version(); v != "2.1.332" || asked != 2 {
		t.Fatalf("a day later: %q, asked %d times", v, asked)
	}
	// A clock that went back doesn't make an answer last for ever.
	now = now.Add(-48 * time.Hour)
	if version(); asked != 3 {
		t.Fatalf("with the clock set back: asked %d times", asked)
	}
	// A CLI that won't say is asked again after ten minutes, not on every
	// run, and is taken not to read AGENTS.md meanwhile.
	bin := filepath.Join(c.Harness.BinDir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 1 # another build\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	answer, asked = "", 0
	for i := 0; i < 3; i++ {
		if v := version(); v != "" {
			t.Fatalf("version %q", v)
		}
	}
	if asked != 1 {
		t.Fatalf("a CLI that won't say was asked %d times", asked)
	}
	if r, _ := c.Instructions(ctx, "").Row("claude"); r.State != instructions.Missing || r.Fix != instructions.FixSync || !strings.Contains(r.Note, "AFK couldn't tell which version this is") {
		t.Errorf("row %+v", r)
	}
	now = now.Add(11 * time.Minute)
	answer = "2.1.332"
	if v := version(); v != "2.1.332" || asked != 2 {
		t.Fatalf("eleven minutes later: %q, asked %d times", v, asked)
	}
	// A kept file that holds nothing usable is started again.
	for _, text := range []string{"null", "[]", "{not json", ""} {
		if err := os.WriteFile(c.cliVersionsPath(), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if v := version(); v != "2.1.332" {
			t.Errorf("after %q in the file: %q", text, v)
		}
		if b, _ := os.ReadFile(c.cliVersionsPath()); !strings.Contains(string(b), `"version":"2.1.332"`) {
			t.Errorf("after %q in the file it holds %s", text, b)
		}
	}
}

// afk -p says a CLI starts without the project's instructions before it
// starts, not after it has done the work.
func TestPrintWarnsBeforeTheCLIStarts(t *testing.T) {
	c, _ := instrCore(t, "2.1.332", map[string]string{"CLAUDE.md": "# Rules\n"})
	var events []string
	c.Installed = func(string) bool { return true }
	c.Headless = func(_ context.Context, argv, _ []string, _ string) ([]byte, []byte, int) {
		events = append(events, "run "+filepath.Base(argv[0]))
		return []byte("done\n"), nil, 0
	}
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: engine.RouteFlags{Harness: "codex"}}, func(s string) { events = append(events, s) })
	if err != nil || !res.OK {
		t.Fatalf("%+v %v", res, err)
	}
	const want = "afk: note: codex would start without this project's instructions"
	said, at, ran := 0, -1, -1
	for i, e := range events {
		if strings.HasPrefix(e, want) {
			said++
			at = i
		}
		if e == "run codex" {
			ran = i
		}
	}
	if said != 1 || ran < 0 || at > ran {
		t.Errorf("events: %q", events)
	}
}

// A lookup that was cut short (the panel closed, Ctrl+C) is not kept as
// "this CLI won't say": the next one asks again.
func TestACancelledVersionLookupIsNotKept(t *testing.T) {
	c, _ := instrCore(t, "2.1.332", map[string]string{"AGENTS.md": "# Rules\n"})
	now := time.Unix(1764158400, 0)
	c.Now = func() time.Time { return now }
	old := askVersion
	askVersion = func(ctx context.Context, _ string) string {
		if ctx.Err() != nil {
			return "" // what harness.VersionOf gives for a cancelled context
		}
		return "2.1.332"
	}
	t.Cleanup(func() { askVersion = old })
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	_ = c.InstructionReaders(gone)
	now = now.Add(time.Minute)
	if r, _ := c.Instructions(context.Background(), "").Row("claude"); r.State != "ok" {
		t.Errorf("a minute after a cancelled lookup: claude is %s (%s)", r.State, r.Note)
	}
}

// The warning names the command as it runs: adopt takes --replace when the
// project's source says something else.
func TestTheWarningNamesAdoptAsItRuns(t *testing.T) {
	row := instructions.Row{Harness: "claude", Note: "reads CLAUDE.md, which you wrote", Fix: instructions.FixAdopt, File: "CLAUDE.md"}
	for adopt, want := range map[string]string{
		instructions.AdoptPlain:   "(afk instructions adopt CLAUDE.md shares them)",
		instructions.AdoptReplace: "(afk instructions adopt CLAUDE.md --replace shares them)",
	} {
		row.Adopt = adopt
		if got := InstructionsWarning(row); !strings.HasSuffix(got, want) {
			t.Errorf("adopt %q: %s\nwant it to end %s", adopt, got, want)
		}
	}
}
