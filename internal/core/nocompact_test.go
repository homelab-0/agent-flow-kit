package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// TestNoCompactEnv: every Claude Code launch AFK plans turns Claude's own
// auto-compaction off, headless or in its own screen, until
// session.no_compact is switched off. An answer-mode run keeps no session,
// and a CLI with no such switch gets nothing.
func TestNoCompactEnv(t *testing.T) {
	c, _ := testCore(t)
	claude := engine.Route{Harness: "claude", Model: "sonnet"}
	for _, mode := range []string{"interactive", "print"} {
		p, err := c.LaunchPlan(context.Background(), claude, mode, "ask", nil, "hi")
		if err != nil {
			t.Fatal(err)
		}
		if p.EnvSet["DISABLE_AUTO_COMPACT"] != "1" {
			t.Errorf("%s: claude plan env %v, want DISABLE_AUTO_COMPACT=1", mode, p.EnvSet)
		}
	}
	p, err := c.LaunchPlan(context.Background(), engine.Route{Harness: "codex", Model: "gpt-5"}, "print", "ask", nil, "hi")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.EnvSet["DISABLE_AUTO_COMPACT"]; ok {
		t.Errorf("codex got Claude's variable: %v", p.EnvSet)
	}
	p, err = c.launchPlan(context.Background(), claude, "print", "answer", nil, "hi", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Mode != "answer" {
		t.Fatalf("mode %q, want answer", p.Mode)
	}
	if _, ok := p.EnvSet["DISABLE_AUTO_COMPACT"]; ok {
		t.Errorf("an answer-mode run has no session to keep: %v", p.EnvSet)
	}

	cfg := config.PathsFor(c.Home, c.Getenv).Config
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("version = 1\n\n[session]\nno_compact = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err = c.LaunchPlan(context.Background(), claude, "print", "ask", nil, "hi")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.EnvSet["DISABLE_AUTO_COMPACT"]; ok {
		t.Errorf("session.no_compact = false still set it: %v", p.EnvSet)
	}
}
