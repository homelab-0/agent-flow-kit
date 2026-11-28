package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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
