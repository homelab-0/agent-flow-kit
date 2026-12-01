package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/harnessfiles"
)

const harnessExtensionsHelp = `Usage: afk harness extensions [<cli>] [--repo <dir>] [--json]
       afk harness extensions off <cli> <kind> <name> [--scope <scope>] [--path <file>] [--repo <dir>]
       afk harness extensions on  <cli> <kind> <name> [--scope <scope>] [--path <file>] [--repo <dir>]

Lists what each agent CLI loads besides MCP servers and skills: hooks,
plugins, commands, output styles, status lines and extensions, from your
own files and from the repository's (the folder you are in, or --repo).
For a hook or a status line it shows the command it runs. Nothing runs
and nothing changes, except that Claude Code is asked for its plugin list
(claude plugin list --json).

  off   turns one off, in place:
          a plugin with the CLI's own command (claude plugin disable)
          anything else is moved out of the CLI's files into AFK's state
          (~/.local/state/afk/parked); a settings file is backed up first,
          keeps its other keys, and is read back
  on    turns it back on: the CLI's command, or AFK puts it back where it
        was, as it was. If one by that name was made there since, AFK
        leaves both alone and says where its copy is

A kind AFK only lists (Gemini CLI's extensions) is switched in the CLI.
The CLI picks the change up when it next starts. When two have the same
name, --scope (user, project, or a plugin's own scope such as local) and
--path (the file it is in, as listed with --json) pick one.
`

type extDeps struct {
	env         harnessfiles.Env
	targets     []harnessfiles.ExtTarget
	unsupported []string
	run         harnessfiles.Runner
	home        string
	cwd         string
}

func hostExtensions() extDeps {
	he := harness.HostEnv()
	d := hostHarnessFiles()
	cwd, _ := os.Getwd()
	out := extDeps{env: d.env, run: runCLI, home: he.Home, cwd: cwd}
	r := harness.Discover(context.Background(), he, harness.Options{SkipVersion: true})
	for _, h := range r.Installed() {
		m, ok := harness.ManifestFor(h.Name)
		if !ok || len(m.Extensions) == 0 {
			out.unsupported = append(out.unsupported, h.Name)
			continue
		}
		out.targets = append(out.targets, harnessfiles.ExtTarget{Harness: h.Name, Display: h.Display, Kinds: m.ExtensionsIn(he)})
	}
	return out
}

// runCLI runs one of a CLI's own commands, in dir (the home folder when
// there is none), for at most 30 seconds.
func runCLI(ctx context.Context, dir string, argv []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Dir = dir
	if dir == "" {
		c.Dir, _ = os.UserHomeDir()
	}
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		if msg := strings.TrimSpace(errb.String()); msg != "" {
			return nil, fmt.Errorf("%v: %s", err, firstLine(msg))
		}
		return nil, err
	}
	return out.Bytes(), nil
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}

func harnessExtensionsCmd(argv []string, stdout, stderr io.Writer) int {
	return runHarnessExtensions(hostExtensions(), argv, stdout, stderr)
}

