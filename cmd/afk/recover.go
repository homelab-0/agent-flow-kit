package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

const recoverUsage = `afk runs recover <run> --harness CLI [--auto] [--json]
                         [--start PATCH_SHA256 --prompt "next instruction"]

Preview the retained patch of an ended background job. To queue a new
job on the destination CLI's own plan, supply the displayed patch hash
and a fresh instruction. With just a run ID, a terminal asks interactively.
Inspect the patch with afk runs diff first. The CLI can read the repository
and the patch. A worktree is not a sandbox. No chat history is forwarded.
`

// Check the actual launch decision. Picking a route for admission alone
// cannot tell us what that route will cost when a slot opens.
func recoveryCheck(j bg.Job, t worktree.Tree) func(context.Context, engine.Route) error {
	return func(ctx context.Context, r engine.Route) error {
		pool := router.RunPlan(r)
		if r.Harness != j.Harness || pool == "" || pool != router.OwnPlan(j.Harness) || r.IsGateway() || r.IsLocal() || r.PoolQuotaSource == router.SourceAPIKey || j.Pool != pool {
			return errors.New("recovery requires the selected CLI on its own subscription, without API billing or extra usage")
		}
		if t.Base != j.Recovery.Base || t.Dir() != j.Dir || filepath.Join(t.Repo, t.Sub) != j.Repo || t.Where != "bg" {
			return errors.New("recovery worktree changed before launch")
		}
		return worktree.CheckSeed(ctx, t, j.Recovery.Digest)
	}
}

func recoverySource(id string) (worktree.Tree, bg.Job, error) {
	var t worktree.Tree
	j, err := bg.Load(bgDir(), id)
	if err != nil {
		return t, j, err
	}
	if !j.Status.Ended() || j.Ended == "" || j.Started == "" {
		return t, j, errors.New("source background run has no confirmed end")
	}
	t, err = worktree.Load(worktreeRoot(), id)
	if err != nil {
		return t, j, err
	}
	repo, err := filepath.EvalSymlinks(j.Repo)
	want, e := filepath.EvalSymlinks(filepath.Join(t.Repo, t.Sub))
	if err != nil || e != nil || repo != want || t.Running || t.Where != "bg" || j.ID != id || j.Dir != t.Dir() || t.Branch != j.Branch {
		return t, j, errors.New("source worktree does not match a settled background job")
	}
	return t, j, nil
}

func runsRecoverCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(stdout, recoverUsage)
		return 0
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprint(stderr, recoverUsage)
		return 2
	}
	id := args[0]
	f := flag.NewFlagSet("recover", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() { fmt.Fprint(stderr, recoverUsage) }
	cli := f.String("harness", "", "destination CLI")
	auto := f.Bool("auto", false, "allow automatic execution")
	digest := f.String("start", "", "approved patch SHA-256")
	prompt := f.String("prompt", "", "fresh instruction")
	asJSON := f.Bool("json", false, "JSON receipt")
	if err := f.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	interactive := len(args) == 1 && term.IsTerminal(os.Stdin.Fd())
	if f.NArg() != 0 || !interactive && (*cli == "" || (*digest == "") != (strings.TrimSpace(*prompt) == "")) {
		f.Usage()
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(stderr, "afk runs recover:", err); return 1 }
	t, parent, err := recoverySource(id)
	if err != nil {
		return fail(err)
	}
	runs, err := runrec.Dir()
	if err != nil {
		return fail(err)
	}
	history, err := traceTask(runs, id)
	if err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	patch, err := worktree.Capture(ctx, t)
	if err != nil {
		return fail(err)
	}
	defer patch.Close()
	files, err := worktree.Changes(ctx, t)
	if err != nil {
		return fail(err)
	}
	if err = patch.Validate(ctx); err != nil {
		return fail(err)
	}
	in := bufio.NewReader(os.Stdin)
	ask := func(q string) string {
		fmt.Fprint(stderr, q)
		s, err := in.ReadString('\n')
		if err != nil {
			return ""
		}
		return strings.TrimSpace(s)
	}
	if interactive {
		*cli = ask("Destination CLI on its own plan (empty cancels): ")
		if *cli == "" {
			return 0
		}
	}
	m, ok := harness.ManifestFor(*cli)
	if !ok || router.OwnPlan(*cli) == "" {
		return fail(fmt.Errorf("%q has no supported native plan", *cli))
	}
	mode := "edits"
	if rank := harness.ModeRank(parent.Mode); rank < 0 {
		return fail(errors.New("unknown source permissions"))
	} else if rank < harness.ModeRank(mode) {
		mode = parent.Mode
	}
	if interactive && mode == "edits" {
		if _, step := m.EditsStepUp(true); step {
			*auto = ask("This CLI needs auto to edit. Allow auto in this copy? [y/N] ") == "y"
		}
	}
	if *auto {
		if mode != "edits" {
			return fail(errors.New("source permissions do not allow automatic execution"))
		}
		mode = "auto"
	}
	_, effective, note, ok := m.ModeFlags(mode, true)
	if !ok {
		return fail(errors.New(note))
	}
	if *digest != "" && *digest != patch.Digest() {
		return fail(errors.New("patch hash differs from the preview, review it again"))
	}
	receipt := map[string]any{"schema": "afk-recovery/1", "source": id, "base": t.Base, "patch_sha256": patch.Digest(), "files": len(files), "harness": *cli, "mode": effective, "status": "preview"}
	if !*asJSON {
		fmt.Fprintf(stdout, "%s → %s on its own plan, up to %s, %d changed files\nBase %s\nPatch %s\n", id, *cli, effective, len(files), t.Base, patch.Digest())
		for _, name := range files {
			fmt.Fprintf(stdout, "  %q\n", tui.CleanOutput(name))
		}
		fmt.Fprintln(stdout, "The new CLI can read this repository and patch. Review with afk runs diff "+id+".")
	}
	if interactive {
		*prompt = ask("Fresh instruction (empty cancels): ")
		if *prompt == "" || ask("Queue a fresh run with this patch? [y/N] ") != "y" {
			return 0
		}
		*digest = patch.Digest()
	}
	if *digest == "" {
		if *asJSON {
			return printJSON(stdout, stderr, receipt)
		}
		fmt.Fprintln(stdout, "To queue, repeat with --start "+patch.Digest()+" --prompt \"next instruction\"")
		return 0
	}
	if !bg.CanRecover(bgDir()) {
		return fail(errors.New("an older supervisor is running, retry after its jobs finish"))
	}
	if now, latest, err := recoverySource(id); err != nil || now != t || latest.Mode != parent.Mode {
		return fail(errors.New("source run changed during review"))
	}
	job := bg.Job{Prompt: strings.TrimSpace(*prompt), Mode: mode, Harness: *cli, Recovery: &bg.Recovery{From: id, Task: history.Task, Digest: *digest, Base: t.Base}}
	// Review time is unbounded. Give the fork its own clock and cancel
	// Git on interrupt so the incomplete worktree can be removed.
	start, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	job, err = queueWithPatch(start, filepath.Join(t.Repo, t.Sub), job, patch)
	if err != nil {
		return fail(err)
	}
	receipt["run"], receipt["status"] = job.ID, "queued"
	if !*asJSON {
		fmt.Fprintf(stdout, "Queued %s. Follow with afk runs follow %s.\n", job.ID, job.ID)
	}
	if err = ensureSupervisor(); err != nil {
		return fail(fmt.Errorf("%s is queued but its supervisor failed to start: %w", job.ID, err))
	}
	if *asJSON {
		return printJSON(stdout, stderr, receipt)
	}
	return 0
}
