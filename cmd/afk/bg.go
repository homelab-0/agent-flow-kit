package main

import (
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
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/runevents"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

const bgUsage = `afk bg — send a task to the background and keep working

  afk bg [options] [--] "<prompt>"  start it, and come back at once
  afk bg list [--json]              every background run, newest first
  afk bg show <run> [--json]        how one went: its answer and changes
  afk bg stop <run>                 stop one that is queued or running
  afk bg remove <run>               forget one that has ended

Options:
  --mode <mode>     the permission mode (default edits, or the repo's own
                    permissions.default when stricter; in edits, a CLI
                    that has no edits mode but has auto, such as codex,
                    runs in auto inside the run's worktree)
  --task <kind>     the kind of task, as for afk --task
  --harness <cli>   run it on this CLI
  --model <model>   and this model
  --effort <level>  low, medium or high

The run starts from your checkout's last commit in a git worktree of its
own, on afk/<run>, so your working copy is untouched. Its changes wait
there: afk runs diff|apply|discard <run> looks at them, brings them in or
removes them.

The runs are kept by a small supervisor process that afk bg starts when
none is running and that ends when there is nothing left to do (while
afk host runs, it runs them instead). Closing
AFK, or the terminal, doesn't stop them. A run starts as soon as a plan has room
for it under limits.plan (afk queue --help), with the environment of the
afk command that started the supervisor. A run may go on for two hours.
Each one fires the run.start and run.end hooks.

The prompt and the answer are kept in a private file under
~/.local/state/afk/bg until you remove the run. A worktree keeps changes
out of your working copy. It is not a sandbox: the CLI in it can still
read and write anything you can.
`

// bgTimeout is how long a background run may go on.
const bgTimeout = 2 * time.Hour

func bgDir() string {
	e := configEnv()
	return bg.Dir(config.PathsFor(e.Home, e.Getenv).State)
}

func bgCmd(argv []string, stdout, stderr io.Writer) int {
	if len(argv) > 0 {
		switch argv[0] {
		case "-h", "--help", "help":
			fmt.Fprint(stdout, bgUsage)
			return 0
		case "list", "ls":
			return bgListCmd(argv[1:], stdout, stderr)
		case "show":
			return bgShowCmd(argv[1:], stdout, stderr)
		case "stop":
			return bgOneCmd("stop", argv[1:], stdout, stderr)
		case "remove", "rm":
			return bgOneCmd("remove", argv[1:], stdout, stderr)
		case "_supervise":
			return bgSuperviseCmd(stderr)
		}
	}
	j, err := parseBG(argv, false)
	if err != nil {
		fmt.Fprintln(stderr, "afk bg:", err)
		return 2
	}
	if j.Prompt == "" {
		fmt.Fprintln(stderr, "afk bg: needs a prompt (afk bg --help)")
		return 2
	}
	j, code := startBG("afk bg", j, stderr)
	if code != 0 {
		return code
	}
	fmt.Fprintf(stdout, "%s is in the background, in its own worktree on afk/%s.\n", j.ID, j.ID)
	fmt.Fprintf(stdout, "afk bg show %s shows how it's going; afk bg list shows them all.\n", j.ID)
	return 0
}

// startBG queues a job and makes sure a supervisor will run it.
func startBG(cmd string, j bg.Job, stderr io.Writer) (bg.Job, int) {
	c := core.New()
	s, err := c.LoadSettings(c.Cwd)
	if err != nil {
		fmt.Fprintln(stderr, cmd+":", err)
		return j, 1
	}
	for _, w := range s.Warnings {
		fmt.Fprintln(stderr, "afk: warning:", w)
	}
	j, err = queueBG(c.Cwd, j)
	if err != nil {
		fmt.Fprintln(stderr, cmd+":", err)
		return j, 1
	}
	if err := ensureSupervisor(); err != nil {
		fmt.Fprintf(stderr, "%s: %s is queued, but the supervisor that runs it didn't start: %v\n", cmd, j.ID, err)
		return j, 1
	}
	return j, 0
}

// parseBG reads afk bg's options, and with when afk queue add's --when.
func parseBG(argv []string, when bool) (bg.Job, error) {
	j := bg.Job{Mode: "edits"}
	var words []string
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		name, v, hasV := strings.Cut(a, "=")
		switch name {
		case "--":
			words = append(words, argv[i+1:]...)
			i = len(argv)
			continue
		case "--when":
			if !when {
				return j, fmt.Errorf("unknown option %s (afk queue add takes --when)", a)
			}
			fallthrough
		case "--mode", "--task", "--harness", "--model", "--effort", "-p", "--prompt":
			if !hasV {
				if i+1 >= len(argv) {
					return j, fmt.Errorf("%s needs a value", name)
				}
				i++
				v = argv[i]
			}
		default:
			if strings.HasPrefix(a, "-") {
				return j, fmt.Errorf("unknown option %s", a)
			}
			words = append(words, a)
			continue
		}
		switch name {
		case "--mode":
			if harness.ModeRank(v) < 0 {
				return j, fmt.Errorf("--mode %q is not a permission mode (read-only, ask, edits, auto or yolo)", v)
			}
			j.Mode, j.ModeGiven = v, true
		case "--task":
			j.Task = v
		case "--harness":
			j.Harness = v
		case "--model":
			j.Model = v
		case "--effort":
			switch v {
			case "low", "medium", "high":
			default:
				return j, fmt.Errorf("--effort is low, medium or high, not %q", v)
			}
			j.Effort = v
		case "-p", "--prompt":
			words = append(words, v)
		case "--when":
			switch v {
			case "now":
				j.When = ""
			case "reset":
				j.When = "reset"
			default:
				return j, fmt.Errorf("--when is now or reset, not %q", v)
			}
		}
	}
	if j.Model != "" && j.Harness == "" {
		return j, errors.New("--model needs --harness: a model name means something only to its CLI")
	}
	j.Prompt = strings.TrimSpace(strings.Join(words, " "))
	return j, nil
}

