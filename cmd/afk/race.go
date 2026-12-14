package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runevents"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/session"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

const raceUsage = `afk race — the same task on two routes from different vendors

  afk race [options] [--] "<prompt>"   run it on both, side by side
  afk race --adaptive --check "<cmd>" "<prompt>"   start with one plan
  afk race --consensus [--preview] --check "<cmd>" "<prompt>"
                                       use prior paired checks
  afk race keep <race> a|b|none        choose later: bring in one side's
                                       changes, or neither
  afk race diff <race> a|b             inspect a blind candidate's patch
  afk race review <race> [--json]      reopen a blind comparison
  afk race inbox [--json]              review pending blind pairs
  afk race compare <race> [--json | --diff]
                                       count matching changes or see A → B
  afk race reveal <race>               show routes after a blind decision

Options:
  --adaptive            blind review, starting one CLI. Offer another
                        plan only for a repeatable failing patch.
  --consensus           adaptive, prefer challengers that rescued failures
                        and skip those with repeated misses
  --preview             with --consensus, show both failure scenarios
                        without running the check or either agent
  --allow-second        preapprove one adaptive or consensus challenger
  --blind               randomize the sides and judge patches without
                        route labels. --check compares fresh copies twice.
  --learn               save verified outcomes and paired check history
  --check "<command>"   run this in each side's worktree once its CLI is
                        done ("go test ./..."), and show whether it passed
  --check-timeout <d>   how long the check may take (default 10m)
  --harness <cli>       race this CLI; give it twice to name both sides
  --task <kind>         the kind of task, as for afk --task
  --mode <mode>         the permission mode for both sides (default edits,
                        or the repo's own permissions.default when stricter;
                        in edits, a CLI that has no edits mode but has
                        auto, such as codex, runs in auto inside its
                        side's worktree)
  --keep a|b|none       choose now, without being asked
  --json                one JSON result, no questions

AFK picks the best route it has for the task, then the best one from a
different vendor (another model maker, on another plan). Each side starts
from your checkout's last commit in a git worktree of its own, on
afk/<run>, so your working copy is untouched until you choose. Both run
at the same time unless you use --adaptive. In adaptive mode the first
--harness goes first. Without a terminal or with --json, a second start
requires --allow-second. No patch or uncertain checks stop after one.

Keeping a side brings its changes in as uncommitted changes. Blind
review retains both patches for explicit cleanup with afk runs discard.
Standard races remove both worktrees. When changes don't apply, AFK
says which file and why and changes nothing. Keeping neither removes
both in standard races. The two run records save which side you kept.

A worktree keeps changes out of your working copy. It is not a sandbox:
the CLIs, and your check command, can still read and write anything you
can.
`

// raceOpts is what afk race was asked for.
type raceOpts struct {
	Prompt       string
	Check        string
	CheckTimeout time.Duration
	Harnesses    []string
	Task, Mode   string
	// ModeGiven is whether --mode was given; without it Mode is the
	// default, which the repository's permissions.default can tighten.
	ModeGiven             bool
	Keep                  string
	JSON                  bool
	Blind, Learn          bool
	Adaptive, AllowSecond bool
	Consensus, Preview    bool
	MaxStarts             int // nonzero only for autopilot
}

func parseRace(argv []string) (raceOpts, error) {
	return parseAttempts(argv, false)
}

func parseAttempts(argv []string, pilot bool) (raceOpts, error) {
	o := raceOpts{CheckTimeout: 10 * time.Minute, Mode: "edits"}
	var words []string
	value := func(i *int, name string) (string, error) {
		a := argv[*i]
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v, nil
		}
		// Never swallow an approval or routing flag as the preceding
		// option's value. In particular, losing --adaptive starts two CLIs.
		if *i+1 >= len(argv) || strings.HasPrefix(argv[*i+1], "-") {
			return "", fmt.Errorf("%s needs a value", name)
		}
		*i++
		return argv[*i], nil
	}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		name, _, _ := strings.Cut(a, "=")
		var v string
		var err error
		switch name {
		case "--":
			if a != "--" {
				return o, errors.New("use -- before the prompt")
			}
			words = append(words, argv[i+1:]...)
			i = len(argv)
			continue
		case "--blind", "--learn", "--adaptive", "--consensus", "--preview", "--allow-second", "--json":
			if name != a {
				return o, fmt.Errorf("%s takes no value", name)
			}
			switch name {
			case "--blind":
				o.Blind = true
			case "--learn":
				o.Learn = true
			case "--adaptive":
				o.Adaptive, o.Blind = true, true
			case "--consensus":
				o.Consensus, o.Adaptive, o.Blind = true, true, true
			case "--preview":
				o.Preview = true
			case "--allow-second":
				o.AllowSecond = true
			case "--json":
				o.JSON = true
			}
			continue
		case "--max-starts":
			if !pilot || o.MaxStarts != 0 {
				return o, errors.New("--max-starts is only valid once with autopilot")
			}
			v, err = value(&i, name)
			if err != nil || len(v) != 1 || v[0] < '1' || v[0] > '3' {
				return o, errors.New("--max-starts must be 1, 2 or 3")
			}
			o.MaxStarts = int(v[0] - '0')
			continue
		case "--check", "--check-timeout", "--harness", "--task", "--mode", "--keep", "-p", "--prompt":
			if v, err = value(&i, name); err != nil {
				return o, err
			}
		default:
			if strings.HasPrefix(a, "-") {
				return o, fmt.Errorf("unknown option %s", a)
			}
			words = append(words, a)
			continue
		}
		switch name {
		case "--check":
			if pilot && o.Check != "" {
				return o, errors.New("give --check only once")
			}
			o.Check = strings.TrimSpace(v)
			if o.Check == "" || strings.HasPrefix(o.Check, "-") {
				return o, errors.New("--check needs a command")
			}
		case "--check-timeout":
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return o, fmt.Errorf("--check-timeout %q is not a duration (90s, 10m)", v)
			}
			o.CheckTimeout = d
		case "--harness":
			if strings.TrimSpace(v) == "" {
				return o, errors.New("--harness needs a CLI name")
			}
			if len(o.Harnesses) == 2 {
				return o, errors.New("a race has two sides: --harness at most twice")
			}
			o.Harnesses = append(o.Harnesses, v)
		case "--task":
			o.Task = v
		case "--mode":
			if harness.ModeRank(v) < 0 {
				return o, fmt.Errorf("--mode %q is not a permission mode (read-only, ask, edits, auto or yolo)", v)
			}
			o.Mode, o.ModeGiven = v, true
		case "--keep":
			switch v {
			case "a", "b", "none":
			default:
				return o, fmt.Errorf("--keep is a, b or none, not %q", v)
			}
			o.Keep = v
		case "-p", "--prompt":
			words = append(words, v)
		}
	}
	o.Prompt = strings.TrimSpace(strings.Join(words, " "))
	if pilot {
		if o.Blind || o.AllowSecond || o.Keep != "" || len(o.Harnesses) > 1 || o.Learn && o.Preview {
			return o, errors.New("autopilot accepts one starter, no race or keep flags and no learning in preview")
		}
		if o.Check == "" || o.Prompt == "" || o.CheckTimeout > time.Hour {
			return o, errors.New("provide --check, a task and a check timeout of at most 1h")
		}
		if o.MaxStarts == 0 {
			o.MaxStarts = 1
		}
		// Use the native plan guard and frozen patch path, never the
		// standard race check in the agent's own working tree.
		o.Blind = true
		return o, nil
	}
	if o.Preview && (!o.Consensus || o.AllowSecond || o.Learn) {
		return o, errors.New("--preview requires --consensus without --learn or --allow-second")
	}
	if o.AllowSecond && !o.Adaptive {
		return o, errors.New("--allow-second requires --adaptive")
	}
	if o.Adaptive && o.Check == "" {
		return o, errors.New("--adaptive requires --check")
	}
	if o.Blind && o.Keep != "" {
		return o, errors.New("--blind requires a decision after review, omit --keep")
	}
	if o.Learn && (!o.Blind || o.Check == "") {
		return o, errors.New("--learn requires --blind and --check")
	}
	if len(o.Harnesses) == 2 && o.Harnesses[0] == o.Harnesses[1] {
		return o, fmt.Errorf("both sides are %s; a race needs two different CLIs", o.Harnesses[0])
	}
	return o, nil
}

