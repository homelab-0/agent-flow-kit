package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/instructions"
)

const instructionsUsage = `afk instructions — one set of project instructions for every CLI

  afk instructions [status] [--json]
      which file each installed CLI reads in this project, and whether
      the project's instructions reach it

  afk instructions sync [--dry-run] [--json]
      write the small file a CLI needs when it reads another name than
      AGENTS.md (a pointer to AGENTS.md, or a copy where the CLI can't
      include a file). Files you wrote are never changed.

  afk instructions link <file> [-y] [--dry-run]
      keep a file you wrote beside AGENTS.md: add one line at its top
      that includes AGENTS.md

  afk instructions adopt <file> [--replace] [-y] [--dry-run]
      make a file you wrote the source: its text becomes AGENTS.md and
      the file becomes a pointer to it (a copy where a CLI that needs it
      can't include a file, a one-line note where no CLI needs it). The
      files sync would then write are written with it.
      --replace is needed when the project already has an AGENTS.md that
      says something else.

AGENTS.md at the root of the repository is the source. What each CLI
reads comes from its own documentation, kept in its manifest; where the
manifest doesn't say, AFK shows "unknown" and warns about nothing.

link and adopt change a file you wrote, so they show every file they
will write and ask first (-y answers yes). Nothing is written when one of
those files changed while AFK was asking. Personal files (CLAUDE.local.md,
AGENTS.override.md) and links to other files are left as they are, and
AFK writes only inside the project. Files AFK writes say so on their first
line and are listed in .git/info/exclude, unless instructions.commit is
on. --repo <dir> picks another project.
`

// instrDeps is what the command needs from outside (tests replace it).
type instrDeps struct {
	c           *core.Core
	in          io.Reader
	interactive bool
}

type instrFlags struct {
	json, dryRun, yes, replace bool
	repo                       string
	args                       []string
}

func parseInstrFlags(argv []string) (instrFlags, error) {
	var f instrFlags
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "--json":
			f.json = true
		case a == "--dry-run":
			f.dryRun = true
		case a == "-y" || a == "--yes":
			f.yes = true
		case a == "--replace":
			f.replace = true
		case a == "--repo":
			if i+1 >= len(argv) {
				return f, errors.New("--repo needs a directory")
			}
			i++
			f.repo = argv[i]
		case strings.HasPrefix(a, "--repo="):
			f.repo = a[len("--repo="):]
		case a == "--":
			f.args = append(f.args, argv[i+1:]...)
			return f, nil
		case strings.HasPrefix(a, "-") && len(a) > 1:
			return f, fmt.Errorf("unknown option %s", a)
		default:
			f.args = append(f.args, a)
		}
	}
	return f, nil
}

func instructionsCmd(argv []string, stdout, stderr io.Writer) int {
	d := instrDeps{c: core.New(), in: os.Stdin, interactive: term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())}
	return instructionsRun(d, argv, stdout, stderr)
}

