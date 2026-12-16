package main

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/project"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

func (h *here) memory() *project.Memory {
	cwd, err := os.Getwd()
	if err != nil || h.c == nil || (h.c.Cwd != "" && !config.SameFile(cwd, h.c.Cwd)) {
		return nil
	}
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil
	}
	root := config.GitRoot(dir)
	if root == "" {
		return nil
	}
	state := statedir.Dir(h.c.Home, h.c.Getenv)
	return &project.Memory{State: state, Root: root, Dir: dir}
}

func (h *here) beginMemory() *project.Recording {
	if mem := h.memory(); mem != nil {
		recording := mem.Begin()
		return &recording
	}
	return nil
}

func (h *here) remember(pending *project.Recording, r runrec.Record) error {
	if pending == nil {
		return nil
	}
	current := h.memory()
	if current == nil || current.Dir != pending.Dir || current.Root != pending.Root || current.State != pending.State {
		return os.ErrInvalid
	}
	pending.Trusted = h.trustedRoot(current.Dir) == current.Root
	return pending.Record(r)
}

func inspectProject(tools bool) project.Info {
	dir, err := os.Getwd()
	if err != nil {
		return project.Info{}
	}
	p := project.Inspect(dir, config.GitRoot(dir))
	if tools {
		p.CheckTools()
	}
	return p
}

// A stand-alone project check never calls the router, touches the
// conversation, writes run history or consumes a queued check.
func (h *here) checkProject(ctx context.Context, s project.Suite) string {
	dir, err := os.Getwd()
	if err != nil {
		return "Cannot read the current folder."
	}
	root := h.trustedRoot(dir)
	if root == "" || h.c.Cwd != "" && !config.SameFile(dir, h.c.Cwd) {
		return "Check stopped. Review Trusted folders in /config."
	}
	plan := evidence.Verification{Preset: s.Preset}
	if plan.Command() == "" || s.Blocked != "" || !s.Matches(dir, root) {
		return "Project changed. Reopen Ctrl+T."
	}
	pending := h.beginMemory()
	if pending != nil && pending.Root != root {
		return "Project changed. Reopen Ctrl+T."
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	v := chatCheck{root: root, dir: dir, plan: plan, discovered: &s}
	report := evidence.Report{Preset: s.Preset}
	report.Verdict = v.check(ctx, h.trustedRoot, false, &report)
	if ctx.Err() == context.Canceled {
		return "Check cancelled."
	}
	if ctx.Err() == context.DeadlineExceeded {
		return "Check timed out."
	}
	if err := h.remember(pending, runrec.Record{Evidence: &report}); err != nil {
		return report.CheckResult() + " · memory not saved"
	}
	return report.CheckResult()
}

// Recheck the convention in the copy. Ignored manifests can be visible
// in the checkout but absent from an export, changing what a runner does.
func (v *chatCheck) matchesCopy(dir string) bool {
	actual, err := filepath.EvalSymlinks(v.dir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(v.root, actual)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	for rel != "." {
		root, rel = filepath.Dir(root), filepath.Dir(rel)
	}
	return v.discovered.Matches(dir, root)
}