// makerOf is who made the route's model, so that a race's two sides come
// from different vendors: the model family the router knows, else what
// the model's name says, else the CLI's vendor.
func makerOf(r engine.Route) string {
	m, _ := makerKnown(r)
	return m
}

// makerKnown is makerOf, and whether the model itself said who made it.
// When it didn't, the answer is the CLI's vendor, which is a guess for a
// CLI that runs several makers' models (Copilot, Cursor, OpenCode).
func makerKnown(r engine.Route) (string, bool) {
	if f, _ := r.Raw["model_family"].(string); f != "" && !strings.HasPrefix(f, "local") {
		return f, true
	}
	for _, m := range []string{r.CanonicalModel, r.Model} {
		if f := router.FamilyOf(m); f != "" {
			return f, true
		}
	}
	if man, ok := harness.ManifestFor(r.Harness); ok && man.Vendor != "" {
		return strings.ToLower(man.Vendor), false
	}
	return r.Harness, false
}

// onPlan says the route is a CLI on its own sign-in: a race is between
// plans, and a gateway or local route is pinned some other way.
func onPlan(r engine.Route) bool {
	return r.Harness != "" && r.LaunchClass != router.LocalLaunch && r.EntitlementPool != router.LocalPool && r.EntitlementPool != "litellm-local"
}

// pickRace chooses the two sides: the best route for the task, then the
// best one from another vendor on another plan. Named CLIs take their
// best route each.
func pickRace(ctx context.Context, c *core.Core, f engine.RouteFlags, prompt string, named []string) ([2]engine.Route, error) {
	return eligibleRace(ctx, c, f, prompt, named, onPlan)
}

func eligibleRace(ctx context.Context, c *core.Core, f engine.RouteFlags, prompt string, named []string, eligible func(engine.Route) bool) ([2]engine.Route, error) {
	var sides [2]engine.Route
	// Each side is a CLI on its own plan: a CLI named takes its best plan
	// route, even when a gateway it can reach scores higher.
	f.OwnSignIn = true
	best := func(h string) (engine.Route, error) {
		g := f
		g.Harness = h
		ex, err := c.Explain(ctx, g, prompt)
		if err != nil {
			return engine.Route{}, fmt.Errorf("%s: %w", h, err)
		}
		return ex.Choice, nil
	}
	differs := func(a, b engine.Route) bool {
		if a.Harness == b.Harness || makerOf(a) == makerOf(b) {
			return false
		}
		return a.EntitlementPool == "" || a.EntitlementPool != b.EntitlementPool
	}
	planned := func(h string) (engine.Route, error) {
		r, err := best(h)
		if err == nil && !eligible(r) {
			err = fmt.Errorf("%s's best route for this task is not on its own plan (%s); a race is between CLIs on their own sign-ins", h, routeName(r))
		}
		return r, err
	}
	if len(named) == 2 {
		for i, h := range named {
			r, err := planned(h)
			if err != nil {
				return sides, err
			}
			sides[i] = r
		}
		if m := makerOf(sides[0]); m == makerOf(sides[1]) {
			return sides, fmt.Errorf("%s and %s would both run %s models; a race needs two vendors", named[0], named[1], m)
		}
		if sides[0].EntitlementPool != "" && sides[0].EntitlementPool == sides[1].EntitlementPool {
			return sides, fmt.Errorf("%s and %s draw on the same plan (%s); a race runs one session on each of two plans", named[0], named[1], sides[0].EntitlementPool)
		}
		return sides, nil
	}
	ex, err := c.Explain(ctx, f, prompt)
	if err != nil {
		return sides, err
	}
	var rows []engine.Route
	for _, r := range ex.ByHarness {
		if eligible(r) {
			rows = append(rows, r)
		}
	}
	if len(named) == 1 {
		a, err := planned(named[0])
		if err != nil {
			return sides, err
		}
		rows = append([]engine.Route{a}, rows...)
	}
	if len(rows) == 0 {
		return sides, errors.New("no CLI on its own plan can take this task here")
	}
	sides[0] = rows[0]
	for _, r := range rows[1:] {
		if differs(sides[0], r) {
			sides[1] = r
			return sides, nil
		}
	}
	return sides, fmt.Errorf("only %s (%s) can take this task here; a race needs a CLI from another vendor, on its own plan", sides[0].Harness, makerOf(sides[0]))
}