func instructionsRun(d instrDeps, argv []string, stdout, stderr io.Writer) int {
	if len(argv) > 0 && (argv[0] == "-h" || argv[0] == "--help" || argv[0] == "help") {
		fmt.Fprint(stdout, instructionsUsage)
		return 0
	}
	cmd := "status"
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		cmd, argv = argv[0], argv[1:]
	}
	f, err := parseInstrFlags(argv)
	if err != nil {
		fmt.Fprintln(stderr, "afk instructions:", err)
		return 2
	}
	dir := f.repo
	if dir == "" {
		dir = d.c.Cwd
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		fmt.Fprintf(stderr, "afk instructions: %s is not a directory\n", dir)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	root := core.InstructionsRoot(dir)
	readers := d.c.InstructionReaders(ctx)
	fail := func(err error) int {
		fmt.Fprintln(stderr, "afk instructions:", err)
		return 1
	}
	switch cmd {
	case "status":
		if len(f.args) > 0 || f.dryRun || f.yes || f.replace {
			fmt.Fprintln(stderr, "afk instructions: status takes only --json and --repo")
			return 2
		}
		st := instructions.Scan(root, readers)
		if f.json {
			return printJSON(stdout, stderr, struct {
				Schema string `json:"schema"`
				instructions.Status
			}{"afk-instructions/1", st})
		}
		fmt.Fprint(stdout, instructionsText(st))
		return 0
	case "sync":
		if len(f.args) > 0 || f.yes || f.replace {
			fmt.Fprintln(stderr, "afk instructions: sync takes only --dry-run, --json and --repo")
			return 2
		}
		plan, err := instructions.Plan(root, readers)
		if err != nil {
			return fail(err)
		}
		done := plan
		if !f.dryRun {
			var applyErr error
			done, applyErr = instructions.Apply(root, plan)
			if err := instrExclude(d.c, root, readers, done); err != nil {
				fmt.Fprintln(stderr, "afk: warning: couldn't update .git/info/exclude:", err)
			}
			if applyErr != nil {
				return applyFailed(stderr, applyErr, done)
			}
		}
		if done == nil {
			done = []instructions.Action{}
		}
		st := instructions.Scan(root, readers)
		if f.json {
			return printJSON(stdout, stderr, map[string]any{"schema": "afk-instructions-sync/1", "root": root, "dry_run": f.dryRun, "done": done, "harnesses": st.Rows})
		}
		for _, a := range done {
			fmt.Fprintf(stdout, "%s.\n", a.Wrote(map[bool]string{true: "Would write", false: "Wrote"}[f.dryRun]))
		}
		if len(done) == 0 {
			switch {
			case st.Source == "" && len(st.Files) == 0:
				fmt.Fprintf(stdout, "This project has no instructions file. Write an %s at %s and every CLI that reads it gets it.\n", instructions.Source, root)
			case st.Source == "":
				fmt.Fprintf(stdout, "This project has no %s yet, so there is nothing to write from.\n", instructions.Source)
			default:
				fmt.Fprintln(stdout, "Nothing to write.")
			}
		}
		fmt.Fprint(stdout, instructionsNext(st))
		return 0
	case "link", "adopt":
		if len(f.args) != 1 || f.json || (cmd == "link" && f.replace) {
			fmt.Fprintf(stderr, "afk instructions %s: needs one file, such as CLAUDE.md (afk instructions --help)\n", cmd)
			return 2
		}
		var plan []instructions.Action
		file := fileArg(root, d.c.Cwd, f.args[0], instructions.Names(readers))
		if cmd == "link" {
			plan, err = instructions.PlanLink(root, file, readers)
		} else {
			plan, err = instructions.PlanAdopt(root, file, readers, f.replace)
		}
		if errors.Is(err, instructions.ErrDiffers) {
			fmt.Fprintf(stderr, "afk instructions: this project already has an %[1]s that says something else. Either keep both (afk instructions link %[2]s adds a line to %[2]s that includes %[1]s), or replace %[1]s with the text of %[2]s (afk instructions adopt %[2]s --replace).\n", instructions.Source, f.args[0])
			return 1
		}
		if err != nil {
			return fail(err)
		}
		if len(plan) == 0 {
			fmt.Fprintf(stdout, "%s already includes %s. Nothing to change.\n", f.args[0], instructions.Source)
			return 0
		}
		// Every file a yes writes is in the plan, and so on this list.
		for _, a := range plan {
			fmt.Fprintf(stdout, "%s.\n", a.Says())
		}
		if f.dryRun {
			fmt.Fprintln(stdout, "Nothing was changed (--dry-run).")
			return 0
		}
		if !f.yes {
			if !d.interactive {
				fmt.Fprintf(stderr, "afk instructions: %s changes a file you wrote, so it asks first; pass -y to say yes here\n", cmd)
				return 1
			}
			fmt.Fprint(stdout, "Go ahead? [y/N] ")
			ans, _ := bufio.NewReader(d.in).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" {
				fmt.Fprintln(stdout, "Nothing was changed.")
				return 1
			}
		}
		done, applyErr := instructions.Apply(root, plan)
		if err := instrExclude(d.c, root, readers, done); err != nil {
			fmt.Fprintln(stderr, "afk: warning: couldn't update .git/info/exclude:", err)
		}
		if applyErr != nil {
			return applyFailed(stderr, applyErr, done)
		}
		fmt.Fprintln(stdout, "Done.")
		fmt.Fprint(stdout, instructionsNext(instructions.Scan(root, readers)))
		return 0
	}
	fmt.Fprintf(stderr, "afk instructions: unknown command %q\n%s", cmd, instructionsUsage)
	return 2
}

// applyFailed reports a plan that didn't run to its end: what went wrong
// and, when it stopped part way, the files written before it did.
func applyFailed(stderr io.Writer, err error, done []instructions.Action) int {
	fmt.Fprintln(stderr, "afk instructions:", err)
	if len(done) > 0 {
		var names []string
		for _, a := range done {
			names = append(names, a.Path)
		}
		fmt.Fprintf(stderr, "afk instructions: before that, AFK wrote %s\n", strings.Join(names, ", "))
	}
	return 1
}

