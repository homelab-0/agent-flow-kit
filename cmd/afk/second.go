package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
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

// authors are the makers whose models may have written the answer or its
// changes: the route that answered and every route the run tried. sure
// is false when one of them can't be told from its model.
func authors(ran *ranHere) (makers map[string]bool, clis map[string]bool, sure bool) {
	makers, clis, sure = map[string]bool{}, map[string]bool{}, true
	add := func(r engine.Route) {
		if r.Harness == "" {
			return
		}
		m, known := makerKnown(r)
		makers[m], clis[r.Harness] = true, true
		sure = sure && known
	}
	add(ran.route)
	for _, t := range ran.tried {
		h, m, _ := strings.Cut(t, "/")
		add(engine.Route{Harness: strings.TrimSpace(h), Model: strings.TrimSpace(m)})
	}
	return makers, clis, sure
}

// pickReviewer is the route a /second review goes to: the best route for
// a review from another CLI, on its own plan, that can run read-only and
// whose model comes from a maker that wrote none of the answer. A CLI you
// name takes its best route, and is refused if it is one of those makers.
func pickReviewer(ctx context.Context, c *core.Core, f engine.RouteFlags, prompt string, ran *ranHere, named string) (engine.Route, string, error) {
	makers, clis, sure := authors(ran)
	// A review runs on a CLI's own plan: a CLI named takes its best plan
	// route, even when a gateway it can reach scores higher.
	f.OwnSignIn = true
	list := strings.Join(sortedKeys(makers), ", ")
	usable := func(ex *engine.Explain, r engine.Route) string {
		m, known := makerKnown(r)
		switch {
		case !onPlan(r):
			return "its best route for a review is not on its own plan (" + routeName(r) + ")"
		case clis[r.Harness]:
			return "it worked on this run"
		case makers[m]:
			return "it would run a " + m + " model, and " + m + " wrote the answer; /second goes to another vendor"
		case ex.ModeByHarness[r.Harness].Mode == "":
			return "it can't run read-only"
		case !known && named == "":
			return "AFK can't tell whose model " + routeName(r) + " runs"
		}
		return ""
	}
	if named != "" {
		g := f
		g.Harness = named
		ex, err := c.Explain(ctx, g, prompt)
		if err != nil {
			return engine.Route{}, "", err
		}
		if why := usable(ex, ex.Choice); why != "" {
			return engine.Route{}, "", fmt.Errorf("%s can't review this: %s", named, why)
		}
		note := ""
		if !sure {
			note = "AFK can't tell from its model whose model wrote the answer (" + authorLabel(ran) + "); " + named + " reviews it because you named it"
		}
		return ex.Choice, note, nil
	}
	if !sure {
		return engine.Route{}, "", fmt.Errorf("AFK can't tell from its model whose model wrote the answer (%s), so it can't be sure a review goes to another vendor: name the reviewer, /second <cli>", authorLabel(ran))
	}
	ex, err := c.Explain(ctx, f, prompt)
	if err != nil {
		return engine.Route{}, "", err
	}
	for _, r := range ex.ByHarness {
		if usable(ex, r) == "" {
			return r, "", nil
		}
	}
	return engine.Route{}, "", fmt.Errorf("no CLI from a vendor other than %s can review here, read-only and on its own plan", list)
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Limits on what a review is sent. A CLI gets its prompt as one
// command-line argument, which Linux caps at 128 KiB.
const (
	maxReviewTask  = 8 << 10
	maxReviewFiles = 300
)

// reviewPrompt is what the reviewer is sent: the task, how the run ended,
// the answer, and the changes made since the task started. It is kept
// under handoff.MaxSend, cutting the diff first and then the answer, and
// says what it cut; ok is false when even that doesn't fit.
func reviewPrompt(task, author, ended, answer string, files []string, diff string, cut bool) (string, bool) {
	clip := func(s string, n int, what string) string {
		if len(s) <= n {
			return s
		}
		return strings.ToValidUTF8(s[:n], "") + "\n(" + what + " is cut here)"
	}
	build := func(answer, diff string, cut bool) string {
		var b strings.Builder
		b.WriteString("You are giving a second opinion on another assistant's work. Review it, read-only: change no files and run nothing that changes anything.\n\n")
		b.WriteString("Say what is wrong or missing, anything risky, and whether you would accept it as it is. Point at files and lines where you can. Be brief and specific; if it is fine, say so.\n\n")
		b.WriteString("## The task it was given\n\n" + strings.TrimSpace(clip(task, maxReviewTask, "the task")) + "\n\n")
		if ended != "" {
			b.WriteString("## How its run ended\n\n" + ended + "\n\n")
		}
		b.WriteString("## Its answer (" + author + ")\n\n")
		if strings.TrimSpace(answer) == "" {
			b.WriteString("(it gave no answer in words)\n\n")
		} else {
			b.WriteString(strings.TrimSpace(answer) + "\n\n")
		}
		if len(files) > 0 {
			b.WriteString("## What changed in the repository since the task started\n\n")
			for i, f := range files {
				if i == maxReviewFiles {
					fmt.Fprintf(&b, "- and %d more\n", len(files)-maxReviewFiles)
					break
				}
				b.WriteString("- " + f + "\n")
			}
			switch {
			case diff != "":
				// A fence longer than any run of backticks in the diff.
				fence := "```"
				for strings.Contains(diff, fence) {
					fence += "`"
				}
				b.WriteString("\n" + fence + "diff\n" + strings.TrimRight(diff, "\n") + "\n" + fence + "\n")
				if cut {
					b.WriteString("(the diff is cut; read the files themselves for the rest)\n")
				}
			case cut:
				b.WriteString("\n(the diff was left out to fit; read the files themselves)\n")
			default:
				b.WriteString("\n(no diff could be made; read the files themselves)\n")
			}
		}
		return b.String()
	}
	answer = clip(answer, maxReviewAnswer, "the answer")
	p := build(answer, diff, cut)
	for len(p) > handoff.MaxSend && diff != "" {
		n := len(diff) - (len(p) - handoff.MaxSend) - 64
		if n < 1024 {
			diff = ""
		} else {
			diff = strings.ToValidUTF8(diff[:n], "")
		}
		cut = true
		p = build(answer, diff, cut)
	}
	for len(p) > handoff.MaxSend && len(answer) > 1024 {
		n := len(answer) - (len(p) - handoff.MaxSend) - 64
		if n < 1024 {
			break // the rest alone is too big
		}
		answer = clip(answer, n, "the answer")
		p = build(answer, diff, cut)
	}
	return p, len(p) <= handoff.MaxSend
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
	how := ""
	switch {
	case ran.rec.Exit == 130:
		how = "It was stopped before it finished, so its changes may be half done."
	case ran.rec.Exit != 0:
		how = fmt.Sprintf("It failed (exit %d), so its changes may be half done.", ran.rec.Exit)
	}
	prompt, fits := reviewPrompt(ran.prompt, authorLabel(ran), how, ran.answer, changed, diff, cut)
	if !fits {
		lipgloss.Println(theme.WarnText(fmt.Sprintf("no second opinion: the task and the changed files' list alone come to more than the %d KB a CLI can be sent", handoff.MaxSend>>10)))
		return "the answer stands as it was"
	}
	flags := engine.RouteFlags{Repo: dec.Flags.Repo, Perm: "read-only", Task: "review", NotYourPin: true}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	rev, note, err := pickReviewer(pctx, h.c, flags, prompt, ran, dec.SecondTo)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return "second opinion stopped"
		}
		lipgloss.Println(theme.WarnText("no second opinion: " + strings.TrimSpace(err.Error())))
		return "the answer stands as it was"
	}
	if note != "" {
		lipgloss.Println(theme.NoteText(note))
	}
	flags.Harness, flags.Model, flags.Effort = rev.Harness, rev.Model, pinnable(rev.Effort)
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
	// Nothing from --pass: those flags were for the CLI you started, and
	// one can be another CLI's way past read-only.
	res, err := h.c.Print(rctx, core.PrintRequest{Where: "second", Flags: flags, Prompt: prompt}, func(line string) {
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
		on := "second opinion on " + ran.rec.ID
		if ran.rec.ID == "" {
			on = "second opinion on the last run"
		}
		lipgloss.Println(theme.LaunchText(res.Route, on, id, false, h.width))
		fmt.Println()
		fmt.Println(strings.TrimRight(tui.CleanOutput(res.Output), "\n"))
		fmt.Println()
	}
	if dir != "" && !res.Launched {
		// The CLI never started: no run to record.
		unreserve()
		dir = ""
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

// authorLabel names what wrote the answer: its route, or the routes a
// failed run tried.
func authorLabel(ran *ranHere) string {
	if ran.route.Harness != "" {
		return tui.RouteLabel(ran.route)
	}
	return strings.Join(ran.tried, ", ")
}

// pinnable is an effort a pin can carry ("" lets the pinned model pick).
func pinnable(effort string) string {
	switch effort {
	case "low", "medium", "high":
		return effort
	}
	return ""
}
