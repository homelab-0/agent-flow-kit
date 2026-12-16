package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/project"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

// One submission, at most two turns. Never recurse through run or hand a
// failed repair to the normal rollover/draft retry path.
type chatCheck struct {
	discovered     *project.Suite
	plan           evidence.Verification
	root, dir, key string
	repair         bool
	route          engine.Route
}

func (h *here) trustedRoot(dir string) string {
	s, err := h.c.LoadSettings(dir)
	if err == nil {
		if root, ok := config.Trusted(s, h.c.Home, dir); ok {
			return root
		}
	}
	return ""
}

func (h *here) run(dec tui.Decision, conv *conversation) (*ranHere, *conversation, string) {
	if dec.Verify.Preset == "" {
		return h.turn(dec, conv, nil)
	}
	h.overflow, h.answered = false, false
	cwd, err := os.Getwd()
	v := &chatCheck{discovered: dec.Discovered, plan: dec.Verify, dir: cwd, root: h.trustedRoot(cwd)}
	if err != nil || v.root == "" || v.plan.Command() == "" || h.c.Cwd != "" && !config.SameFile(cwd, h.c.Cwd) {
		lipgloss.Println(h.theme.WarnText("Nothing ran. Verification needs a trusted Git project. Review trust.repos in /config, then select /verify again."))
		return nil, conv, dec.Prompt
	}
	ran, next, draft := h.turn(dec, conv, v)
	if ran == nil || ran.rec.Evidence == nil || !v.plan.Fix {
		return ran, next, draft
	}
	report := ran.rec.Evidence
	if report.Verdict != "repeated" {
		return ran, next, draft
	}
	s, err := h.c.LoadSettings(cwd)
	if err != nil || !s.SessionFollow || next == nil || next.last != ran.rec.ID || next.session == "" || h.handoff != nil || len(h.pass) > 0 || !repairRoute(next.route) || rolloverDue(s, next) != "" || draft != "" {
		lipgloss.Println(h.theme.WarnText("No repair started. Check session, context and plan with /context and /usage."))
		return ran, next, draft
	}
	v.repair = true
	v.route = next.route
	dec.Reroute = false
	dec.Flags.Harness, dec.Flags.Model, dec.Flags.NotYourPin = next.route.Harness, "", true
	dec.Flags.Perm, dec.Flags.PermIsDefault = "edits", true
	dec.Prompt = fmt.Sprintf("AFK ran %s in fresh copies of the working files. It failed twice with exit %d. Investigate and fix the previous task within its original scope. Preserve the tests. Explain any remaining uncertainty.", v.plan.Command(), report.Exit)
	lipgloss.Println(h.theme.NoteText("Trying one repair in this session · AFK will check again"))
	fixed, cv, _ := h.turn(dec, next, v)
	h.overflow = false
	if fixed == nil || !h.answered {
		lipgloss.Println(h.theme.WarnText("Repair incomplete. No further attempts. Review the working files."))
		if fixed == nil {
			return ran, cv, ""
		}
	}
	return fixed, cv, ""
}

func repairRoute(r engine.Route) bool {
	return r.Model != "" && !r.MeteredByYou && (nativePlan(r) || r.CanRestartEndpoint())
}

func (v *chatCheck) admit(_ context.Context, r engine.Route) error {
	if !repairRoute(r) || !v.route.SameLaunch(r) || v.route.Model != r.Model || v.route.GatewayIdentity != r.GatewayIdentity || v.route.CostClass != r.CostClass {
		return errors.New("repair route or payment changed")
	}
	return nil
}

func (v *chatCheck) unchanged(ctx context.Context) error {
	key, err := worktree.ChatSnapshot(ctx, v.root, v.dir, nil)
	if err != nil || key != v.key {
		return errors.New("checkout changed before repair")
	}
	return nil
}

func (h *here) verifyTurn(v *chatCheck, r *evidence.Report, mode string) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	r.Preset, r.Repair = v.plan.Preset, v.repair
	lipgloss.Println(h.theme.NoteText("Checking a copy · " + v.plan.Command() + " · Ctrl+C stops"))
	repeat := v.plan.Fix && !v.repair && mode == "edits"
	r.Verdict = v.check(ctx, h.trustedRoot, repeat, r)
	if ctx.Err() != nil {
		r.Verdict = "cancelled"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			r.Verdict = "timeout"
		}
	}
	if r.Verdict == "pass" {
		lipgloss.Println(h.theme.NoteText(r.CheckSummary()))
	} else {
		lipgloss.Println(h.theme.WarnText(r.CheckSummary()))
		if r.Verdict == "fail" && v.plan.Fix && !v.repair && !repeat {
			lipgloss.Println(h.theme.WarnText("No repair. The agent needs /mode edits for automatic fixes."))
		}
	}
}

func (v *chatCheck) check(ctx context.Context, trusted func(string) string, repeat bool, r *evidence.Report) string {
	v.key = ""
	for i := 0; i < 2; i++ {
		if trusted(v.dir) != v.root {
			return "drift"
		}
		var s checkSample
		drift := errors.New("checkout changed before repeating check")
		key, err := worktree.ChatSnapshot(ctx, v.root, v.dir, func(dir, snapshot string) error {
			if i > 0 && snapshot != v.key || v.discovered != nil && !v.matchesCopy(dir) {
				return drift
			}
			var e error
			s, e = sampleCheckIn(ctx, dir, v.plan.Command(), 2*time.Minute, v.plan.Preset == "rust")
			return e
		})
		switch {
		case errors.Is(err, worktree.ErrChatChanged):
			return "changed"
		case s.Status == "timeout":
			return "timeout"
		case s.Status == "cancelled":
			return "cancelled"
		case s.Status == "error":
			return "unavailable"
		case errors.Is(err, drift):
			return "drift"
		case err != nil:
			return "unknown"
		}
		v.key = key
		if i > 0 && r.Exit != s.Exit {
			return "unstable"
		}
		r.Exit = s.Exit
		if !repeat || s.Exit == 0 {
			break
		}
	}
	now, err := worktree.ChatSnapshot(ctx, v.root, v.dir, nil)
	if err != nil || now != v.key {
		return "drift"
	}
	if r.Exit == 0 {
		return "pass"
	}
	if repeat {
		return "repeated"
	}
	return "fail"
}