// fileArg is a file named on the command line, as a path from the
// project's root. A name as afk instructions prints it (CLAUDE.md,
// .github/copilot-instructions.md) is that file of the project from any
// folder, since those names are paths from the root. Anything else is a
// path as a shell takes it, from the folder the command runs in: one that
// starts with ./ or ../, an absolute one, or a name that is a file there.
// Links in the folders on the way are followed, so a project reached
// through a linked folder is still this project. A path that leads out of
// the project is returned in full, for the refusal to name.
func fileArg(root, cwd, arg string, names []string) string {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return arg
	}
	// in is an absolute path as a path from the root ("" when it is not
	// inside). The file itself may be a link: only its folders are followed.
	in := func(abs string) string {
		dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
		if err != nil {
			return ""
		}
		rel, err := filepath.Rel(realRoot, filepath.Join(dir, filepath.Base(abs)))
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return ""
		}
		return rel
	}
	// named is a path that, as it is written, is one of the names a CLI
	// reads from the root: .claude/CLAUDE.md stays that name when .claude
	// is a link to another folder, since that is the name the CLI opens.
	// The root is found by what the folder is, not by how its path is
	// spelled: the shell's folder can reach the project through a link
	// (/var for /private/var on macOS).
	named := func(abs string) string {
		abs = filepath.Clean(abs)
		at, err := os.Stat(root)
		if err != nil {
			return ""
		}
		var dirs []string
		for dir := filepath.Dir(abs); ; dir = filepath.Dir(dir) {
			dirs = append(dirs, dir)
			if dir == filepath.Dir(dir) {
				break
			}
		}
		// From the outermost folder in, so the most of what was written
		// is kept as the name.
		for i := len(dirs) - 1; i >= 0; i-- {
			fi, err := os.Stat(dirs[i])
			if err != nil || !os.SameFile(fi, at) {
				continue
			}
			rel, err := filepath.Rel(dirs[i], abs)
			if err != nil {
				continue
			}
			for _, n := range names {
				if strings.EqualFold(n, filepath.ToSlash(rel)) {
					return rel
				}
			}
		}
		return ""
	}
	if filepath.IsAbs(arg) {
		if rel := named(arg); rel != "" {
			return rel
		}
		if rel := in(arg); rel != "" {
			return rel
		}
		return arg
	}
	slashed := filepath.ToSlash(arg)
	// A path with a . or .. in it is a path whether or not it starts with
	// one: from sub/, x/../CLAUDE.md is sub/CLAUDE.md to a shell, and when
	// that file isn't there the answer is that it isn't, not the root's.
	explicit := strings.HasPrefix(slashed, "./") || strings.HasPrefix(slashed, "../") || path.Clean(slashed) != slashed
	if !explicit {
		// Only the name as a CLI's manifest spells it is that file of the
		// project from any folder.
		for _, n := range names {
			if strings.EqualFold(n, slashed) {
				return arg
			}
		}
	}
	abs := filepath.Join(cwd, arg)
	if rel := named(abs); explicit && rel != "" {
		return rel
	}
	rel := in(abs)
	switch {
	case explicit && rel == "":
		return abs
	case explicit:
		return rel
	case rel != "":
		if _, err := os.Lstat(filepath.Join(realRoot, rel)); err == nil {
			return rel
		}
	}
	return arg
}

// instrExclude keeps .git/info/exclude in step with the files AFK wrote
// for a CLI: each new one is listed there, unless git already tracks it.
// A file that is no longer AFK's (someone edited it, or put their own in
// its place) is taken off the list, and with instructions.commit on so is
// every one of them. A file you wrote, or one that took the place of
// yours (adopt), is never listed. Only the names AFK itself writes files
// under are ever looked at: a line about any other file isn't AFK's.
func instrExclude(c *core.Core, root string, readers []instructions.Reader, wrote []instructions.Action) error {
	commit := false
	if s, err := c.LoadSettings(root); err == nil {
		commit = s.InstructionsCommit
	}
	var add, drop []string
	seen := map[string]bool{}
	for _, r := range readers {
		n := r.Writes
		if n == "" || n == instructions.Source || seen[n] {
			continue
		}
		seen[n] = true
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(n))); err != nil {
			continue
		}
		if commit || !instructions.WrittenByAFK(root, n) {
			drop = append(drop, "/"+n)
		}
	}
	if !commit {
		for _, a := range wrote {
			if a.Kind == "write" && !gitTracked(root, a.Path) {
				add = append(add, "/"+a.Path)
			}
		}
	}
	return gitExclude(root, add, drop, false)
}

// gitTracked reports whether git already tracks a file (false outside a
// repository or without git).
func gitTracked(root, rel string) bool {
	return exec.Command("git", "-C", root, "ls-files", "--error-unmatch", "--", rel).Run() == nil
}

