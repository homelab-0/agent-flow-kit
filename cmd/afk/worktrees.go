package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

const worktreesUsage = `afk worktrees — the worktrees runs left their changes in

  afk worktrees [--json]        each run's worktree, branch and changed files

A run that edits files without you watching (a call through an AFK key
with a folder and a mode that edits) works in a git worktree of its own,
on the branch afk/<run>, started from your checkout's last commit. Its
changes stay there until you bring them in:

  afk runs diff <run>           the run's changes, as a patch
  afk runs apply <run>          bring them into your checkout, uncommitted
  afk runs discard <run>        remove the worktree and its branch

A worktree keeps changes out of your working copy. It is not a sandbox:
the CLI in it can still read and write anything you can.
`

const runsUsage = `afk runs — follow a run, and what to do with its changes

  afk runs prove <run> --check "command" [--apply] [--learn] [--json]
                                    compare the starting commit and patch
  afk runs prove <run> --forget     remove a saved verification vote
  afk runs recover <run> [--harness CLI]
                                    continue a background patch in a fresh worktree
  afk runs flight <run> [--json | --diff]   Flight Recorder and policy replay
  afk runs task <run> [--json]      Autopilot, composer or recovery history
  afk runs follow <run>             what the run does, as it does it: each
                                    tool call and file change its CLI
                                    reports, until it ends
  afk runs events <run> [--json]    the same for a run that is over, all
                                    at once; --json prints one event a line
  afk runs diff <run>               the changes the run made, as a patch
  afk runs apply <run> [--discard]  bring them into the checkout the run
                                    was started from, as uncommitted
                                    changes; --discard then removes the
                                    worktree and its branch
  afk runs discard <run>            remove the run's worktree and branch

afk worktrees lists the runs that have changes waiting. Apply is all or
nothing: when a change doesn't apply to your checkout as it is now, it
says which file and why, and leaves your working copy as it was.
`

func worktreeRoot() string {
	e := configEnv()
	return worktree.Root(e.Home, e.Getenv)
}

func worktreesCmd(argv []string, stdout, stderr io.Writer) int {
	asJSON := false
	for _, a := range argv {
		switch a {
		case "-h", "--help", "help":
			fmt.Fprint(stdout, worktreesUsage)
			return 0
		case "--json":
			asJSON = true
		default:
			fmt.Fprintf(stderr, "afk worktrees: unknown argument %q\n", a)
			return 2
		}
	}
	root := worktreeRoot()
	list, err := worktree.List(root)
	if err != nil {
		fmt.Fprintln(stderr, "afk worktrees:", err)
		return 1
	}
	type row struct {
		worktree.Tree
		Files []string `json:"files"`
		Error string   `json:"error,omitempty"`
	}
	rows := []row{}
	for _, t := range list {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		files, err := worktree.Changes(ctx, t)
		cancel()
		r := row{Tree: t, Files: files}
		if r.Files == nil {
			r.Files = []string{}
		}
		if err != nil {
			r.Error = err.Error()
		}
		rows = append(rows, r)
	}
	if asJSON {
		return printJSON(stdout, stderr, map[string]any{"root": root, "worktrees": rows})
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "No run has changes waiting in a worktree.")
		return 0
	}
	for _, r := range rows {
		what := fmt.Sprintf("%d files changed", len(r.Files))
		if len(r.Files) == 1 {
			what = "1 file changed"
		}
		if r.Error != "" {
			what = r.Error
		}
		where := r.Where
		if where == "" {
			where = "run"
		}
		if r.Busy() {
			what = "still running"
		}
		fmt.Fprintf(stdout, "%s  %s  %s  %s, %s\n", r.Run, r.Branch, r.Repo, where, what)
	}
	fmt.Fprintln(stdout, "\nafk runs diff|apply|discard <run> to look at, bring in or remove a run's changes.")
	return 0
}

