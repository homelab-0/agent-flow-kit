package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// In a run's own worktree (afk race, afk bg) a CLI with no edits mode
// steps up to auto, and the note says so; elsewhere it still falls back
// to a stricter mode.
func TestEditsStepsUpToAutoOnlyInTheRunsOwnWorktree(t *testing.T) {
	c, _ := testCore(t)
	codex := engine.Route{Harness: "codex", Model: "gpt", LaunchClass: "codex", CostClass: "subscription", EntitlementPool: "openai-plus"}
	claude := engine.Route{Harness: "claude", Model: "opus", LaunchClass: "claude", CostClass: "subscription", EntitlementPool: "anthropic-max"}
	ctx := context.Background()

	p, err := c.LaunchPlan(ctx, codex, "print", "edits", nil, "x")
	if err != nil || p.Mode != "ask" || !strings.Contains(p.ModeNote, "can't run in edits") {
		t.Fatalf("outside a worktree: %+v %v", p, err)
	}

	c.OwnWorktree = true
	p, err = c.LaunchPlan(ctx, codex, "print", "edits", nil, "x")
	if err != nil {
		t.Fatal(err)
	}
	if p.Mode != "auto" || !hasRun(p.Argv, []string{"--sandbox", "workspace-write"}) {
		t.Fatalf("in its own worktree codex runs %q: %v", p.Mode, p.Argv)
	}
	if !strings.Contains(p.ModeNote, "no edits mode, so it runs in auto inside this run's own worktree") || !strings.Contains(p.ModeNote, "reviewer") {
		t.Fatalf("note: %q", p.ModeNote)
	}

	// A CLI that has edits keeps it, and other modes are left alone.
	if p, err := c.LaunchPlan(ctx, claude, "print", "edits", nil, "x"); err != nil || p.Mode != "edits" || strings.Contains(p.ModeNote, "worktree") {
		t.Fatalf("claude: %+v %v", p, err)
	}
	if p, err := c.LaunchPlan(ctx, codex, "print", "ask", nil, "x"); err != nil || p.Mode != "ask" {
		t.Fatalf("ask: %+v %v", p, err)
	}
	if p, err := c.LaunchPlan(ctx, codex, "print", "read-only", nil, "x"); err != nil || p.Mode != "read-only" {
		t.Fatalf("read-only: %+v %v", p, err)
	}

}

// A repository whose permissions.default is stricter than auto keeps the
// step up from passing it, and a run can't lift that by editing the file
// between attempts: the cap is read once.
func TestTheProjectsModeCapsTheStepUp(t *testing.T) {
	codex := engine.Route{Harness: "codex", Model: "gpt", LaunchClass: "codex", CostClass: "subscription", EntitlementPool: "openai-plus"}
	ctx := context.Background()
	for _, cfg := range []string{`{"permissions":{"default":"edits"}}`} {
		c, _ := testCore(t)
		c.OwnWorktree = true
		file := filepath.Join(c.Cwd, ".afk", "config.json")
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(cfg), 0o644); err != nil {
			t.Fatal(err)
		}
		if p, err := c.LaunchPlan(ctx, codex, "print", "edits", nil, "x"); err != nil || p.Mode != "ask" || strings.Contains(p.ModeNote, "worktree") {
			t.Fatalf("%s: %+v %v", cfg, p, err)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if p, err := c.LaunchPlan(ctx, codex, "print", "edits", nil, "x"); err != nil || p.Mode != "ask" {
			t.Fatalf("%s, removed mid-run: %+v %v", cfg, p, err)
		}
	}
}
