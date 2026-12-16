package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

const proveUsage = `afk runs prove <run> --check "command" [--timeout 10m] [--repeat 2] [--apply] [--learn] [--json | --show-output]
afk runs prove <run> --forget
Compare the same check on fresh copies of the starting commit and the patch.
Only check trusted code. Both copies can run programs with your user privileges.
--apply brings in a repeatable fail-to-pass change on a clean original checkout.
--learn saves an improvement or regression for routing in this checkout.
--forget removes that evidence without running a check.
`

type checkSample struct {
	lastLine string
	Status   string `json:"status"`
	Exit     int    `json:"exit"`
	Duration int64  `json:"duration_ms"`
	Changed  bool   `json:"changed"`
}
type comparison struct {
	Run      string        `json:"run"`
	Base     string        `json:"base"`
	Patch    string        `json:"patch_sha256"`
	Check    string        `json:"check_sha256"`
	Before   []checkSample `json:"before"`
	After    []checkSample `json:"after"`
	Verdict  string        `json:"verdict"`
	Applied  bool          `json:"applied"`
	Problem  string        `json:"error,omitempty"`
	Learning string        `json:"learning,omitempty"`
}

// Give each check a disposable home, no inherited API keys, no stdin
// and no Git environment from the caller. This is not a security sandbox.
func sampleCheck(ctx context.Context, dir, command string, timeout time.Duration) (checkSample, error) {
	return sampleCheckIn(ctx, dir, command, timeout, false)
}

func sampleCheckIn(ctx context.Context, dir, command string, timeout time.Duration, cargoTarget bool) (checkSample, error) {
	s := checkSample{Exit: -1, Status: "error"}
	home, err := os.MkdirTemp("", "afk-check-home-")
	if err != nil {
		return s, err
	}
	defer worktree.RemoveAll(home)
	for _, sub := range []string{"Local", "Roaming"} {
		_ = os.MkdirAll(filepath.Join(home, "AppData", sub), 0o700)
	}
	child, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := shellCommand(child, command)
	cmd.Dir = dir
	// Windows tools (Go's build cache among them) find their folders
	// through LOCALAPPDATA and APPDATA: point those into the fresh home
	// too. Proxy settings pass through so a check that downloads works
	// behind the same proxy as the user.
	cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home, "LOCALAPPDATA=" + filepath.Join(home, "AppData", "Local"), "APPDATA=" + filepath.Join(home, "AppData", "Roaming"),
		"TMPDIR=" + home, "TEMP=" + home, "TMP=" + home, "GIT_TERMINAL_PROMPT=0", "GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir)}
	for _, key := range []string{"PATH", "SystemRoot", "SystemDrive", "ComSpec", "PATHEXT", "LANG", "LC_ALL",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	if cargoTarget {
		cmd.Env = append(cmd.Env, "CARGO_TARGET_DIR="+filepath.Join(home, "target"))
	}
	var output tailBuf
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.WaitDelay = time.Second
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return s, err
	}
	err = cmd.Wait()
	afterCheck(cmd)
	s.lastLine = output.last()
	s.Duration = time.Since(start).Milliseconds()
	s.Exit = cmd.ProcessState.ExitCode()
	switch {
	case child.Err() != nil:
		s.Status = "timeout"
		if ctx.Err() != nil {
			s.Status = "cancelled"
		}
		return s, child.Err()
	case err != nil && !errors.As(err, new(*exec.ExitError)):
		return s, err
	case s.Exit < 0 || s.Exit >= 126:
		return s, fmt.Errorf("check was interrupted or unavailable (exit %d)", s.Exit)
	case s.Exit == 0:
		s.Status = "pass"
	default:
		s.Status = "fail"
	}
	return s, nil
}