func runsCmd(argv []string, stdout, stderr io.Writer) int {
	if len(argv) == 0 || argv[0] == "-h" || argv[0] == "--help" || argv[0] == "help" {
		fmt.Fprint(stdout, runsUsage)
		return 0
	}
	sub := argv[0]
	if sub == "recover" {
		return runsRecoverCmd(argv[1:], stdout, stderr)
	}
	if sub == "prove" {
		return runsProveCmd(argv[1:], stdout, stderr)
	}
	if sub == "flight" {
		return flightCmd(argv[1:], stdout, stderr)
	}
	if sub == "task" {
		return runsTaskCmd(argv[1:], stdout, stderr)
	}
	if sub == "follow" || sub == "events" {
		return runsEventsCmd(sub, argv[1:], stdout, stderr)
	}
	var ids []string
	discard := false
	for _, a := range argv[1:] {
		switch {
		case a == "--discard" && sub == "apply":
			discard = true
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "afk runs %s: unknown option %s\n", sub, a)
			return 2
		default:
			ids = append(ids, a)
		}
	}
	switch sub {
	case "diff", "apply", "discard":
	default:
		fmt.Fprintf(stderr, "afk runs: unknown command %q (recover, prove, task, flight, follow, events, diff, apply or discard)\n", sub)
		return 2
	}
	if len(ids) != 1 {
		fmt.Fprintf(stderr, "afk runs %s: needs one run id (afk worktrees lists them)\n", sub)
		return 2
	}
	if st, busy := bgBusy(ids[0]); busy {
		fmt.Fprintf(stderr, "afk runs %s: %s is still %s in the background; afk bg stop %s first\n", sub, ids[0], st, ids[0])
		return 1
	}
	root := worktreeRoot()
	t, err := worktree.Load(root, ids[0])
	if err != nil {
		fmt.Fprintf(stderr, "afk runs %s: %v\n", sub, err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	switch sub {
	case "diff":
		if err := pageOut(stdout, func(w io.Writer) error { return worktree.Patch(ctx, t, w) }); err != nil {
			fmt.Fprintln(stderr, "afk runs diff:", err)
			return 1
		}
		return 0
	case "apply":
		files, err := worktree.Apply(ctx, t)
		if err != nil {
			fmt.Fprintln(stderr, "afk runs apply:", err)
			return 1
		}
		n := fmt.Sprintf("%d files", len(files))
		if len(files) == 1 {
			n = "1 file"
		}
		fmt.Fprintf(stdout, "Applied %s from %s to %s, uncommitted.\n", n, t.Branch, t.Repo)
		if !discard {
			fmt.Fprintf(stdout, "The worktree is still there; afk runs discard %s removes it.\n", t.Run)
			return 0
		}
		if err := worktree.Discard(ctx, root, t); err != nil {
			fmt.Fprintln(stderr, "afk runs apply: applied, but the worktree couldn't be removed:", err)
			return 1
		}
		fmt.Fprintf(stdout, "Removed the worktree and %s.\n", t.Branch)
		return 0
	default:
		if err := worktree.Discard(ctx, root, t); err != nil {
			fmt.Fprintln(stderr, "afk runs discard:", err)
			return 1
		}
		fmt.Fprintf(stdout, "Removed %s's worktree and %s.\n", t.Run, t.Branch)
		return 0
	}
}

// pageOut writes what write produces to stdout, through your pager
// ($PAGER, else less) when stdout is a terminal, so a long diff can be
// read from the top.
func pageOut(stdout io.Writer, write func(io.Writer) error) error {
	f, ok := stdout.(*os.File)
	if !ok || !term.IsTerminal(f.Fd()) {
		return write(stdout)
	}
	argv := strings.Fields(os.Getenv("PAGER"))
	if len(argv) == 0 {
		argv = []string{"less", "-R", "-F", "-X"}
	}
	if _, err := exec.LookPath(argv[0]); err != nil {
		return write(stdout)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = f, os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return write(stdout)
	}
	if err := cmd.Start(); err != nil {
		return write(stdout)
	}
	return writePaged(cmd, in, write)
}

// Drain the producer on an early pager exit. Only a broken pipe from
// the pager is expected. A Git or verification error must still reach
// the user even when the pager successfully read an empty stream.
type pagerInput struct {
	dst io.Writer
}

func (p *pagerInput) Write(b []byte) (int, error) {
	n, err := p.dst.Write(b)
	if pagerClosed(err) || errors.Is(err, io.ErrClosedPipe) {
		p.dst = io.Discard
		return len(b), nil
	}
	return n, err
}

func writePaged(cmd *exec.Cmd, in io.WriteCloser, write func(io.Writer) error) error {
	werr := write(&pagerInput{dst: in})
	in.Close()
	cerr := cmd.Wait()
	if werr != nil {
		return werr
	}
	return cerr
}
