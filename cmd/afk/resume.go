package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/homelab-0/agent-flow-kit/internal/cli"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/gitstat"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

const resumeUsage = `afk resume [run] [--auto] [--preview]
afk resume --list
afk resume --forget <run>

Continue from a private checkpoint in the current Git folder.
Without an ID, pick the latest checkpoint here. --preview checks the
checkout without starting an agent. --auto lets AFK choose another
eligible native plan. The composer waits for your next instruction.
--list shows saved turns here. --forget removes one private note.
Use /checkpoint to save once or enable session.checkpoints in Config.
`

type resumePlan struct {
	cp           checkpoint
	runs, digest string
	route        engine.Route
	current      gitstat.Checkout
}

func (p *resumePlan) changes() string {
	var changes []string
	old, now := p.cp.State, p.current
	if old.Ref != now.Ref {
		changes = append(changes, "branch")
	}
	if old.Head != now.Head {
		changes = append(changes, fmt.Sprintf("HEAD %.10s → %.10s", old.Head, now.Head))
	}
	if old.Index != now.Index {
		changes = append(changes, "staged changes")
	}
	if old.Work != now.Work {
		changes = append(changes, "working files")
	}
	return strings.Join(changes, ", ")
}

func (p *resumePlan) handoff() *tui.Handoff {
	return &tui.Handoff{Resume: true, To: p.route.Harness, Model: p.route.Model, FromRun: p.cp.Run, Task: p.cp.Task}
}

// Admission repeats both checks immediately before spawn. The user may
// have spent hours in the composer since accepting a changed checkout.
func (p *resumePlan) admit(_ context.Context, r engine.Route) error {
	if !nativePlan(r) || r.Harness != p.route.Harness || r.Model != p.route.Model {
		return errors.New("resume route changed or left the selected native plan")
	}
	rec, err := runrec.Get(p.runs, p.cp.Run)
	if err != nil || rec.Checkpoint != p.digest {
		return errors.New("checkpoint record changed")
	}
	if _, err = readCheckpoint(p.runs, rec); err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil || !config.SameFile(cwd, p.cp.Dir) {
		return errors.New("resume folder changed")
	}
	now, err := gitstat.Inspect(cwd)
	if err != nil || now != p.current {
		return errors.New("checkout changed again. Reopen afk resume " + p.cp.Run + " to review it")
	}
	return nil
}

type resumeEntry struct {
	run   runrec.Record
	saved time.Time
}

func resumeEntries(dir, cwd string) []resumeEntry {
	var entries []resumeEntry
	for _, r := range runrec.LoadAll(dir, time.Time{}) {
		if r.Checkpoint == "" || !checkpointSource(r) || !config.SameFile(r.Dir, cwd) {
			continue
		}
		st, err := os.Lstat(checkpointPath(dir, r))
		if err == nil && st.Mode().IsRegular() {
			entries = append(entries, resumeEntry{r, st.ModTime()})
		}
	}
	slices.SortStableFunc(entries, func(a, b resumeEntry) int { return b.saved.Compare(a.saved) })
	return entries
}

func prepareResume(dir, cwd, id string) (*resumePlan, error) {
	if id == "" {
		entries := resumeEntries(dir, cwd)
		if len(entries) == 0 {
			return nil, errors.New("no checkpoints in this folder. Use /checkpoint after a turn or enable session.checkpoints")
		}
		id = entries[0].run.ID
	}
	history, err := taskRecords(dir, id)
	if err != nil {
		return nil, err
	}
	r := history[len(history)-1]
	if !config.SameFile(r.Dir, cwd) {
		return nil, errors.New("open the original working folder to resume this run")
	}
	cp, err := readCheckpoint(dir, r)
	if err != nil {
		return nil, err
	}
	now, err := gitstat.Inspect(cwd)
	if err != nil {
		return nil, err
	}
	if now.Root != cp.State.Root {
		return nil, errors.New("the original checkout is unavailable")
	}
	return &resumePlan{cp: cp, runs: dir, digest: r.Checkpoint, route: r.Route, current: now}, nil
}