// queueBG makes the run's record id and worktree, and queues the job.
// The worktree is made here, so a folder that can't have one is said at
// once rather than found later.
func queueBG(repo string, j bg.Job) (bg.Job, error) {
	return queueWithPatch(context.Background(), repo, j, nil)
}

func queueWithPatch(parent context.Context, repo string, j bg.Job, patch *worktree.Candidate) (bg.Job, error) {
	if (patch == nil) != (j.Recovery == nil) || patch != nil && patch.Digest() != j.Recovery.Digest {
		return j, errors.New("missing or mismatched recovery patch")
	}
	runs, err := runrec.Dir()
	if err != nil {
		return j, err
	}
	id, err := runrec.Reserve(runs)
	if err != nil {
		return j, fmt.Errorf("the run's record can't be made: %v", err)
	}
	unreserve := func() { _ = os.Remove(filepath.Join(runs, id+".json")) }
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	var t worktree.Tree
	if patch != nil {
		t, err = patch.Fork(ctx, id)
	} else {
		t, err = worktree.Create(ctx, worktreeRoot(), repo, id, "bg")
	}
	if err != nil {
		unreserve()
		switch {
		case errors.Is(err, worktree.ErrNotRepo):
			return j, errors.New("a background run works in a git worktree, and this folder is not in a git checkout")
		case errors.Is(err, worktree.ErrNoCommit):
			return j, errors.New("a background run starts from your last commit, and this checkout has none yet")
		case errors.Is(err, worktree.ErrNotCommitted):
			return j, errors.New("this folder isn't in the checkout's last commit, so the worktree wouldn't have it; commit it first")
		}
		return j, fmt.Errorf("no worktree for the run: %v", err)
	}
	j.ID, j.Repo, j.Dir = id, repo, t.Dir()
	j.Status, j.Created = bg.Queued, bg.Stamp(time.Now())
	if err = ctx.Err(); err == nil {
		err = bg.Save(bgDir(), j)
	}
	if err != nil {
		sctx, scancel := context.WithTimeout(context.Background(), time.Minute)
		t.Running = false
		err = errors.Join(err, worktree.Discard(sctx, worktreeRoot(), t))
		scancel()
		unreserve()
		return j, fmt.Errorf("the run can't be queued: %v", err)
	}
	return j, nil
}

// bgExe is the afk the supervisor runs (tests replace it).
var bgExe = os.Executable

