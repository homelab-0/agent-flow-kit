package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/handoff"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// secondTimeout bounds a /second review.
const secondTimeout = 10 * time.Minute

// maxReviewAnswer is how much of the answer a review is sent.
const maxReviewAnswer = 48 << 10

// canSecond says whether /second has something to review ("" when it
// has; otherwise why not).
func canSecond(ran *ranHere) string {
	switch {
	case ran == nil:
		return "nothing to review yet: run a task here first"
	case ran.answer == "":
		if files, ok := ran.snap.ChangedFiles(); ok && len(files) > 0 {
			return ""
		}
		return "the last run gave no answer to review"
	}
	return ""
}

// pickReviewer is the route a /second review goes to: the best route for
// a review from a vendor other than the author's, on its own plan. A CLI
// you name takes its best route, and is refused if it is the author's
// vendor.
func pickReviewer(ctx context.Context, c *core.Core, f engine.RouteFlags, prompt string, author engine.Route, named string) (engine.Route, error) {
	maker := makerOf(author)
	if named != "" {
		g := f
		g.Harness = named
		ex, err := c.Explain(ctx, g, prompt)
		if err != nil {
			return engine.Route{}, err
		}
		r := ex.Choice
		switch {
		case !onPlan(r):
			return engine.Route{}, fmt.Errorf("%s's best route for a review is not on its own plan (%s)", named, routeName(r))
		case makerOf(r) == maker:
			return engine.Route{}, fmt.Errorf("%s would run a %s model, and %s wrote the answer; /second goes to another vendor", named, maker, maker)
		}
		return r, nil
	}
	ex, err := c.Explain(ctx, f, prompt)
	if err != nil {
		return engine.Route{}, err
	}
	for _, r := range ex.ByHarness {
		if onPlan(r) && makerOf(r) != maker && (author.EntitlementPool == "" || r.EntitlementPool != author.EntitlementPool) {
			return r, nil
		}
	}
	return engine.Route{}, fmt.Errorf("no CLI from another vendor than %s (%s) can review here", author.Harness, maker)
}

// reviewPrompt is what the reviewer is sent: the task, the answer, and
// the changes made since the task started.
func reviewPrompt(task, author, answer string, files []string, diff string, cut bool) string {
	var b strings.Builder
	b.WriteString("You are giving a second opinion on another assistant's work. Review it, read-only: change no files and run nothing that changes anything.\n\n")
	b.WriteString("Say what is wrong or missing, anything risky, and whether you would accept it as it is. Point at files and lines where you can. Be brief and specific; if it is fine, say so.\n\n")
	b.WriteString("## The task it was given\n\n" + strings.TrimSpace(task) + "\n\n")
	b.WriteString("## Its answer (" + author + ")\n\n")
	if strings.TrimSpace(answer) == "" {
		b.WriteString("(it gave no answer in words)\n\n")
	} else {
		a := answer
		if len(a) > maxReviewAnswer {
			a = strings.ToValidUTF8(a[:maxReviewAnswer], "") + "\n(the rest of the answer is cut)"
		}
		b.WriteString(strings.TrimSpace(a) + "\n\n")
	}
	if len(files) > 0 {
		b.WriteString("## What changed in the repository since the task started\n\n")
		for _, f := range files {
			b.WriteString("- " + f + "\n")
		}
		if diff != "" {
			b.WriteString("\n```diff\n" + strings.TrimRight(diff, "\n") + "\n```\n")
		}
		if cut {
			b.WriteString("(the diff is cut; read the files themselves for the rest)\n")
		}
	}
	return b.String()
}