// instructionMark is a state as the status table shows it.
func instructionMark(state string) string {
	switch state {
	case instructions.OK:
		return "ok"
	case instructions.None:
		return "-"
	case instructions.Unknown:
		return "unknown"
	}
	return "! " + state
}

// instructionsText is the status for people.
func instructionsText(st instructions.Status) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Project: %s\n", st.Root)
	switch {
	case st.Source != "":
		fmt.Fprintf(&b, "Source:  %s\n", st.Source)
	case len(st.Files) == 0:
		fmt.Fprintf(&b, "Source:  none. This project has no instructions file; write an %s here and every CLI that reads it gets it.\n", instructions.Source)
	default:
		fmt.Fprintf(&b, "Source:  no %s yet\n", instructions.Source)
	}
	if len(st.Files) > 0 {
		var fs []string
		for _, f := range st.Files {
			who := map[string]string{"you": "yours", "afk": "AFK's", "afk, edited": "AFK's, edited since"}[f.By]
			switch {
			case f.Path == st.Source:
				who = "the source"
			case f.Personal:
				who += ", personal"
			case f.Stale:
				who += ", out of date"
			}
			fs = append(fs, f.Path+" ("+who+")")
		}
		fmt.Fprintf(&b, "Files:   %s\n", strings.Join(fs, ", "))
	}
	if len(st.Rows) == 0 {
		b.WriteString("\nNo agent CLI is installed.\n")
		return b.String()
	}
	b.WriteString("\n")
	w := 3
	for _, r := range st.Rows {
		w = max(w, len(r.Harness))
	}
	for _, r := range st.Rows {
		fmt.Fprintf(&b, "%s%s%s\n", pad(r.Harness, w+2), pad(instructionMark(r.State), 12), r.Note)
	}
	b.WriteString(instructionsNext(st))
	return b.String()
}

// instructionsNext says what to run for the CLIs that would start
// without the project's instructions ("" when there are none).
func instructionsNext(st instructions.Status) string {
	var sync []string
	var plain []instructions.Row
	fixes := map[string][]string{} // "link CLAUDE.md" -> CLIs
	adopts := map[string]string{}  // and how its file would be adopted
	var order []string
	for _, r := range st.Rows {
		switch {
		case !r.Starts():
		case r.Fix == instructions.FixSync:
			sync = append(sync, r.Harness)
		case r.Fix == "":
			plain = append(plain, r)
		default:
			k := r.Fix + " " + r.File
			if fixes[k] == nil {
				order = append(order, k)
			}
			fixes[k] = append(fixes[k], r.Harness)
			adopts[k] = r.Adopt
		}
	}
	var b strings.Builder
	if len(sync)+len(order)+len(plain) > 0 {
		b.WriteString("\n")
	}
	if len(sync) > 0 {
		fmt.Fprintf(&b, "afk instructions sync writes the file %s %s.\n", strings.Join(sync, ", "), map[bool]string{true: "needs", false: "need"}[len(sync) == 1])
	}
	for _, k := range order {
		fix, file, _ := strings.Cut(k, " ")
		who := strings.Join(fixes[k], ", ")
		// Each command is printed as it runs: adopt with --replace when
		// the source says something else, and not at all when it would be
		// refused.
		replace := " --replace makes it the source instead, in place of what " + instructions.Source + " says now"
		switch {
		case fix == instructions.FixLink && adopts[k] == "":
			fmt.Fprintf(&b, "afk instructions link %s adds a line to %s that includes %s, for %s.\n", file, file, instructions.Source, who)
		case fix == instructions.FixLink && adopts[k] == instructions.AdoptReplace:
			fmt.Fprintf(&b, "afk instructions link %s adds a line to %s that includes %s, for %s. afk instructions adopt %s%s.\n", file, file, instructions.Source, who, file, replace)
		case fix == instructions.FixLink:
			fmt.Fprintf(&b, "afk instructions link %s adds a line to %s that includes %s, for %s. afk instructions adopt %s makes it the source instead.\n", file, file, instructions.Source, who, file)
		case adopts[k] == instructions.AdoptReplace:
			fmt.Fprintf(&b, "afk instructions adopt %s --replace makes %s the source, in place of what %s says now, for %s.\n", file, file, instructions.Source, who)
		default:
			fmt.Fprintf(&b, "afk instructions adopt %s makes %s the source (%s), for %s.\n", file, file, instructions.Source, who)
		}
	}
	for _, r := range plain {
		fmt.Fprintf(&b, "%s %s. There is nothing for AFK to write here.\n", r.Harness, r.Note)
	}
	return b.String()
}
