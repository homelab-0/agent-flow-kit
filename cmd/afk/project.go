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

func (h *here) remember(r runrec.Record) error {
	if mem := h.memory(); mem != nil {
		mem.Trusted = h.trustedRoot(mem.Dir) == mem.Root
		return mem.Record(r)
	}
	return nil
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
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	v := chatCheck{root: root, dir: dir, plan: plan, discovered: &s}
	report := evidence.Report{Preset: s.Preset}
	report.Verdict = v.check(ctx, h.trustedRoot, false, &report)
	if ctx.Err() == context.Canceled {
		report.Verdict = "cancelled"
	}
	if ctx.Err() == context.DeadlineExceeded {
		report.Verdict = "timeout"
	}
	if err := h.remember(runrec.Record{Evidence: &report}); err != nil {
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