// second runs /second: the last answer, and the changes since its task
// started, go to a CLI from another vendor for a read-only review, shown
// under the answer. It returns the composer's notice.
func (h *here) second(dec tui.Decision, ran *ranHere) string {
	theme := h.theme
	if why := canSecond(ran); why != "" {
		return why
	}
	changed, known := ran.snap.ChangedFiles()
	diff, cut := "", false
	if known && len(changed) > 0 {
		diff, cut = ran.snap.Diff(changed, handoff.MaxDiff)
	}
	prompt := reviewPrompt(ran.prompt, tui.RouteLabel(ran.route), ran.answer, changed, diff, cut)
	flags := engine.RouteFlags{Repo: dec.Flags.Repo, Perm: "read-only", Task: "review", Effort: dec.Flags.Effort, NotYourPin: true}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	rev, err := pickReviewer(pctx, h.c, flags, prompt, ran.route, dec.SecondTo)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return "second opinion stopped"
		}
		lipgloss.Println(theme.WarnText("no second opinion: " + strings.TrimSpace(err.Error())))
		return "the answer stands as it was"
	}
	flags.Harness, flags.Model, flags.Effort = rev.Harness, rev.Model, rev.Effort
	what := "the answer"
	if known && len(changed) > 0 {
		what += " and the " + files(len(changed)) + " changed since its task started"
	}
	lipgloss.Println(theme.NoteText("asking " + tui.RouteLabel(rev) + " for a second opinion on " + what + " (read-only; ctrl+c stops it)"))

	dir, err := runrec.Dir()
	id := ""
	if err == nil {
		id, err = runrec.Reserve(dir)
	}
	if err != nil {
		dir, id = "", ""
	}
	rctx, rcancel := context.WithTimeout(ctx, secondTimeout)
	started := time.Now()
	res, err := h.c.Print(rctx, core.PrintRequest{Flags: flags, Prompt: prompt, Pass: h.pass}, func(line string) {
		lipgloss.Println(theme.NoteText(strings.TrimPrefix(line, "afk: ")))
	})
	ended := time.Now()
	timedOut := errors.Is(rctx.Err(), context.DeadlineExceeded)
	rcancel()
	unreserve := func() {
		if dir != "" {
			_ = os.Remove(filepath.Join(dir, id+".json"))
		}
	}
	switch {
	case err != nil:
		unreserve()
		lipgloss.Println(theme.WarnText("no second opinion: " + strings.TrimSpace(err.Error())))
		return "the answer stands as it was"
	case res.Interrupted && timedOut:
		lipgloss.Println(theme.WarnText(fmt.Sprintf("no second opinion: %s ran past %s and was stopped", rev.Harness, secondTimeout)))
	case res.Interrupted:
		lipgloss.Println(theme.WarnText("second opinion stopped"))
	case !res.OK:
		why := strings.TrimSpace(tui.CleanOutput(res.Error))
		if why == "" {
			why = fmt.Sprintf("exit %d", res.Exit)
		}
		lipgloss.Println(theme.WarnText("no second opinion: " + strings.Join(res.Tried, ", ") + " failed: " + why))
	default:
		lipgloss.Println(theme.LaunchText(res.Route, "second opinion on "+ran.rec.ID, id, false, h.width))
		fmt.Println()
		fmt.Println(strings.TrimRight(tui.CleanOutput(res.Output), "\n"))
		fmt.Println()
	}
	if dir != "" {
		route := res.Route
		if route.Harness == "" {
			route = rev
		}
		exit := res.Exit
		if res.Interrupted {
			exit = 130
		}
		rec := runrec.Record{
			ID: id, Where: "second", Route: route.Redacted(), Exit: exit, Session: res.Session, Reviews: ran.rec.ID,
			StartedAt: runrec.Stamp(started), EndedAt: runrec.Stamp(ended),
			DurationS: int64(ended.Sub(started).Round(time.Second) / time.Second),
		}
		if _, err := runrec.Write(dir, rec); err != nil {
			unreserve()
		}
	}
	if res.OK {
		return "second opinion from " + res.Route.Harness + " is above; the answer and its changes are as they were"
	}
	return "the answer stands as it was"
}