// repoFor is the repository whose own extensions are listed: --repo, or
// the folder you are in. Your home folder is no repository (its .claude
// folder is your user one).
func (d extDeps) repoFor(flag string) (string, error) {
	dir := flag
	if dir == "" {
		dir = d.cwd
	}
	if dir == "" {
		return "", nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		if flag != "" {
			return "", fmt.Errorf("--repo %s is not a folder", flag)
		}
		return "", nil
	}
	if d.home != "" && samePath(abs, d.home) {
		return "", nil
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	return abs, nil
}

func runHarnessExtensions(d extDeps, argv []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, "afk harness extensions:", err)
		return 1
	}
	var args []string
	asJSON, repoFlag, scope, path := false, "", "", ""
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "--json":
			asJSON = true
		case a == "-h" || a == "--help" || a == "help" && i == 0:
			fmt.Fprint(stdout, harnessExtensionsHelp)
			return 0
		case a == "--repo" || a == "--scope" || a == "--path":
			if i+1 >= len(argv) {
				fmt.Fprintf(stderr, "afk harness extensions: %s needs a value\n", a)
				return 2
			}
			switch a {
			case "--repo":
				repoFlag = argv[i+1]
			case "--scope":
				scope = argv[i+1]
			default:
				path = argv[i+1]
			}
			i++
		case strings.HasPrefix(a, "--path="):
			path = strings.TrimPrefix(a, "--path=")
		case strings.HasPrefix(a, "--repo="):
			repoFlag = strings.TrimPrefix(a, "--repo=")
		case strings.HasPrefix(a, "--scope="):
			scope = strings.TrimPrefix(a, "--scope=")
		case strings.HasPrefix(a, "-") && a != "-":
			fmt.Fprintf(stderr, "afk harness extensions: unknown option %s\n\n%s", a, harnessExtensionsHelp)
			return 2
		default:
			args = append(args, a)
		}
	}
	if scope != "" && scope != harnessfiles.ScopeUser && scope != harnessfiles.ScopeProject && scope != "local" {
		fmt.Fprintln(stderr, "afk harness extensions: --scope is user, project or local")
		return 2
	}
	repo, err := d.repoFor(repoFlag)
	if err != nil {
		return fail(err)
	}
	ctx := context.Background()
	if len(args) > 0 && (args[0] == "on" || args[0] == "off") {
		on := args[0] == "on"
		if len(args) != 4 {
			fmt.Fprintf(stderr, "afk harness extensions %s: needs <cli> <kind> <name>\n", args[0])
			return 2
		}
		t, ok := findExtTarget(d.targets, args[1])
		if !ok {
			return fail(d.notKnown(args[1]))
		}
		r, err := d.env.Extensions(ctx, []harnessfiles.ExtTarget{t}, nil, repo, d.run)
		if err != nil {
			return fail(err)
		}
		x, err := harnessfiles.FindExt(r.Harnesses[0], args[2], args[3], scope, path, on)
		if err != nil {
			return fail(err)
		}
		ch, err := d.env.SwitchExt(ctx, t, x, on, d.run, repo)
		if err != nil {
			return fail(err)
		}
		if asJSON {
			return writeJSONOut(stdout, stderr, ch)
		}
		state := "off"
		if on {
			state = "on"
		}
		switch {
		case ch.Already:
			fmt.Fprintf(stdout, "%s's %s %s is already %s.\n", t.Display, x.Kind, x.Name, state)
		case ch.Ran != "":
			fmt.Fprintf(stdout, "Turned %s's %s %s %s (ran %s).\n", t.Display, x.Kind, x.Name, state, ch.Ran)
		case ch.Stored != "":
			fmt.Fprintf(stdout, "Turned %s's %s %s off: %s is kept in %s until you turn it on.\n", t.Display, x.Kind, x.Name, ch.Path, ch.Stored)
		default:
			fmt.Fprintf(stdout, "Turned %s's %s %s %s in %s.", t.Display, x.Kind, x.Name, state, ch.Path)
			if ch.Backup != "" {
				fmt.Fprintf(stdout, " The old file is in %s.", ch.Backup)
			}
			fmt.Fprintln(stdout)
		}
		fmt.Fprintf(stdout, "%s picks it up when it next starts.\n", t.Display)
		return 0
	}
	if len(args) > 1 || len(args) == 1 && args[0] != "list" && args[0] != "ls" && !isTarget(d, args[0]) {
		if len(args) == 1 {
			return fail(d.notKnown(args[0]))
		}
		fmt.Fprintf(stderr, "afk harness extensions: unknown argument %q\n\n%s", args[len(args)-1], harnessExtensionsHelp)
		return 2
	}
	targets := d.targets
	if len(args) == 1 && args[0] != "list" && args[0] != "ls" {
		t, _ := findExtTarget(d.targets, args[0])
		targets = []harnessfiles.ExtTarget{t}
	}
	r, err := d.env.Extensions(ctx, targets, d.unsupported, repo, d.run)
	if err != nil {
		return fail(err)
	}
	if asJSON {
		return writeJSONOut(stdout, stderr, r)
	}
	fmt.Fprint(stdout, renderExtensions(r))
	return 0
}

func isTarget(d extDeps, name string) bool {
	_, ok := findExtTarget(d.targets, name)
	return ok
}

func findExtTarget(ts []harnessfiles.ExtTarget, name string) (harnessfiles.ExtTarget, bool) {
	for _, t := range ts {
		if t.Harness == name {
			return t, true
		}
	}
	return harnessfiles.ExtTarget{}, false
}

func (d extDeps) notKnown(name string) error {
	for _, u := range d.unsupported {
		if u == name {
			return fmt.Errorf("AFK's %s module doesn't know its extensions yet", name)
		}
	}
	return fmt.Errorf("%s isn't an installed CLI AFK knows the extensions of", name)
}

func writeJSONOut(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		fmt.Fprintln(stderr, "afk harness extensions:", err)
		return 1
	}
	return 0
}

// renderExtensions is the listing people read: one block per CLI.
func renderExtensions(r *harnessfiles.ExtReport) string {
	var b strings.Builder
	if len(r.Harnesses) == 0 {
		b.WriteString("No installed CLI whose extensions AFK knows.\n")
	}
	for i, h := range r.Harnesses {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s\n", h.Display)
		if len(h.Items) == 0 {
			b.WriteString("  none\n")
		}
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		for _, x := range h.Items {
			state := "on"
			if !x.On {
				state = "off"
			}
			// A hook can be a whole script on one line: the listing shows
			// its start, --json all of it. A path is shown whole.
			what := clipCommand(x.Run, 80)
			if what == "" {
				what = x.Path
			}
			if x.Version != "" {
				what = strings.TrimSpace(x.Version + "  " + what)
			}
			if x.Switch == "" {
				state += " (switch in the CLI)"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", x.Kind, x.Name, x.Scope, state, what)
		}
		_ = tw.Flush()
		for _, p := range h.Problems {
			fmt.Fprintf(&b, "  ! %s\n", p)
		}
	}
	if len(r.Unsupported) > 0 {
		fmt.Fprintf(&b, "\nAFK doesn't know the extensions of: %s\n", strings.Join(r.Unsupported, ", "))
	}
	return b.String()
}

// clipCommand is s on one line, cut to max runes with "…" when longer.
func clipCommand(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

// samePath says two paths are the same folder, through symlinks too.
func samePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}