// raceCheck is the check command's result in one side's worktree.
type raceCheck struct {
	Passed   bool   `json:"passed"`
	Exit     int    `json:"exit"`
	TimedOut bool   `json:"timed_out,omitempty"`
	Error    string `json:"error,omitempty"`
	// Output is the end of what it printed.
	Output string `json:"output"`
	// Wrote includes every net change made by the check, including
	// rewrites and removals of files the CLI touched.
	Wrote []string `json:"wrote,omitempty"`
}

// raceSide is one side of a race, as it ended.
type raceSide struct {
	Side    string       `json:"side"`
	Route   engine.Route `json:"route"`
	Run     string       `json:"run,omitempty"`
	Branch  string       `json:"branch,omitempty"`
	OK      bool         `json:"ok"`
	Exit    int          `json:"exit"`
	Error   string       `json:"error,omitempty"`
	Output  string       `json:"output"`
	Seconds int64        `json:"seconds"`
	// Files is nil when what the side changed couldn't be read.
	Files []string   `json:"files"`
	Patch string     `json:"patch,omitempty"`
	Check *raceCheck `json:"check,omitempty"`

	tree        *worktree.Tree
	record      bool
	rec         runrec.Record
	blind       bool
	launched    bool
	verdict     string
	trial       *runrec.Proof
	beforeStart func(context.Context) error
}

// race is a race as it ended.
type race struct {
	ID        string      `json:"race,omitempty"`
	Sides     []*raceSide `json:"sides"`
	Kept      string      `json:"kept,omitempty"`
	adaptive  bool
	consensus *runrec.Consensus
}

// racer runs a race from the checkout at repo.
type racer struct {
	c    *core.Core
	repo string
	root string // worktrees
	runs string // run records; "" keeps none
	// note gets the lines said while the sides work.
	note func(string)
	// release, when set, is called once the sides are done; from then on
	// ctrl+c arrives on sigs (nil in tests).
	release func()
	sigs    chan os.Signal
	// shell runs a check command (tests); nil runs it with sh -c.
	shell func(ctx context.Context, dir, command string) ([]byte, int, error)
}

func (rc *racer) say(format string, a ...any) {
	if rc.note != nil {
		rc.note(fmt.Sprintf(format, a...))
	}
}

// run runs both sides at once and settles their worktrees.
func (rc *racer) run(ctx context.Context, o raceOpts, sides [2]engine.Route) (*race, error) {
	rs := &race{}
	// Both worktrees exist before either CLI starts, so a race never runs
	// one side alone because the other had nowhere to work.
	// A race is kept by its two records together: with only one, a choice
	// made later would know one side. So both ids are reserved, or neither
	// side keeps a record, before any worktree takes an id.
	var ids [2]string
	if rc.runs != "" {
		for i := range ids {
			if rid, err := runrec.Reserve(rc.runs); err == nil {
				ids[i] = rid
			}
		}
		if ids[0] == "" || ids[1] == "" {
			for i, id := range ids {
				if id != "" {
					_ = os.Remove(filepath.Join(rc.runs, id+".json"))
					ids[i] = ""
				}
			}
			rc.say("the runs' records couldn't be saved, so choose before afk race ends")
		}
	}
	if o.Blind && ids[0] == "" {
		return nil, errors.New("blind review needs two saved run records")
	}
	for i, r := range sides {
		s := &raceSide{Side: string(rune('a' + i)), Route: r, blind: o.Blind}
		id := ids[i]
		s.record = id != ""
		if id == "" {
			id = worktree.NewID()
		}
		t, err := worktree.Create(ctx, rc.root, rc.repo, id, "race")
		if err != nil {
			if s.record {
				_ = os.Remove(filepath.Join(rc.runs, id+".json"))
			}
			if i == 0 && ids[1] != "" {
				_ = os.Remove(filepath.Join(rc.runs, ids[1]+".json"))
			}
			rc.abandon(rs)
			switch {
			case errors.Is(err, worktree.ErrNotRepo):
				return nil, errors.New("a race runs in git worktrees, and this folder is not in a git checkout")
			case errors.Is(err, worktree.ErrNoCommit):
				return nil, errors.New("a race starts both sides from your last commit, and this checkout has none yet")
			case errors.Is(err, worktree.ErrNotCommitted):
				return nil, errors.New("this folder isn't in the checkout's last commit, so the worktrees wouldn't have it; commit it first")
			}
			if ctx.Err() != nil {
				return nil, errInterrupted
			}
			return nil, fmt.Errorf("no worktree for side %s: %v", s.Side, err)
		}
		s.Run, s.tree = id, &t
		rs.Sides = append(rs.Sides, s)
	}
	a, b := rs.Sides[0].tree, rs.Sides[1].tree
	if a.Base != b.Base || a.Repo != b.Repo || a.Sub != b.Sub {
		rc.abandon(rs)
		return nil, errors.New("checkout changed between race worktrees, neither CLI was started")
	}
	if rs.Sides[0].record {
		rs.ID = rs.Sides[0].Run
	}
	var wg sync.WaitGroup
	for _, s := range rs.Sides {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rc.runSide(ctx, o, s)
		}()
	}
	wg.Wait()
	if o.Blind {
		for _, s := range rs.Sides {
			judgePatch(ctx, o, s)
		}
	}
	for _, s := range rs.Sides {
		rc.save(rs, s)
	}
	if rs.ID != "" && (!rs.Sides[0].record || !rs.Sides[1].record) {
		for _, s := range rs.Sides {
			if s.record {
				_ = os.Remove(filepath.Join(rc.runs, s.Run+".json"))
				_ = os.Remove(runevents.Path(eventsDir(), s.Run))
				s.record = false
			}
		}
		rs.ID = ""
		if o.Blind {
			return nil, errors.New("could not save blind race, retained patches are listed by afk worktrees")
		}
		rc.say("the runs' records couldn't be saved, so choose before afk race ends")
	}
	return rs, nil
}

