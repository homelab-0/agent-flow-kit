package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/harnessfiles"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

const harnessFilesHelp = `Usage: afk harness files [<cli>] [--json]
       afk harness files show <cli> instructions|persona|settings|agent <name>
       afk harness files edit <cli> instructions|persona|settings|agent <name>
       afk harness files adopt [<cli>]
       afk harness files forget <cli> instructions|persona|settings|agent <name>
       afk harness settings <cli> [--json]
       afk harness settings <cli> <setting> <value>
       afk harness settings <cli> unset <setting>

Each agent CLI keeps its own files outside your repositories: a global
instruction file (~/.claude/CLAUDE.md, ~/.codex/AGENTS.md, ...), its
sub-agent definitions, a persona file where it has one, and a settings
file. AFK shows and edits them where the CLI keeps them, through that
CLI's harness module. Nothing is copied to a central place.

  files     each CLI's files: size in bytes and lines, each agent's model,
            and whether the file changed outside AFK since AFK last wrote
            or adopted it
  show      print a file
  edit      open a copy in $VISUAL/$EDITOR and put it in place when you
            save; the file is backed up first, a settings file must still
            parse, and a new agent starts from a short template
  adopt     note each file as it is now, so a later edit made in the CLI
            shows as changed (nothing is written to the CLI's files)
  forget    stop noting a file; the file is left as it is
  settings  the settings the CLI's module declares (model, permissions,
            ...) and what its file says; set or unset one in place. Keys
            AFK doesn't declare are listed by name only, to edit in the CLI

A JSON settings file keeps its other keys in their order; in a TOML file
only that key's line changes, so comments stay. Every write is backed up
under ~/.local/state/afk/backups/files, read back, and put back if it
didn't come out right. A value that lets the CLI do more without asking
(bypassPermissions, approval never, ...) gets a warning, never a block.
Change settings while the CLI is idle: some CLIs rewrite their own file
while they run.
`

type harnessFilesDeps struct {
	env         harnessfiles.Env
	targets     []harnessfiles.Target
	unsupported []string
	// edit runs the editor on a path (tests replace it).
	edit func(path string) error
	// repo is the project the control panel was started for ("" for
	// the folder AFK runs in).
	repo string
}

func hostHarnessFiles() harnessFilesDeps {
	he := harness.HostEnv()
	t, u := harnessFileTargets(he)
	return harnessFilesDeps{
		env:     harnessfiles.Env{State: filepath.Join(statedir.Dir(he.Home, os.Getenv), "files.json")},
		targets: t, unsupported: u,
		edit: func(p string) error {
			c := editorCmd(p)
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			return c.Run()
		},
	}
}

// harnessFileTargets is every installed CLI whose module names its
// files, and the installed CLIs whose module names none.
func harnessFileTargets(he harness.Env) (targets []harnessfiles.Target, unsupported []string) {
	r := harness.Discover(context.Background(), he, harness.Options{SkipVersion: true})
	for _, h := range r.Installed() {
		m, ok := harness.ManifestFor(h.Name)
		if !ok || !m.Files.Known() {
			unsupported = append(unsupported, h.Name)
			continue
		}
		targets = append(targets, harnessfiles.Target{Harness: h.Name, Display: h.Display, Files: m.FilesIn(he)})
	}
	return targets, unsupported
}

func harnessFilesCmd(argv []string, stdout, stderr io.Writer) int {
	return runHarnessFiles(hostHarnessFiles(), argv, stdout, stderr)
}

func harnessSettingsCmd(argv []string, stdout, stderr io.Writer) int {
	return runHarnessSettings(hostHarnessFiles(), argv, stdout, stderr)
}

// splitFlags takes --json and -h out of argv.
func splitFlags(argv []string) (args []string, asJSON, help bool) {
	for i, a := range argv {
		switch {
		case a == "--json":
			asJSON = true
		case a == "-h" || a == "--help" || a == "help" && i == 0:
			// "help" counts only first: an agent may be called help.
			help = true
		default:
			args = append(args, a)
		}
	}
	return args, asJSON, help
}