func resumeCmd(args []string, in *os.File, out, errs io.Writer) int {
	bad := func() int { fmt.Fprint(errs, resumeUsage); return 2 }
	fail := func(err error) int { fmt.Fprintln(errs, "afk resume:", tui.CleanOutput(err.Error())); return 1 }
	var id string
	var preview, auto, forget, list bool
	for _, a := range args {
		switch {
		case (a == "-h" || a == "--help") && len(args) == 1:
			fmt.Fprint(out, resumeUsage)
			return 0
		case a == "--list" && len(args) == 1:
			list = true
		case a == "--auto" && !auto:
			auto = true
		case a == "--preview" && !preview:
			preview = true
		case a == "--forget" && !forget:
			forget = true
		case strings.HasPrefix(a, "r-") && id == "":
			id = a
		default:
			return bad()
		}
	}
	if forget && (id == "" || auto || preview) {
		return bad()
	}
	dir, err := runrec.Dir()
	if err != nil {
		return fail(err)
	}
	if forget {
		r, err := runrec.Get(dir, id)
		if err != nil {
			return fail(err)
		}
		path := checkpointPath(dir, r)
		if path == "" {
			return fail(errors.New("no checkpoint for this turn"))
		}
		if err := os.Remove(path); err != nil {
			return fail(errors.New("cannot remove checkpoint or already removed"))
		}
		fmt.Fprintln(out, "Removed checkpoint", tui.CleanOutput(id))
		return 0
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fail(err)
	}
	if list {
		entries := resumeEntries(dir, cwd)
		if len(entries) == 0 {
			fmt.Fprintln(out, "No checkpoints here. Save a turn with /checkpoint.")
			return 0
		}
		fmt.Fprintln(out, "Resume here · newest first")
		for _, e := range entries {
			r := e.run
			fmt.Fprintf(out, "%s  %-10s  %-10s  %s\n", e.saved.Local().Format("Jan 02 15:04"), tui.CleanOutput(r.ID), tui.CleanOutput(r.Route.Harness), tui.CleanOutput(r.Title))
		}
		fmt.Fprintln(out, "Continue · afk resume <run>    Inspect · afk runs flight <run>")
		return 0
	}
	p, err := prepareResume(dir, cwd, id)
	if err != nil {
		return fail(err)
	}
	c := core.New()
	if auto {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		rc := &racer{c: c, repo: cwd}
		options := rc.adaptiveOptions(ctx, engine.RouteFlags{Repo: cwd}, raceOpts{Prompt: p.cp.Goal}, nil)
		for len(options) > 0 && !core.CanContinue(options[0].Harness) {
			options = options[1:]
		}
		if len(options) == 0 {
			return fail(errors.New("no eligible native conversation route"))
		}
		p.route = options[0]
	}
	fmt.Fprintf(out, "Resume %s · turn %d · %s\n", tui.CleanOutput(p.cp.Run), p.cp.Turns, tui.CleanOutput(tui.RouteLabel(p.route)))
	changed := p.changes()
	if changed == "" {
		fmt.Fprintln(out, "Checkout matches the checkpoint.")
	} else {
		fmt.Fprintln(out, "Changed since this turn ·", tui.CleanOutput(changed))
		fmt.Fprintln(out, "AFK will use the current files. No files will be restored.")
	}
	if preview {
		return 0
	}
	if in == nil || !term.IsTerminal(in.Fd()) || !term.IsTerminal(os.Stdout.Fd()) || termWidth() < 40 || strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return fail(errors.New("resume needs an interactive terminal at least 40 columns wide. Use --preview to inspect it"))
	}
	s, err := c.LoadSettings(cwd)
	if err != nil {
		return fail(err)
	}
	if !s.SessionFollow {
		return fail(errors.New("enable session.follow to continue a conversation"))
	}
	if changed != "" || p.route.Harness != p.cp.CLI {
		fmt.Fprintf(out, "Send the private note from %s to %s with your next prompt? Type yes to continue [no] ", tui.CleanOutput(p.cp.CLI), tui.CleanOutput(p.route.Harness))
		reply, err := bufio.NewReader(in).ReadString('\n')
		if err != nil || strings.TrimSpace(reply) != "yes" {
			fmt.Fprintln(out, "Resume cancelled.")
			return 0
		}
	}
	return interactiveFrom(c, cli.Args{}, termWidth(), p)
}