// errInterrupted is a race stopped before either side started.
var errInterrupted = errors.New("interrupted")

// abandon settles the worktrees made so far, before anything ran in them.
func (rc *racer) abandon(rs *race) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, s := range rs.Sides {
		_, _, _ = worktree.Settle(ctx, rc.root, s.tree)
		if s.record {
			// Only release our empty reservation. Never delete a
			// populated record if state changed while waiting.
			path := filepath.Join(rc.runs, s.Run+".json")
			if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() == 0 {
				_ = os.Remove(path)
			}
		}
	}
}

func (rc *racer) runSide(ctx context.Context, o raceOpts, s *raceSide) {
	t := s.tree
	// Whatever happens, even a panic, the worktree is settled.
	settled := false
	settle := func() {
		if settled {
			return
		}
		settled = true
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		kept, files, err := worktree.Settle(sctx, rc.root, t)
		switch {
		case !kept:
			// Nothing changed; a removal that failed leaves a worktree
			// afk worktrees still lists.
			s.Files, s.tree = []string{}, nil
			if err != nil {
				rc.say("side %s changed nothing, but its worktree wasn't removed: %v", s.Side, err)
			}
		case err != nil && files == nil:
			s.Branch = t.Branch
			rc.say("side %s: what it changed couldn't be read: %v", s.Side, err)
		default:
			s.Branch, s.Files = t.Branch, files
			if err != nil {
				rc.say("side %s: %v", s.Side, err)
			}
		}
	}
	defer settle()

	c := rc.c.In(t.Dir())
	c.NoTerminal = true
	// The worktree is as trusted as the checkout it was made from.
	c.TrustDir = rc.repo
	c.OwnWorktree = true
	f := engine.RouteFlags{Repo: t.Dir(), Perm: o.Mode, PermIsDefault: !o.ModeGiven, Task: o.Task, Harness: s.Route.Harness, Model: s.Route.Model, Effort: pinnable(s.Route.Effort), NotYourPin: true}
	var evs *runevents.Writer
	if s.record {
		evs = openRunEvents(t.Run, "race")
		// A side that panics closes its file all the same.
		defer evs.Close()
	}
	req := core.PrintRequest{Where: "race", Flags: f, Prompt: o.Prompt, Started: eventsStarted(evs, nil), Events: eventsOf(evs, nil)}
	var usage session.Log
	if o.MaxStarts > 0 {
		req.Events = eventsOf(evs, func(_ engine.Route, e session.Event) {
			if e.Kind == session.Ctx || e.Kind == session.Compacted {
				usage.Add(e)
			}
		})
	}
	if o.Blind {
		req.Flags.OwnSignIn = true
		plan := blindPlan(s.Route)
		req.BeforeAttempt = func(ctx context.Context, r engine.Route) error {
			if err := plan(ctx, r); err != nil {
				return err
			}
			if s.beforeStart != nil {
				return s.beforeStart(ctx)
			}
			return nil
		}
	}
	label := s.Side + " " + s.Route.Harness
	started := time.Now()
	res, err := c.Print(ctx, req, func(line string) { rc.say("%s: %s", label, line) })
	s.launched = res.Launched
	ended := time.Now()
	s.Seconds = int64(ended.Sub(started).Round(time.Second) / time.Second)
	switch {
	case err != nil:
		evs.End(runevents.Failed, core.ExitCode(err), err.Error())
	case res.Interrupted:
		evs.End(runevents.Stopped, res.Exit, "")
	default:
		endRunEvents(evs, res.OK, false, res.Exit, res.ErrorText)
	}
	switch {
	case err != nil:
		s.Exit, s.Error = core.ExitCode(err), err.Error()
	case res.Interrupted:
		s.Exit, s.Error = res.Exit, "stopped"
	default:
		s.OK, s.Exit, s.Output = res.OK, res.Exit, tui.CleanOutput(res.Output)
		if !res.OK {
			s.Error = strings.TrimSpace(res.Error)
		}
		// A pinned run reports the pin; the route the race picked says
		// more (its plan, the task), so it stays when it is what ran.
		if res.Route.Harness != "" && (res.Route.Harness != s.Route.Harness || res.Route.Model != s.Route.Model) {
			s.Route = res.Route
		}
	}
	if s.OK {
		rc.say("%s finished in %s", label, (time.Duration(s.Seconds) * time.Second).String())
	} else {
		rc.say("%s failed in %s (exit %d)", label, (time.Duration(s.Seconds) * time.Second).String(), s.Exit)
	}
	if !o.Blind && o.Check != "" && ctx.Err() == nil {
		s.Check = rc.check(ctx, t, o)
		pass := "passed"
		if !s.Check.Passed {
			pass = fmt.Sprintf("failed (exit %d)", s.Check.Exit)
		}
		if s.Check.Error != "" {
			pass = s.Check.Error
		}
		rc.say("%s: the check %s", label, pass)
	}
	settle()
	if s.tree != nil && !o.Blind {
		pctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		var b bytes.Buffer
		if err := worktree.Patch(pctx, *s.tree, &b); err == nil {
			s.Patch = b.String()
		}
		cancel()
	}
	s.rec = runrec.Record{
		ID: s.Run, Where: "race", Route: s.Route.Redacted(), Exit: s.Exit, Session: res.Session, Worktree: s.Branch,
		StartedAt: runrec.Stamp(started), EndedAt: runrec.Stamp(ended), DurationS: s.Seconds,
		PromptHash: runrec.HashPrompt(o.Prompt), Title: runTitle(rc.c, rc.repo, o.Prompt),
	}
	if o.MaxStarts > 0 && s.launched {
		cx, comp, _ := turnContext(c.Home, c.Getenv, s.Route, res.Session, &usage)
		s.rec.Context = recordContext(cx, comp)
	}
	if s.Files != nil {
		n := len(s.Files)
		s.rec.FilesChanged = &n
	}
	if s.tree != nil {
		s.rec.Dir = s.tree.Dir()
		if o.Blind {
			pctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if c, err := worktree.Capture(pctx, *s.tree); err == nil {
				s.rec.Patch, s.rec.Base = c.Digest(), s.tree.Base
				c.Close()
			}
		}
		if s.OK && s.Patch != "" && (s.Check == nil || s.Check.reliable()) {
			s.rec.Patch, s.rec.Base = fmt.Sprintf("%x", sha256.Sum256([]byte(s.Patch))), s.tree.Base
		}
	}
}