func (d harnessFilesDeps) target(name string) (harnessfiles.Target, error) {
	if t, ok := harnessfiles.Find(d.targets, name); ok {
		return t, nil
	}
	for _, u := range d.unsupported {
		if u == name {
			return harnessfiles.Target{}, fmt.Errorf("AFK's %s module doesn't name its files yet", name)
		}
	}
	return harnessfiles.Target{}, fmt.Errorf("%s isn't an installed CLI AFK knows the files of", name)
}

// fileArgs reads "<cli> <kind> [name]".
func (d harnessFilesDeps) fileArgs(args []string) (harnessfiles.Target, string, string, error) {
	if len(args) < 2 {
		return harnessfiles.Target{}, "", "", errors.New("needs a CLI and what to open: instructions, persona, settings or agent <name>")
	}
	t, err := d.target(args[0])
	if err != nil {
		return t, "", "", err
	}
	kind, name := args[1], ""
	if kind == harnessfiles.KindAgent {
		if len(args) != 3 {
			return t, "", "", errors.New("agent needs the agent's name")
		}
		name = args[2]
	} else if len(args) != 2 {
		return t, "", "", fmt.Errorf("unexpected %q", args[2])
	}
	p, err := harnessfiles.Path(t, kind, name)
	return t, kind, p, err
}

func runHarnessFiles(d harnessFilesDeps, argv []string, stdout, stderr io.Writer) int {
	args, asJSON, help := splitFlags(argv)
	if help {
		fmt.Fprint(stdout, harnessFilesHelp)
		return 0
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "afk harness files:", err)
		return 1
	}
	sub := "list"
	if len(args) > 0 {
		switch args[0] {
		case "show", "edit", "adopt", "forget", "list", "ls":
			sub, args = args[0], args[1:]
		}
	}
	switch sub {
	case "show":
		_, _, p, err := d.fileArgs(args)
		if err != nil {
			return fail(err)
		}
		b, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			return fail(fmt.Errorf("%s doesn't exist yet", p))
		}
		if err != nil {
			return fail(err)
		}
		_, _ = stdout.Write(b)
		return 0
	case "edit":
		t, kind, p, err := d.fileArgs(args)
		if err != nil {
			return fail(err)
		}
		changed, backup, err := d.editFile(t, kind, p, args)
		if err != nil {
			if changed {
				// The file was written; only noting it failed.
				fmt.Fprintf(stdout, "Wrote %s.", p)
				if backup != "" {
					fmt.Fprintf(stdout, " The old one is in %s.", backup)
				}
				fmt.Fprintln(stdout)
			}
			return fail(err)
		}
		if !changed {
			fmt.Fprintln(stdout, "No change.")
			return 0
		}
		fmt.Fprintf(stdout, "Wrote %s.", p)
		if backup != "" {
			fmt.Fprintf(stdout, " The old one is in %s.", backup)
		}
		fmt.Fprintln(stdout)
		return 0
	case "forget":
		_, _, p, err := d.fileArgs(args)
		if err != nil {
			return fail(err)
		}
		if err := d.env.Forget(p); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "AFK no longer notes %s. The file is as it was.\n", p)
		return 0
	}
	targets := d.targets
	if len(args) > 1 {
		return fail(fmt.Errorf("unexpected %q", args[1]))
	}
	if len(args) == 1 {
		t, err := d.target(args[0])
		if err != nil {
			return fail(err)
		}
		targets = []harnessfiles.Target{t}
	}
	r, err := d.env.Scan(targets, d.unsupported)
	if err != nil {
		return fail(err)
	}
	if sub == "adopt" {
		var paths []string
		for _, h := range r.Harnesses {
			for _, it := range h.Items {
				if it.Exists && (!it.Managed || it.Changed) {
					paths = append(paths, it.Path)
				}
			}
		}
		if len(paths) == 0 {
			fmt.Fprintln(stdout, "Nothing new to adopt.")
			return 0
		}
		if err := d.env.Record(d.targets, paths...); err != nil {
			return fail(err)
		}
		for _, p := range paths {
			fmt.Fprintln(stdout, "adopted", p)
		}
		fmt.Fprintln(stdout, "Nothing in these files changed. An edit made in the CLI from now on shows as changed outside AFK.")
		return 0
	}
	if asJSON {
		return printJSON(stdout, stderr, r)
	}
	fmt.Fprint(stdout, filesText(r))
	return 0
}