// ensureSupervisor starts the supervisor when none is running. One that
// is running picks the new job up within a second.
func ensureSupervisor() error {
	dir := bgDir()
	if _, ok := bg.SupervisorPID(dir); ok {
		return nil
	}
	exe, err := bgExe()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	logPath := filepath.Join(dir, "supervisor.log")
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if fi, err := os.Stat(logPath); err == nil && fi.Size() > 1<<20 {
		// It is AFK's own notes, not the runs' output; a fresh start is
		// enough once it grows.
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	logf, err := os.OpenFile(logPath, flags, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.Command(exe, "bg", "_supervise")
	cmd.Stdout, cmd.Stderr = logf, logf
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	// It runs on its own from here.
	return cmd.Process.Release()
}

func bgSuperviseCmd(stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logf := func(format string, a ...any) {
		fmt.Fprintln(stderr, time.Now().Format(time.RFC3339), fmt.Sprintf(format, a...))
	}
	s := &bg.Supervisor{Dir: bgDir(), Run: runBGJob(core.New, logf), Abandon: abandonBG(logf), Admit: admitBG(core.New), Log: logf}
	if _, err := s.Serve(ctx); err != nil {
		logf("afk bg: %v", err)
		return 1
	}
	return 0
}

// runBGJob runs one job in its worktree, the way afk race runs a side.
func runBGJob(newCore func() *core.Core, logf func(string, ...any)) bg.Runner {
	return func(ctx context.Context, j bg.Job) bg.Job {
		root := worktreeRoot()
		t, err := worktree.Load(root, j.ID)
		if err != nil {
			j.Status, j.Error = bg.Failed, "its worktree is gone: "+err.Error()
			unreserveBG(j.ID)
			return j
		}
		if err := worktree.Adopt(root, &t); err != nil {
			logf("%s: the worktree can't be marked as running: %v", j.ID, err)
		}
		settle := func() {
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			kept, files, err := worktree.Settle(sctx, root, &t)
			if kept {
				j.Branch, j.Files = t.Branch, files
			}
			if err != nil {
				logf("%s: %v", j.ID, err)
			}
		}
		runs, _ := runrec.Dir()
		c := bgCore(newCore, j)
		f := bgFlags(j)
		if len(j.AvoidPools) > 0 || len(j.OnlyPools) > 0 {
			f.Pools = &engine.PoolLimits{Avoid: j.AvoidPools, Only: j.OnlyPools}
		}
		rctx, cancel := context.WithTimeout(ctx, bgTimeout)
		defer cancel()
		started := time.Now()
		evs := openRunEvents(j.ID, "bg")
		var attempted engine.Route
		req := core.PrintRequest{Where: "bg", Flags: f, Prompt: j.Prompt, Started: eventsStarted(evs, func(r engine.Route) { attempted = r }), Events: eventsOf(evs, nil)}
		if j.Recovery != nil {
			req.BeforeAttempt = recoveryCheck(j, t)
		}
		res, err := c.Print(rctx, req, func(line string) { logf("%s: %s", j.ID, line) })
		ended := time.Now()
		settle()
		switch {
		case err != nil:
			j.Status, j.Exit, j.Error = bg.Failed, core.ExitCode(err), err.Error()
		case res.Interrupted && rctx.Err() == context.DeadlineExceeded && ctx.Err() == nil:
			j.Status, j.Exit, j.Error = bg.Failed, res.Exit, "it passed the limit of "+bgTimeout.String()+" and was stopped"
		case res.Interrupted:
			j.Status, j.Exit, j.Error = bg.Stopped, res.Exit, "stopped"
		case res.OK:
			j.Status, j.Exit = bg.Done, res.Exit
		default:
			j.Status, j.Exit, j.Error = bg.Failed, res.Exit, strings.TrimSpace(res.Error)
		}
		if err == nil {
			j.Route = res.Route
			// A stopped or failed attempt has no answering route. Keep
			// the attempted CLI in its history if the launch took place.
			if j.Route.Harness == "" && res.Launched {
				j.Route = attempted.Redacted()
			}
			j.Answer = tui.CleanOutput(res.Output)
		}
		switch {
		case j.Status == bg.Done:
			evs.End(runevents.Done, j.Exit, "")
		case j.Status == bg.Stopped:
			evs.End(runevents.Stopped, j.Exit, "")
		case err == nil && !res.Interrupted:
			// The CLI's own failure: only its kind (see endRunEvents).
			evs.End(runevents.Failed, j.Exit, failureKind(res.ErrorText))
		default:
			// AFK's own words: an error before the run, or the time limit.
			evs.End(runevents.Failed, j.Exit, j.Error)
		}
		if runs != "" {
			rec := runrec.Record{
				ID: j.ID, Where: "bg", Route: j.Route.Redacted(), Exit: j.Exit, Worktree: j.Branch, Dir: j.Dir,
				StartedAt: runrec.Stamp(started), EndedAt: runrec.Stamp(ended),
				DurationS:  int64(ended.Sub(started).Round(time.Second) / time.Second),
				PromptHash: runrec.HashPrompt(j.Prompt), Title: runTitle(c, j.Repo, j.Prompt),
			}
			if err == nil {
				rec.Session = res.Session
			}
			rec.Task = j.ID
			if p := j.Recovery; p != nil {
				rec.Task, rec.Previous, rec.RecoveryDigest = p.Task, p.From, p.Digest
			} else if j.Status == bg.Done && j.Branch != "" {
				h := sha256.New()
				pctx, stop := context.WithTimeout(context.Background(), time.Minute)
				if err := worktree.Patch(pctx, t, h); err == nil {
					rec.Patch, rec.Base = fmt.Sprintf("%x", h.Sum(nil)), t.Base
				}
				stop()
			}
			n := len(j.Files)
			rec.FilesChanged = &n
			if _, werr := runrec.Write(runs, rec); werr != nil {
				logf("%s: the run record couldn't be written: %v", j.ID, werr)
			}
		}
		return j
	}
}

func bgListCmd(argv []string, stdout, stderr io.Writer) int {
	asJSON := false
	for _, a := range argv {
		switch a {
		case "--json":
			asJSON = true
		default:
			fmt.Fprintf(stderr, "afk bg list: unknown argument %q\n", a)
			return 2
		}
	}
	jobs, err := bg.List(bgDir())
	if err != nil {
		fmt.Fprintln(stderr, "afk bg list:", err)
		return 1
	}
	dir := bgDir()
	wakeSupervisor(dir, jobs, stderr)
	for i := range jobs {
		jobs[i] = bg.Shown(dir, jobs[i])
		if asJSON {
			// The list is a summary: afk bg show has the answer.
			jobs[i].Answer = ""
		}
	}
	if asJSON {
		if jobs == nil {
			jobs = []bg.Job{}
		}
		return printJSON(stdout, stderr, map[string]any{"schema": "afk-bg/1", "runs": jobs})
	}
	if len(jobs) == 0 {
		fmt.Fprintln(stdout, "No background runs. afk bg \"<prompt>\" starts one.")
		return 0
	}
	for _, j := range jobs {
		fmt.Fprintf(stdout, "%s  %-8s %s  %s\n", j.ID, j.Status, bgWhat(j), oneLine(j.Prompt, 60))
		if j.Status == bg.Queued && j.Waiting != "" {
			fmt.Fprintf(stdout, "  waiting: %s\n", j.Waiting)
		}
	}
	return 0
}

// bgWhat is a job's route and changes, in a few words.
func bgWhat(j bg.Job) string {
	var parts []string
	if j.Route.Harness != "" {
		parts = append(parts, routeName(j.Route))
	} else if j.Harness != "" {
		parts = append(parts, j.Harness)
	}
	switch n := len(j.Files); {
	case j.Status == bg.Queued || j.Status == bg.Running:
	case n == 1:
		parts = append(parts, "1 file changed")
	default:
		parts = append(parts, fmt.Sprintf("%d files changed", n))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func bgShowCmd(argv []string, stdout, stderr io.Writer) int {
	asJSON := false
	var ids []string
	for _, a := range argv {
		switch {
		case a == "--json":
			asJSON = true
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "afk bg show: unknown option %s\n", a)
			return 2
		default:
			ids = append(ids, a)
		}
	}
	if len(ids) != 1 {
		fmt.Fprintln(stderr, "afk bg show: needs one run id (afk bg list shows them)")
		return 2
	}
	dir := bgDir()
	j, err := bg.Load(dir, ids[0])
	if err != nil {
		fmt.Fprintln(stderr, "afk bg show:", err)
		return 1
	}
	wakeSupervisor(dir, []bg.Job{j}, stderr)
	j = bg.Shown(dir, j)
	if asJSON {
		return printJSON(stdout, stderr, map[string]any{"schema": "afk-bg-run/1", "run": j})
	}
	fmt.Fprintf(stdout, "%s  %s  %s\n", j.ID, j.Status, bgWhat(j))
	if p := j.Recovery; p != nil {
		fmt.Fprintf(stdout, "Recovered from %s (patch %s)\n", p.From, p.Digest)
	}
	fmt.Fprintf(stdout, "Asked: %s\n", oneLine(j.Prompt, 200))
	if j.Status == bg.Queued && j.When == "reset" {
		fmt.Fprintln(stdout, "Starts when a plan's window is about to reset with quota unused.")
	}
	if j.Status == bg.Queued && j.Waiting != "" {
		fmt.Fprintf(stdout, "Waiting: %s\n", j.Waiting)
	}
	if j.Error != "" {
		fmt.Fprintf(stdout, "Error: %s\n", j.Error)
	}
	if j.Answer != "" {
		fmt.Fprintf(stdout, "\n%s\n", strings.TrimSpace(j.Answer))
	}
	if j.Branch != "" {
		fmt.Fprintf(stdout, "\nIts changes are on %s:\n", j.Branch)
		for _, f := range j.Files {
			fmt.Fprintf(stdout, "  %s\n", f)
		}
		fmt.Fprintf(stdout, "afk runs diff|apply|discard %s looks at them, brings them in or removes them.\n", j.ID)
	}
	return 0
}

func bgOneCmd(sub string, argv []string, stdout, stderr io.Writer) int {
	if len(argv) != 1 || strings.HasPrefix(argv[0], "-") {
		fmt.Fprintf(stderr, "afk bg %s: needs one run id (afk bg list shows them)\n", sub)
		return 2
	}
	dir, id := bgDir(), argv[0]
	j, err := bg.Load(dir, id)
	if err != nil {
		fmt.Fprintf(stderr, "afk bg %s: %v\n", sub, err)
		return 1
	}
	// Marked running, but shown as failed: lost with its supervisor.
	lost := j.Status == bg.Running
	j = bg.Shown(dir, j)
	lost = lost && j.Status != bg.Running
	if sub == "remove" {
		if err := bg.Remove(dir, id); err != nil {
			fmt.Fprintln(stderr, "afk bg remove:", err)
			return 1
		}
		if lost {
			// No supervisor will put it away now.
			j = abandonBG(func(string, ...any) {})(j)
		}
		fmt.Fprintf(stdout, "Forgot %s.", id)
		if j.Branch != "" {
			fmt.Fprintf(stdout, " Its changes are still on %s; afk runs discard %s removes them.", j.Branch, id)
		}
		fmt.Fprintln(stdout)
		return 0
	}
	if j.Status.Ended() {
		fmt.Fprintf(stdout, "%s has already ended (%s).\n", id, j.Status)
		return 0
	}
	if err := bg.RequestStop(dir, id); err != nil {
		fmt.Fprintln(stderr, "afk bg stop:", err)
		return 1
	}
	if _, ok := bg.SupervisorPID(dir); !ok {
		// Nothing would see the request; a new supervisor will.
		if err := ensureSupervisor(); err != nil {
			fmt.Fprintln(stderr, "afk bg stop:", err)
			return 1
		}
	}
	fmt.Fprintf(stdout, "Stopping %s. afk bg show %s says when it has.\n", id, id)
	return 0
}

// wakeSupervisor starts the supervisor when a job is queued and none is
// running to pick it up (its start failed, or it was killed first).
func wakeSupervisor(dir string, jobs []bg.Job, stderr io.Writer) {
	for _, j := range jobs {
		if j.Status != bg.Queued {
			continue
		}
		if _, ok := bg.SupervisorPID(dir); ok {
			return
		}
		if err := ensureSupervisor(); err != nil {
			fmt.Fprintln(stderr, "afk bg: a run is queued, but the supervisor that runs it didn't start:", err)
		}
		return
	}
}

// unreserveBG removes the run record reserved for a job that never ran:
// the empty file Reserve made, and never a record a run wrote.
func unreserveBG(id string) {
	runs, err := runrec.Dir()
	if err != nil {
		return
	}
	p := filepath.Join(runs, id+".json")
	if fi, err := os.Stat(p); err == nil && fi.Size() == 0 {
		_ = os.Remove(p)
	}
}

// abandonBG puts away a job that didn't run to its end, and removes its
// unused record. A job that never started has its worktree settled. One
// that did keeps its worktree as it is: its CLI may outlive a supervisor
// that was killed, and still be working in it. afk runs discard removes
// it once you know.
func abandonBG(logf func(string, ...any)) bg.Abandoner {
	return func(j bg.Job) bg.Job {
		root := worktreeRoot()
		if t, err := worktree.Load(root, j.ID); err == nil && j.Started != "" {
			j.Branch = t.Branch
		} else if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			kept, files, err := worktree.Settle(ctx, root, &t)
			cancel()
			if kept {
				j.Branch, j.Files = t.Branch, files
			}
			if err != nil {
				logf("%s: %v", j.ID, err)
			}
		}
		unreserveBG(j.ID)
		return j
	}
}

// bgBusy says a run's worktree belongs to a background run that hasn't
// ended, which afk runs must leave alone: queued, its worktree's own
// process mark is the short-lived afk bg's.
func bgBusy(id string) (bg.Status, bool) {
	dir := bgDir()
	j, err := bg.Load(dir, id)
	if err != nil {
		return "", false
	}
	j = bg.Shown(dir, j)
	return j.Status, !j.Status.Ended()
}