func (ch *raceCheck) reliable() bool {
	return ch.Error == "" && ch.Exit >= 0 && ch.Exit < 126 && len(ch.Wrote) == 0
}

// check runs the check command in the side's worktree, and says which
// files it changed beyond what the CLI did.
func (rc *racer) check(ctx context.Context, t *worktree.Tree, o raceOpts) *raceCheck {
	before, berr := worktree.Mark(ctx, *t)
	cctx, cancel := context.WithTimeout(ctx, o.CheckTimeout)
	defer cancel()
	shell := rc.shell
	if shell == nil {
		shell = runShell
	}
	out, exit, err := shell(cctx, t.Dir(), o.Check)
	ch := &raceCheck{Exit: exit, Output: tail(string(out), 4096)}
	switch {
	case ctx.Err() != nil:
		ch.Error = "the check was stopped"
	case cctx.Err() == context.DeadlineExceeded:
		ch.TimedOut, ch.Error = true, "the check ran past "+o.CheckTimeout.String()+" and was stopped"
	case err != nil:
		ch.Error = "the check couldn't start: " + err.Error()
	case exit < 0:
		ch.Error = "the check was killed by a signal"
	default:
		ch.Passed = exit == 0
	}
	if berr == nil {
		ch.Wrote, berr = worktree.ChangesSince(ctx, *t, before)
	}
	if berr != nil && ch.Error == "" {
		ch.Passed = false
		ch.Error = "could not establish which files the check changed"
	}
	return ch
}