// editFile edits a copy and puts it in place when it changed. A
// settings file must still parse. If the file changed while the editor
// was open, nothing is written and the edited copy is kept for you.
func (d harnessFilesDeps) editFile(t harnessfiles.Target, kind, p string, args []string) (bool, string, error) {
	cur, err := os.ReadFile(p)
	isNew := errors.Is(err, os.ErrNotExist)
	if err != nil && !isNew {
		return false, "", err
	}
	start := cur
	if isNew && kind == harnessfiles.KindAgent {
		start = harnessfiles.AgentTemplate(args[2])
	}
	tmp, err := os.CreateTemp("", "afk-edit-*"+filepath.Ext(p))
	if err != nil {
		return false, "", err
	}
	keep := false
	defer func() {
		if !keep {
			os.Remove(tmp.Name())
		}
	}()
	if _, err := tmp.Write(start); err != nil {
		tmp.Close()
		return false, "", err
	}
	if err := tmp.Close(); err != nil {
		return false, "", err
	}
	if err := d.edit(tmp.Name()); err != nil {
		return false, "", fmt.Errorf("the editor failed: %w (nothing was written)", err)
	}
	out, err := os.ReadFile(tmp.Name())
	if err != nil {
		return false, "", err
	}
	// Nothing changed, or a new file left as its template or empty.
	if bytes.Equal(out, start) || isNew && len(bytes.TrimSpace(out)) == 0 {
		return false, "", nil
	}
	if kind == harnessfiles.KindSettings {
		if err := harnessfiles.Valid(t.Files.SettingsFormat, out); err != nil {
			keep = true
			return false, "", fmt.Errorf("%s wouldn't parse (%v), so it wasn't written; your edit is in %s", p, err, tmp.Name())
		}
	}
	backup, written, err := d.env.WriteEdited(t, p, cur, !isNew, out)
	switch {
	case errors.Is(err, harnessfiles.ErrChanged):
		keep = true
		return false, "", fmt.Errorf("%v, so nothing was written; your edit is in %s", err, tmp.Name())
	case err != nil && written:
		return true, backup, fmt.Errorf("couldn't note %s: %w", p, err)
	case err != nil:
		keep = true
		return false, "", fmt.Errorf("%w; your edit is in %s", err, tmp.Name())
	}
	return true, backup, nil
}

func filesText(r *harnessfiles.Report) string {
	var b strings.Builder
	for i, h := range r.Harnesses {
		if i > 0 {
			b.WriteByte('\n')
		}
		name := h.Display
		if name == "" {
			name = h.Harness
		}
		fmt.Fprintf(&b, "%s (%s)\n", name, h.Harness)
		for _, it := range h.Items {
			label := it.Kind
			if it.Kind == harnessfiles.KindAgent {
				label = "agent " + it.Name
			}
			if it.Title != "" {
				label += " (" + it.Title + ")"
			}
			state := "not there yet"
			if it.Exists {
				state = fmt.Sprintf("%d bytes, %d lines", it.Bytes, it.Lines)
			}
			fmt.Fprintf(&b, "  %-22s %s  %s", label, it.Path, state)
			if it.Model != "" {
				fmt.Fprintf(&b, "  model %s", it.Model)
			}
			switch {
			case it.Changed:
				b.WriteString("  changed outside AFK")
			case it.Managed:
				b.WriteString("  noted")
			}
			b.WriteByte('\n')
		}
		for _, v := range h.Settings {
			val := "(unset)"
			if v.Set {
				val = v.Value
			}
			fmt.Fprintf(&b, "  setting %-14s %s\n", v.Name, val)
		}
		if len(h.Other) > 0 {
			fmt.Fprintf(&b, "  other settings (edit in %s): %s\n", h.Harness, strings.Join(h.Other, ", "))
		}
		for _, p := range h.Problems {
			fmt.Fprintf(&b, "  problem: %s\n", p)
		}
	}
	if len(r.Harnesses) == 0 {
		b.WriteString("No installed CLI whose files AFK knows.\n")
	}
	if len(r.Unsupported) > 0 {
		fmt.Fprintf(&b, "\nAFK doesn't know the files of: %s\n", strings.Join(r.Unsupported, ", "))
	}
	return b.String()
}