func (r comparison) verdict() string {
	if len(r.Before) == 0 || len(r.Before) != len(r.After) {
		return "inconclusive"
	}
	for _, side := range [][]checkSample{r.Before, r.After} {
		for _, sample := range side {
			if sample.Changed {
				return "check-modified-files"
			}
			if sample.Status != "pass" && sample.Status != "fail" {
				return "inconclusive"
			}
			if sample.Exit != side[0].Exit {
				return "unstable"
			}
		}
	}
	if r.Before[0].Exit == 0 {
		if r.After[0].Exit == 0 {
			return "already-passing"
		}
		return "regressed"
	}
	if r.After[0].Exit == 0 {
		return "improved"
	}
	return "still-failing"
}

func compareRun(ctx context.Context, t worktree.Tree, command string, timeout time.Duration, repeat int, apply, showOutput bool, progress io.Writer) (r comparison) {
	return proveRun(ctx, t, command, timeout, repeat, apply, showOutput, progress, nil)
}

func proveRun(ctx context.Context, t worktree.Tree, command string, timeout time.Duration, repeat int, apply, showOutput bool, progress io.Writer, learn func(*comparison) error) (r comparison) {
	r = comparison{Run: t.Run, Base: t.Base, Check: fmt.Sprintf("%x", sha256.Sum256([]byte(command))), Verdict: "inconclusive"}
	c, err := worktree.Capture(ctx, t)
	if err != nil {
		r.Problem = err.Error()
		return
	}
	defer c.Close()
	r.Patch = c.Digest()
	for i := 0; i < repeat; i++ {
		// Alternate order to expose order-sensitive checks.
		for _, patched := range []bool{i%2 != 0, i%2 == 0} {
			label, side := "before", &r.Before
			if patched {
				label, side = "after", &r.After
			}
			fmt.Fprintf(progress, "  %d/%d  %-6s  ", i+1, repeat, label)
			var sample checkSample
			changed, checkErr := c.Snapshot(ctx, patched, func(dir string) error {
				var e error
				sample, e = sampleCheck(ctx, dir, command, timeout)
				return e
			})
			if sample.Status != "" {
				sample.Changed = changed
				*side = append(*side, sample)
				fmt.Fprintf(progress, "%-7s exit %d  (%d ms)\n", sample.Status, sample.Exit, sample.Duration)
				if showOutput && sample.lastLine != "" {
					fmt.Fprintln(progress, "       ", sample.lastLine)
				}
			}
			if checkErr != nil {
				r.Problem = checkErr.Error()
				return
			}
			if changed {
				r.Verdict = "check-modified-files"
				return
			}
		}
	}
	if err = c.Validate(ctx); err != nil {
		r.Problem = err.Error()
		return
	}
	r.Verdict = r.verdict()
	if learn != nil {
		if err = learn(&r); err != nil {
			r.Problem = err.Error()
			return
		}
	}
	if apply && r.Verdict == "improved" && repeat >= 2 {
		if err = c.Apply(ctx); err != nil {
			r.Problem = err.Error()
			return
		}
		r.Applied = true
	}
	return
}

func runsProveCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 || strings.HasPrefix(args[0], "-") {
		fmt.Fprint(stderr, proveUsage)
		if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
			return 0
		}
		return 2
	}
	id := args[0]
	f := flag.NewFlagSet("prove", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() { fmt.Fprint(stderr, proveUsage) }
	command := f.String("check", "", "check command")
	timeout := f.Duration("timeout", 10*time.Minute, "per-check timeout")
	repeat := f.Int("repeat", 2, "pairs of fresh copies")
	apply := f.Bool("apply", false, "apply only a repeatable improvement")
	learn := f.Bool("learn", false, "save routing evidence")
	forget := f.Bool("forget", false, "remove routing evidence")
	showOutput := f.Bool("show-output", false, "print the last line of each check")
	asJSON := f.Bool("json", false, "print a JSON receipt")
	if err := f.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *forget {
		if f.NArg() != 0 || f.NFlag() != 1 {
			f.Usage()
			return 2
		}
		if err := updateProof(id, nil); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintln(stdout, "Removed verification evidence for", id)
		return 0
	}
	if *showOutput && *asJSON {
		f.Usage()
		return 2
	}
	if f.NArg() != 0 || *repeat < 1 || *repeat > 5 || (*apply || *learn) && *repeat < 2 || *timeout <= 0 || *timeout > time.Hour {
		fmt.Fprintln(stderr, "Use 1 to 5 pairs (at least 2 with --apply or --learn) and a positive timeout up to 1h.")
		return 2
	}
	t, err := worktree.Load(worktreeRoot(), id)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if _, busy := bgBusy(id); busy || t.Busy() {
		fmt.Fprintln(stderr, "run has no confirmed end")
		return 1
	}
	if *command == "" && !*asJSON && term.IsTerminal(os.Stdin.Fd()) {
		fmt.Fprint(stderr, proveUsage)
		if *apply {
			fmt.Fprintln(stderr, "Apply on improvement is ON.")
		}
		fmt.Fprint(stderr, "Check command (empty cancels): ")
		line, e := bufio.NewReader(os.Stdin).ReadString('\n')
		if e != nil {
			return 1
		}
		*command = strings.TrimSpace(line)
	}
	if strings.TrimSpace(*command) == "" {
		f.Usage()
		return 2
	}
	progress := stderr
	if *asJSON {
		progress = io.Discard
	}
	// A closed terminal or a stop signal cancels the check like ctrl+c,
	// so its process group is killed and the scratch copies removed.
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	var save func(*comparison) error
	if *learn {
		save = func(r *comparison) error {
			if r.Verdict != "improved" && r.Verdict != "regressed" {
				return nil
			}
			if err := updateProof(id, r.proof(t.Repo)); err != nil {
				return err
			}
			r.Learning = "saved"
			return nil
		}
	}
	r := proveRun(ctx, t, *command, *timeout, *repeat, *apply, *showOutput, progress, save)
	if *learn && r.Learning == "" {
		r.Learning = "unchanged"
	}
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			return 1
		}
	} else {
		fmt.Fprintf(stdout, "%s  %s  base %.12s  patch %.12s\n", r.Run, r.Verdict, r.Base, r.Patch)
		if *learn {
			fmt.Fprintln(stdout, "Routing evidence", r.Learning)
		}
		if r.Problem != "" {
			fmt.Fprintln(stderr, r.Problem)
		} else {
			switch r.Verdict {
			case "improved":
				fmt.Fprintln(stdout, "The check failed on the original commit and passed with the patch.")
			case "already-passing":
				fmt.Fprintln(stdout, "Both versions passed. Choose a check that reproduces the bug.")
			case "unstable":
				fmt.Fprintln(stdout, "The same files produced different exit codes. Check for flaky tests.")
			case "regressed":
				fmt.Fprintln(stdout, "The check passed before the patch and failed afterward.")
			case "check-modified-files":
				fmt.Fprintln(stdout, "The check wrote files. Send build output to a temporary directory.")
			case "still-failing":
				fmt.Fprintln(stdout, "Both versions failed. Use --show-output for the last line from each check.")
			}
		}
		if r.Applied {
			fmt.Fprintln(stdout, "Applied the checked patch as uncommitted changes. The run is retained.")
		} else if *apply {
			fmt.Fprintln(stdout, "Nothing applied.")
		}
	}
	if r.Problem != "" || *apply && !r.Applied || r.Verdict != "improved" && r.Verdict != "already-passing" {
		return 1
	}
	return 0
}

func (r comparison) proof(repo string) *runrec.Proof {
	return &runrec.Proof{Checkout: core.CheckoutID(repo), Patch: r.Patch, Base: r.Base, Check: r.Check, Pairs: len(r.Before), Verdict: r.Verdict}
}

func updateProof(id string, p *runrec.Proof) error {
	dir, err := runrec.Dir()
	if err != nil {
		return err
	}
	rec, err := runrec.Get(dir, id)
	if err != nil {
		return err
	}
	rec.Proof = p
	if p != nil && !core.ValidProof(rec) {
		return errors.New("learning requires an unchanged, recorded patch from a successful single-agent background or race run with a task class")
	}
	_, err = runrec.Write(dir, rec)
	return err
}