// runShell runs command with the platform's shell in dir, stdin closed.
// err is set only when it could not be started.
func runShell(ctx context.Context, dir, command string) ([]byte, int, error) {
	// The output goes to a file, not a pipe, so a child the check leaves
	// behind holding it doesn't keep afk waiting.
	f, err := os.CreateTemp("", "afk-check-")
	if err != nil {
		return nil, -1, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	cmd := shellCommand(ctx, command)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Start(); err != nil {
		return nil, -1, err
	}
	err = cmd.Wait()
	// What the check started and left behind (a watcher, the test
	// binaries of a stopped go test) goes with it.
	afterCheck(cmd)
	// Read one extra byte so tail can mark a truncated prefix. Keep
	// memory bounded even when the check printed a very large log.
	var out []byte
	if info, statErr := f.Stat(); statErr == nil {
		const keep = 4097
		out, _ = io.ReadAll(io.NewSectionReader(f, max(0, info.Size()-keep), keep))
	}
	if cmd.ProcessState != nil && (err == nil || errors.As(err, new(*exec.ExitError))) {
		return out, cmd.ProcessState.ExitCode(), nil
	}
	return out, -1, err
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + strings.ToValidUTF8(s[len(s)-n:], "")
}

func (rs *race) link(s *raceSide) {
	other := ""
	for _, o := range rs.Sides {
		if o != s && o.record {
			other = o.Run
		}
	}
	s.rec.Race = &runrec.Race{ID: rs.ID, Side: s.Side, Other: other, Blind: s.blind, Verdict: s.verdict}
	s.rec.Race.Trial, s.rec.Race.Consensus = s.trial, rs.consensus
	if s.Check != nil && s.Check.reliable() {
		e := s.Check.Exit
		s.rec.Race.Check = &e
	}
}

// save writes a side's run record, with the race it was part of.
func (rc *racer) save(rs *race, s *raceSide) {
	if !s.record {
		return
	}
	rs.link(s)
	if _, err := runrec.Write(rc.runs, s.rec); err != nil {
		rc.say("side %s's run record couldn't be saved: %v", s.Side, err)
		_ = os.Remove(filepath.Join(rc.runs, s.Run+".json"))
		_ = os.Remove(runevents.Path(eventsDir(), s.Run))
		s.record = false
	}
}

// keep brings in the chosen side's changes ("a", "b") or neither
// ("none"), cleans up standard races, and records the choice. The side's
// changes go in all or none; when they don't apply, nothing is changed,
// nothing is removed and the choice is not recorded.
func keep(ctx context.Context, root, runs string, sides []*raceSide, choice string) (applied []string, warn []string, err error) {
	// A terminal and a later "race keep" can both have loaded the same
	// undecided pair. Serialize the re-read, application and decision.
	if runs != "" && len(sides) > 0 && sides[0].Run != "" {
		lock, err := statefile.FileLock(runs, filepath.Join(runs, sides[0].Run+".json"))
		if err != nil {
			return nil, nil, err
		}
		defer lock.Release()
		if sides[0].blind {
			current, err := raceSides(runs, sides[0].Run)
			if err != nil {
				return nil, nil, err
			}
			for i, s := range current {
				if !s.blind || s.Run != sides[i].Run || s.rec.Patch != sides[i].rec.Patch {
					return nil, nil, errors.New("blind race records changed")
				}
			}
		}
	}
	if runs != "" {
		for _, s := range sides {
			if s.Run == "" {
				continue
			}
			if rec, err := runrec.Get(runs, s.Run); err == nil && rec.Race != nil && rec.Race.Kept != nil {
				return nil, nil, errors.New("this race was already settled (with afk race keep?)")
			}
		}
	}
	var chosen *raceSide
	if choice != "none" {
		for _, s := range sides {
			if s.Side == choice {
				chosen = s
			}
		}
		if chosen == nil {
			return nil, nil, fmt.Errorf("this race has no side %s", choice)
		}
	}
	tree := func(s *raceSide) (*worktree.Tree, error) {
		if s.Run == "" || s.blind && s.Branch == "" {
			return nil, nil
		}
		t, err := worktree.Load(root, s.Run)
		if errors.Is(err, worktree.ErrNoWorktree) {
			if s.Branch != "" {
				return nil, fmt.Errorf("side %s's worktree (%s) is gone: were its changes applied or discarded with afk runs?", s.Side, s.Branch)
			}
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if t.Where != "race" {
			return nil, fmt.Errorf("%s's worktree wasn't made by a race; leaving it alone", s.Run)
		}
		return &t, nil
	}
	if len(sides) > 0 && sides[0].blind {
		applied, err = applyBlind(ctx, root, sides, chosen)
		if err != nil {
			return nil, nil, err
		}
	} else if chosen != nil {
		t, err := tree(chosen)
		if err != nil {
			return nil, nil, err
		}
		// A side with no branch changed nothing: there is nothing to bring
		// in, only a worktree whose removal failed to remove now.
		if t != nil && chosen.Branch != "" {
			applied, err = worktree.Apply(ctx, *t)
			if err != nil {
				return nil, nil, err
			}
		}
	}
	for _, s := range sides {
		// The decision lock excludes other keep commands, not editors.
		// A blind review must never force-delete an intervening edit.
		if s.blind {
			continue
		}
		t, err := tree(s)
		if err == nil && t != nil {
			err = worktree.Discard(ctx, root, *t)
		}
		if err != nil {
			warn = append(warn, fmt.Sprintf("side %s's worktree wasn't removed: %v", s.Side, err))
		}
	}
	for _, s := range sides {
		if runs == "" || s.Run == "" {
			continue
		}
		rec, err := runrec.Get(runs, s.Run)
		if err != nil || rec.Race == nil {
			continue
		}
		k := chosen == s
		rec.Race.Kept = &k
		if _, err := runrec.Write(runs, rec); err != nil {
			warn = append(warn, fmt.Sprintf("side %s's run record wasn't updated: %v", s.Side, err))
		}
	}
	return applied, warn, nil
}

func raceCmd(argv []string, stdin *os.File, stdout, stderr io.Writer) int {
	if len(argv) > 0 {
		switch argv[0] {
		case "-h", "--help", "help":
			fmt.Fprint(stdout, raceUsage)
			return 0
		case "keep":
			return raceKeepCmd(argv[1:], stdout, stderr)
		case "inbox":
			return raceInboxCmd(argv[1:], stdin, stdout, stderr)
		case "compare":
			return raceCompareCmd(argv[1:], stdout, stderr)
		case "diff", "reveal", "review":
			return raceReviewCmd(argv, stdout, stderr)
		}
	}
	o, err := parseRace(argv)
	if err != nil {
		fmt.Fprintln(stderr, "afk race:", err)
		return 2
	}
	if o.Prompt == "" {
		fmt.Fprintln(stderr, "afk race: needs a prompt (afk race --help)")
		return 2
	}
	c := core.New()
	s, err := c.LoadSettings(c.Cwd)
	if err != nil {
		fmt.Fprintln(stderr, "afk race:", err)
		return 1
	}
	for _, w := range s.Warnings {
		if !o.Blind {
			fmt.Fprintln(stderr, "afk: warning:", w)
		}
	}
	runs, err := runrec.Dir()
	if err != nil {
		fmt.Fprintln(stderr, "afk race: the runs won't be saved:", err)
		runs = ""
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ask := o.Keep == "" && !o.JSON && term.IsTerminal(stdin.Fd()) && isTerminal(stdout)
	rc := &racer{c: c, repo: c.Cwd, root: worktreeRoot(), runs: runs, sigs: make(chan os.Signal, 1)}
	rc.release = func() {
		signal.Notify(rc.sigs, os.Interrupt, syscall.SIGTERM)
		stop()
	}
	return rc.main(ctx, o, bufio.NewReader(stdin), ask, stdout, stderr)
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(f.Fd())
}

func (rc *racer) parallel(ctx context.Context, o raceOpts, f engine.RouteFlags, stderr io.Writer) (*race, int) {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	eligible := onPlan
	if o.Blind {
		eligible = nativePlan
	}
	sides, err := eligibleRace(pctx, rc.c, f, o.Prompt, o.Harnesses, eligible)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			fmt.Fprintln(stderr, "afk race: interrupted")
			return nil, 130
		}
		if o.Blind {
			fmt.Fprintln(stderr, "afk race: could not select two eligible plans for a blind race. Check afk status.")
		} else {
			fmt.Fprintln(stderr, "afk race:", err)
		}
		code := core.ExitCode(err)
		if code == 0 || code == 5 {
			code = 1
		}
		return nil, code
	}
	if o.Blind {
		if err := shuffleRace(&sides); err != nil {
			fmt.Fprintln(stderr, err)
			return nil, 1
		}
		fmt.Fprintln(stderr, "Blind race on two plans. Edits may use auto in isolated worktrees. Ctrl+C stops both.")
	}
	for i, r := range sides {
		rc.say("%c  %s", 'a'+i, routeName(r))
	}
	rc.say("Both are working, each in a worktree of its own. ctrl+c stops both.")
	rs, err := rc.run(ctx, o, sides)
	if err != nil {
		fmt.Fprintln(stderr, "afk race:", err)
		if errors.Is(err, errInterrupted) {
			return nil, 130
		}
		return nil, 1
	}
	return rs, 0
}

// main runs the race, shows it, and keeps what you choose.
func (rc *racer) main(ctx context.Context, o raceOpts, in *bufio.Reader, ask bool, stdout, stderr io.Writer) int {
	var mu sync.Mutex
	rc.note = func(line string) {
		if o.Blind {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintln(stderr, line)
	}
	f := engine.RouteFlags{Repo: rc.repo, Perm: o.Mode, PermIsDefault: !o.ModeGiven, Task: o.Task, NotYourPin: true}
	var rs *race
	var code int
	if o.Adaptive {
		rs, code = rc.adaptive(ctx, o, f, in, ask && !o.JSON, stdout, stderr)
	} else {
		rs, code = rc.parallel(ctx, o, f, stderr)
	}
	if rs == nil {
		return code
	}
	interrupted := ctx.Err() != nil
	// The sides are done: from here ctrl+c at the question ends afk race,
	// and both worktrees wait for afk race keep. In the pager, or while a
	// side is kept, it is left to them.
	if rc.release != nil {
		rc.release()
	}
	if o.Keep != "" && !interrupted {
		rs.Kept = o.Keep
	}
	if rs.Kept != "" {
		kctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		applied, warn, err := keep(kctx, rc.root, rc.runs, rs.Sides, rs.Kept)
		cancel()
		for _, w := range warn {
			fmt.Fprintln(stderr, "afk race:", w)
		}
		if err != nil {
			rs.Kept = ""
			if o.JSON {
				printJSON(stdout, stderr, rs)
			} else {
				rc.show(stdout, rs)
			}
			fmt.Fprintf(stderr, "afk race: side %s not kept: %v\n", o.Keep, err)
			if !o.JSON {
				fmt.Fprintln(stdout, "\n"+later(rs))
			}
			return 1
		}
		if o.JSON {
			if code := printJSON(stdout, stderr, rs); code != 0 {
				return code
			}
			return raceExit(rs)
		}
		rc.show(stdout, rs)
		keptLine(stdout, rs.Kept, applied, rc.repo)
		return raceExit(rs)
	}
	if o.JSON {
		if o.Blind {
			if code := printJSON(stdout, stderr, ballot(rs)); code != 0 {
				return code
			}
			if interrupted {
				return 130
			}
			return raceExit(rs)
		}
		if code := printJSON(stdout, stderr, rs); code != 0 {
			return code
		}
		if interrupted {
			return 130
		}
		return raceExit(rs)
	}
	if o.Blind {
		showBallot(stdout, rs)
	} else {
		rc.show(stdout, rs)
	}
	if interrupted {
		fmt.Fprintln(stdout, "\nStopped.", later(rs))
		return 130
	}
	if !ask {
		fmt.Fprintln(stdout, "\n"+later(rs))
		return raceExit(rs)
	}
	type answer struct {
		line string
		err  error
	}
	for {
		// A ctrl+c in the pager, or while a side was kept, was for that.
		drain(rc.sigs)
		fmt.Fprint(stdout, "\nKeep a, b or none? (d a or d b shows a side's diff; enter decides later) ")
		// Read one answer at a time. Reading ahead steals input from
		// the diff pager and leaves a blocked reader after a decision.
		answers := make(chan answer, 1)
		go func() {
			line, err := in.ReadString('\n')
			answers <- answer{line, err}
		}()
		var a answer
		select {
		case a = <-answers:
		case <-rc.sigs:
			fmt.Fprintln(stdout, "\n"+later(rs))
			return 130
		}
		line, err := strings.TrimSpace(a.line), a.err
		if line == "" {
			fmt.Fprintln(stdout, "\n"+later(rs))
			return raceExit(rs)
		}
		if side, ok := strings.CutPrefix(line, "d "); ok {
			rc.diff(stdout, stderr, rs, strings.TrimSpace(side))
			continue
		}
		switch line {
		case "a", "b", "none", "n", "neither":
		default:
			fmt.Fprintf(stdout, "%q is not a, b, none or d a/d b.\n", line)
			if err != nil {
				return raceExit(rs)
			}
			continue
		}
		if line == "n" || line == "neither" {
			line = "none"
		}
		kctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		applied, warn, kerr := keep(kctx, rc.root, rc.runs, rs.Sides, line)
		cancel()
		for _, w := range warn {
			fmt.Fprintln(stderr, "afk race:", w)
		}
		if kerr != nil {
			fmt.Fprintf(stdout, "Side %s not kept: %v\n", line, kerr)
			continue
		}
		if o.Blind {
			blindDecision(stdout, line, applied, rs.Sides)
		} else {
			keptLine(stdout, line, applied, rc.repo)
		}
		return raceExit(rs)
	}
}

func drain(c chan os.Signal) {
	for {
		select {
		case <-c:
		default:
			return
		}
	}
}

func raceExit(rs *race) int {
	code := 5
	for _, s := range rs.Sides {
		if s.OK {
			if !rs.adaptive || s.verdict == "improved" || s.verdict == "already-passing" {
				return 0
			}
			code = 1
		}
	}
	return code
}

func keptLine(w io.Writer, choice string, applied []string, repo string) {
	switch {
	case choice == "none":
		fmt.Fprintln(w, "Kept neither; both worktrees are removed and your working copy is as it was.")
	case len(applied) == 0:
		fmt.Fprintf(w, "Kept side %s. It changed no files, so there was nothing to bring in.\n", choice)
	default:
		fmt.Fprintf(w, "Kept side %s: %s brought into %s, uncommitted. Both worktrees are removed.\n", choice, files(len(applied)), repo)
	}
}

func files(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// later is how to choose after afk race has ended.
func later(rs *race) string {
	if rs.ID == "" {
		return "Neither side's changes are in your working copy. afk worktrees lists what waits; afk runs apply or discard acts on one."
	}
	return "Neither side's changes are in your working copy. afk race keep " + rs.ID + " a|b|none chooses; until then both wait in their worktrees."
}

func routeName(r engine.Route) string {
	s := r.Harness
	if r.Model != "" {
		s += " / " + r.Model
	}
	if r.Effort != "" {
		s += " (" + r.Effort + ")"
	}
	return s
}

// show writes both sides: route, time, exit, files changed, the check and
// the start of the answer.
func (rc *racer) show(w io.Writer, rs *race) {
	if rs.ID != "" {
		fmt.Fprintf(w, "Race %s\n", rs.ID)
	}
	for _, s := range rs.Sides {
		fmt.Fprintf(w, "\n%s  %s\n", s.Side, routeName(s.Route))
		state := "finished"
		if !s.OK {
			state = fmt.Sprintf("failed (exit %d)", s.Exit)
			if s.Error != "" {
				state += ": " + cutLine(s.Error, 160)
			}
		}
		fmt.Fprintf(w, "   %s, %s\n", (time.Duration(s.Seconds) * time.Second).String(), state)
		switch {
		case s.Files == nil:
			fmt.Fprintln(w, "   files changed: unknown (afk runs diff "+s.Run+" shows them)")
		case len(s.Files) == 0:
			fmt.Fprintln(w, "   no files changed")
		default:
			list := s.Files
			more := ""
			if len(list) > 6 {
				more = fmt.Sprintf(" and %d more", len(list)-6)
				list = list[:6]
			}
			fmt.Fprintf(w, "   %s changed: %s%s\n", files(len(s.Files)), strings.Join(list, ", "), more)
		}
		if ch := s.Check; ch != nil {
			switch {
			case ch.Error != "":
				fmt.Fprintln(w, "   check:", ch.Error)
			case ch.Passed:
				fmt.Fprintln(w, "   check passed")
			default:
				fmt.Fprintf(w, "   check failed (exit %d): %s\n", ch.Exit, cutLine(tailLines(ch.Output, 3), 200))
			}
			if len(ch.Wrote) > 0 {
				fmt.Fprintf(w, "   the check itself changed %s (including any rewrites or removals)\n", strings.Join(ch.Wrote, ", "))
			}
		}
		if s.Output != "" {
			for _, l := range strings.Split(headLines(s.Output, 6), "\n") {
				fmt.Fprintln(w, "   │ "+l)
			}
		}
	}
}

func headLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = append(lines[:n], "…")
	}
	return strings.Join(lines, "\n")
}

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " ")
}