func runHarnessSettings(d harnessFilesDeps, argv []string, stdout, stderr io.Writer) int {
	args, asJSON, help := splitFlags(argv)
	if help {
		fmt.Fprint(stdout, harnessFilesHelp)
		return 0
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "afk harness settings:", err)
		return code
	}
	if len(args) == 0 {
		return fail(2, errors.New("needs a CLI (afk harness settings claude)"))
	}
	t, err := d.target(args[0])
	if err != nil {
		return fail(1, err)
	}
	args = args[1:]
	switch {
	case len(args) == 0:
		r, err := d.env.Scan([]harnessfiles.Target{t}, nil)
		if err != nil {
			return fail(1, err)
		}
		h := r.Harnesses[0]
		if asJSON {
			return printJSON(stdout, stderr, h)
		}
		if h.SettingsFile == "" {
			fmt.Fprintf(stdout, "AFK doesn't know %s's settings file.\n", t.Harness)
			return 0
		}
		fmt.Fprintf(stdout, "%s\n", h.SettingsFile)
		for _, v := range h.Settings {
			val := "(unset)"
			if v.Set {
				val = v.Value
			}
			fmt.Fprintf(stdout, "  %-16s %-20s %s\n", v.Name, val, v.Note)
		}
		if len(h.Other) > 0 {
			fmt.Fprintf(stdout, "  other settings (edit in %s): %s\n", t.Harness, strings.Join(h.Other, ", "))
		}
		for _, p := range h.Problems {
			fmt.Fprintf(stdout, "  problem: %s\n", p)
		}
		return 0
	case len(args) == 2 && args[0] == "unset":
		ch, err := d.env.Set(t, args[1], "", true)
		if err != nil {
			return fail(1, err)
		}
		if asJSON {
			return printJSON(stdout, stderr, ch)
		}
		if !ch.WasSet {
			fmt.Fprintf(stdout, "%s isn't set in %s.\n", args[1], ch.File)
			return 0
		}
		fmt.Fprintf(stdout, "Removed %s (was %s) from %s.\n", args[1], ch.Before, ch.File)
		return 0
	case len(args) == 2:
		s, err := harnessfiles.Setting(t, args[0])
		if err != nil {
			return fail(1, err)
		}
		if harnessfiles.Loosens(s, args[1]) {
			fmt.Fprintf(stderr, "afk: warning: %s %s lets %s do more without asking you first. AFK writes it because you asked; afk trust explains the risk.\n", s.Name, args[1], t.Harness)
		}
		ch, err := d.env.Set(t, args[0], args[1], false)
		if err != nil {
			return fail(1, err)
		}
		if asJSON {
			return printJSON(stdout, stderr, ch)
		}
		was := "unset"
		if ch.WasSet {
			was = ch.Before
		}
		fmt.Fprintf(stdout, "Set %s to %s in %s (was %s).\n", args[0], ch.After, ch.File, was)
		if ch.Backup != "" {
			fmt.Fprintf(stdout, "The old file is in %s.\n", ch.Backup)
		}
		return 0
	}
	return fail(2, errors.New("takes <setting> <value> or unset <setting>"))
}