func (rc *racer) diff(stdout, stderr io.Writer, rs *race, side string) {
	if rs.Sides[0].blind {
		if err := blindDiff(stdout, rc.root, rs.Sides, side); err != nil {
			fmt.Fprintln(stderr, err)
		}
		return
	}
	for _, s := range rs.Sides {
		if s.Side != side {
			continue
		}
		if s.tree == nil {
			fmt.Fprintf(stdout, "Side %s changed no files.\n", side)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := pageOut(stdout, func(w io.Writer) error { return worktree.Patch(ctx, *s.tree, w) }); err != nil {
			fmt.Fprintln(stderr, "afk race:", err)
		}
		return
	}
	fmt.Fprintf(stdout, "There is no side %q; the sides are a and b.\n", side)
}

// raceKeepCmd is afk race keep <race> a|b|none.
func raceKeepCmd(argv []string, stdout, stderr io.Writer) int {
	if len(argv) != 2 {
		fmt.Fprintln(stderr, "afk race keep: needs the race and a, b or none (afk race keep r-1a2b a)")
		return 2
	}
	id, choice := argv[0], argv[1]
	if choice != "a" && choice != "b" && choice != "none" {
		fmt.Fprintf(stderr, "afk race keep: %q is not a, b or none\n", choice)
		return 2
	}
	runs, err := runrec.Dir()
	if err != nil {
		fmt.Fprintln(stderr, "afk race keep:", err)
		return 1
	}
	sides, err := raceSides(runs, id)
	if err != nil {
		fmt.Fprintln(stderr, "afk race keep:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	applied, warn, err := keep(ctx, worktreeRoot(), runs, sides, choice)
	for _, w := range warn {
		fmt.Fprintln(stderr, "afk race keep:", w)
	}
	if err != nil {
		fmt.Fprintf(stderr, "afk race keep: side %s not kept: %v\n", choice, err)
		return 1
	}
	repo := ""
	if len(applied) > 0 {
		repo = "your checkout"
	}
	if sides[0].blind {
		blindDecision(stdout, choice, applied, sides)
	} else {
		keptLine(stdout, choice, applied, repo)
	}
	return 0
}

// raceSides reads a race's two sides back from their run records.
func raceSides(runs, id string) ([]*raceSide, error) {
	return loadRace(runs, id, false)
}

func loadRace(runs, id string, reveal bool) ([]*raceSide, error) {
	first, err := runrec.Get(runs, id)
	if err != nil || first.Where != "race" || first.Race == nil || first.Race.ID != id || first.Race.Side != "a" {
		return nil, fmt.Errorf("%s is not a race (afk race prints its id)", id)
	}
	other, err := runrec.Get(runs, first.Race.Other)
	if err != nil || other.Where != "race" || other.Race == nil || other.Race.ID != id || other.Race.Side != "b" || other.Race.Other != id || other.ID == id {
		return nil, fmt.Errorf("the other side of %s (%q) has no matching record", id, first.Race.Other)
	}
	recs := []runrec.Record{first, other}
	if first.Race.Blind != other.Race.Blind {
		return nil, errors.New("mismatched blind race records")
	}
	if reveal && (!first.Race.Blind || first.Race.Kept == nil || other.Race.Kept == nil) {
		return nil, errors.New("reveal requires a settled blind race")
	}
	var sides []*raceSide
	for _, r := range recs {
		if !reveal && r.Race.Kept != nil {
			was := "neither"
			for _, x := range recs {
				if x.Race.Kept != nil && *x.Race.Kept {
					was = "side " + x.Race.Side
				}
			}
			return nil, fmt.Errorf("race %s was already settled: you kept %s", id, was)
		}
		sides = append(sides, &raceSide{Side: r.Race.Side, Run: r.ID, Branch: r.Worktree, Route: r.Route, rec: r, blind: r.Race.Blind, verdict: r.Race.Verdict})
	}
	return sides, nil
}
