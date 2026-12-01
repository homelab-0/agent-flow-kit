package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/harnessfiles"
	"github.com/homelab-0/agent-flow-kit/internal/mcp"
	"github.com/homelab-0/agent-flow-kit/internal/skills"
)

const adoptHelp = `Usage: afk harness adopt [--dry-run] [--json] [-y] [--only mcp,skills,files]
                         [--pick <skill>=<cli> ...]

Brings what your CLIs already have under AFK's management, for a machine
that ran Claude Code, Codex and the others before AFK:

  MCP servers  in a CLI's config but not in AFK's mcp.toml are added to
               it (by name for any token: values are never copied)
  skills       in a CLI's skills folder but not among AFK's central skills
               are copied into ~/.config/afk/skills
  files        each CLI's global instructions, sub-agents and settings
               file are noted as they are, so a later edit shows

Everything is listed first, and nothing happens without a yes. Nothing in
a CLI's own files changes: afk mcp sync and afk skills sync hand the
servers and skills to your other CLIs when you run them.

  --dry-run    list what would be adopted, change nothing
  --json       the list (and what was done) as afk-adopt/1
  -y, --yes    don't ask (also needed with --json)
  --only       only these kinds
  --pick s=c   when the CLIs' copies of skill s differ, keep c's. In a
               terminal AFK asks; with -y, or without a terminal, a skill
               whose copies differ is skipped unless picked
`

type adoptDeps struct {
	mcp         mcpDeps
	skills      skillsDeps
	files       harnessFilesDeps
	in          io.Reader
	interactive bool
}

func hostAdopt() (adoptDeps, error) {
	m, err := hostMCP()
	if err != nil {
		return adoptDeps{}, err
	}
	return adoptDeps{mcp: m, skills: hostSkills(), files: hostHarnessFiles(), in: os.Stdin,
		interactive: term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())}, nil
}

// AdoptSchema is the JSON schema of afk harness adopt.
const AdoptSchema = "afk-adopt/1"

type adoptPlan struct {
	Schema string              `json:"schema"`
	MCP    []mcp.Found         `json:"mcp"`
	Skills []skills.FoundSkill `json:"skills"`
	Files  []harnessfiles.Item `json:"files"`
	Done   *adoptDone          `json:"done,omitempty"`
	picks  map[string]string   // skill -> CLI whose copy wins
	kinds  map[string]bool     // what --only keeps
}

type adoptDone struct {
	MCP     []string `json:"mcp"`
	Skills  []string `json:"skills"`
	Files   []string `json:"files"`
	Skipped []string `json:"skipped"`
	Failed  []string `json:"failed"`
}

func harnessAdoptCmd(argv []string, stdout, stderr io.Writer) int {
	for _, a := range argv {
		if a == "-h" || a == "--help" {
			fmt.Fprint(stdout, adoptHelp)
			return 0
		}
	}
	d, err := hostAdopt()
	if err != nil {
		fmt.Fprintln(stderr, "afk harness adopt:", err)
		return 1
	}
	return runAdopt(d, argv, stdout, stderr)
}

func runAdopt(d adoptDeps, argv []string, stdout, stderr io.Writer) int {
	usage := func(msg string) int {
		fmt.Fprintf(stderr, "afk harness adopt: %s\n\n%s", msg, adoptHelp)
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "afk harness adopt:", err)
		return 1
	}
	dry, asJSON, yes := false, false, false
	picks := map[string]string{}
	kinds := map[string]bool{"mcp": true, "skills": true, "files": true}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		name, val, hasVal := strings.Cut(a, "=")
		next := func() (string, bool) {
			if hasVal {
				return val, true
			}
			if i+1 < len(argv) {
				i++
				return argv[i], true
			}
			return "", false
		}
		switch name {
		case "--dry-run", "-n":
			dry = true
		case "--json":
			asJSON = true
		case "-y", "--yes":
			yes = true
		case "--only":
			v, ok := next()
			if !ok {
				return usage("--only needs mcp, skills or files")
			}
			kinds = map[string]bool{}
			for _, k := range strings.Split(v, ",") {
				k = strings.TrimSpace(k)
				if k != "mcp" && k != "skills" && k != "files" {
					return usage(fmt.Sprintf("--only takes mcp, skills or files, not %q", k))
				}
				kinds[k] = true
			}
		case "--pick":
			v, ok := next()
			s, c, ok2 := strings.Cut(v, "=")
			if !ok || !ok2 || s == "" || c == "" {
				return usage("--pick takes <skill>=<cli>")
			}
			picks[s] = c
		default:
			return usage(fmt.Sprintf("unknown argument %q", a))
		}
	}
	p, err := d.plan(kinds)
	if err != nil {
		return fail(err)
	}
	p.picks = picks
	if kinds["skills"] {
		if err := p.checkPicks(); err != nil {
			return usage(err.Error())
		}
	}
	if p.empty() {
		if asJSON {
			return printJSON(stdout, stderr, p)
		}
		fmt.Fprintln(stdout, "Nothing to adopt: AFK already manages everything your CLIs have, or they have nothing it can take.")
		return 0
	}
	if !asJSON {
		fmt.Fprint(stdout, adoptText(p))
	}
	if dry {
		if asJSON {
			return printJSON(stdout, stderr, p)
		}
		fmt.Fprintln(stdout, "(dry run: nothing changed)")
		return 0
	}
	switch {
	case !yes && asJSON:
		return usage("--json needs -y, or --dry-run to only list")
	case !yes && !d.interactive:
		return usage("adopting changes AFK's lists; run it in a terminal, or add -y (--dry-run shows the list)")
	}
	rd := bufio.NewReader(d.in)
	// A skill whose copies differ needs a pick before the yes. With -y
	// nothing is asked: such a skill is skipped unless --pick names one.
	for _, s := range p.Skills {
		if yes || !s.Differs || s.Why != "" || p.picks[s.Name] != "" {
			continue
		}
		var usable []skills.Copy
		for _, c := range s.Copies {
			if c.Why == "" {
				usable = append(usable, c)
			}
		}
		fmt.Fprintf(stdout, "\nThe copies of %s differ. Keep which one?\n", s.Name)
		for i, c := range usable {
			fmt.Fprintf(stdout, "  %d  %s  %s\n", i+1, c.Harness, c.Path)
		}
		fmt.Fprint(stdout, "Number, or Enter to skip it: ")
		line, _ := rd.ReadString('\n')
		if n, err := strconv.Atoi(strings.TrimSpace(line)); err == nil && n >= 1 && n <= len(usable) {
			p.picks[s.Name] = usable[n-1].Harness
		}
	}
	if !yes {
		fmt.Fprint(stdout, "\nAdopt all of this? [y/N] ")
		line, _ := rd.ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Fprintln(stdout, "Nothing changed.")
			return 0
		}
	}
	done, err := d.apply(p)
	p.Done = done
	if asJSON {
		if code := printJSON(stdout, stderr, p); code != 0 {
			return code
		}
	} else if done != nil {
		fmt.Fprint(stdout, doneText(done))
	}
	if err != nil {
		return fail(err)
	}
	if done != nil && len(done.Failed) > 0 {
		return 1
	}
	return 0
}

// checkPicks says a --pick names a skill to adopt and a CLI with a copy
// of it AFK can take.
func (p *adoptPlan) checkPicks() error {
	for name, cli := range p.picks {
		var s *skills.FoundSkill
		for i := range p.Skills {
			if p.Skills[i].Name == name {
				s = &p.Skills[i]
			}
		}
		if s == nil {
			return fmt.Errorf("--pick %s=%s: no CLI has a skill called %s for AFK to adopt", name, cli, name)
		}
		ok := false
		for _, c := range s.Copies {
			ok = ok || c.Harness == cli && c.Why == ""
		}
		if !ok {
			return fmt.Errorf("--pick %s=%s: %s has no copy of %s AFK can take", name, cli, cli, name)
		}
	}
	return nil
}

// plan lists what the CLIs have that AFK doesn't manage yet.
func (d adoptDeps) plan(kinds map[string]bool) (*adoptPlan, error) {
	p := &adoptPlan{Schema: AdoptSchema, MCP: []mcp.Found{}, Skills: []skills.FoundSkill{}, Files: []harnessfiles.Item{}, kinds: kinds}
	if kinds["mcp"] {
		f, err := d.mcp.env.Found(d.mcp.targets)
		if err != nil {
			return nil, fmt.Errorf("MCP servers: %w", err)
		}
		if f != nil {
			p.MCP = f
		}
	}
	if kinds["skills"] {
		f, err := d.skills.env.Found(d.skills.targets)
		if err != nil {
			return nil, fmt.Errorf("skills: %w", err)
		}
		p.Skills = f
	}
	if kinds["files"] {
		r, err := d.files.env.Scan(d.files.targets, nil)
		if err != nil {
			return nil, fmt.Errorf("files: %w", err)
		}
		for _, h := range r.Harnesses {
			for _, it := range h.Items {
				if it.Exists && (!it.Managed || it.Changed) {
					p.Files = append(p.Files, it)
				}
			}
		}
	}
	return p, nil
}

func (p *adoptPlan) empty() bool { return len(p.MCP)+len(p.Skills)+len(p.Files) == 0 }

func adoptText(p *adoptPlan) string {
	var b strings.Builder
	if len(p.MCP) > 0 {
		fmt.Fprintf(&b, "MCP servers to add to AFK's list (%d)\n", len(p.MCP))
		for _, f := range p.MCP {
			fmt.Fprintf(&b, "  %-20s %s  in %s", f.Name, f.Where(), strings.Join(f.In, ", "))
			switch {
			case f.Why != "":
				fmt.Fprintf(&b, "  (skipped: %s)", f.Why)
			case f.Differs:
				fmt.Fprintf(&b, "  (the CLIs' entries differ; %s's is taken)", f.In[0])
			}
			if len(f.Left) > 0 {
				fmt.Fprintf(&b, "  not copied: %s", strings.Join(f.Left, ", "))
			}
			b.WriteByte('\n')
		}
	}
	if len(p.Skills) > 0 {
		fmt.Fprintf(&b, "Skills to copy into AFK's central skills (%d)\n", len(p.Skills))
		for _, s := range p.Skills {
			var in []string
			for _, c := range s.Copies {
				in = append(in, c.Harness)
			}
			fmt.Fprintf(&b, "  %-20s in %s", s.Name, strings.Join(in, ", "))
			switch {
			case s.Why != "":
				fmt.Fprintf(&b, "  (can't be taken: %s)", s.Why)
			case p.picks[s.Name] != "":
				fmt.Fprintf(&b, "  (keeping %s's copy)", p.picks[s.Name])
			case s.Differs:
				b.WriteString("  (the copies differ: pick one)")
			}
			for _, c := range s.Copies {
				if c.Why != "" {
					fmt.Fprintf(&b, "  (%s's copy can't be taken: %s)", c.Harness, c.Why)
				}
			}
			b.WriteByte('\n')
		}
	}
	if len(p.Files) > 0 {
		fmt.Fprintf(&b, "Files to note as they are (%d)\n", len(p.Files))
		for _, it := range p.Files {
			label := it.Kind
			if it.Kind == harnessfiles.KindAgent {
				label = "agent " + it.Name
			}
			fmt.Fprintf(&b, "  %-9s %-20s %s", it.Harness, label, it.Path)
			if it.Changed {
				b.WriteString("  (changed outside AFK since it was noted)")
			}
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// apply adopts everything in the plan it can. One thing failing doesn't
// stop the rest; what failed is listed, and the command exits 1.
func (d adoptDeps) apply(p *adoptPlan) (*adoptDone, error) {
	done := &adoptDone{MCP: []string{}, Skills: []string{}, Files: []string{}, Skipped: []string{}, Failed: []string{}}
	for _, f := range p.MCP {
		if f.Why != "" {
			done.Skipped = append(done.Skipped, "MCP server "+f.Name+": "+f.Why)
			continue
		}
		added, err := d.mcp.env.Import(d.mcp.targets, []string{f.Name})
		switch {
		case len(added) > 0:
			done.MCP = append(done.MCP, added...)
		case err != nil && d.mcp.listed(f.Name):
			done.Skipped = append(done.Skipped, "MCP server "+f.Name+": it is in mcp.toml already")
		case err != nil:
			done.Failed = append(done.Failed, "MCP server "+f.Name+": "+err.Error())
		}
	}
	for _, s := range p.Skills {
		from := p.picks[s.Name]
		switch {
		case s.Why != "":
			done.Skipped = append(done.Skipped, "skill "+s.Name+": "+s.Why)
			continue
		case s.Differs && from == "":
			done.Skipped = append(done.Skipped, "skill "+s.Name+": its copies differ and none was picked")
			continue
		}
		if err := d.skills.env.Import(d.skills.targets, s.Name, from); err != nil {
			done.Failed = append(done.Failed, "skill "+s.Name+": "+err.Error())
			continue
		}
		done.Skills = append(done.Skills, s.Name)
	}
	var paths []string
	for _, it := range p.Files {
		paths = append(paths, it.Path)
	}
	if len(paths) > 0 {
		if err := d.files.env.Record(d.files.targets, paths...); err != nil {
			done.Failed = append(done.Failed, "files: "+err.Error())
		} else {
			done.Files = paths
		}
	}
	sort.Strings(done.Skipped)
	return done, nil
}

// listed says mcp.toml has a server of that name now.
func (d mcpDeps) listed(name string) bool {
	s, err := d.env.Scan(d.targets)
	if err != nil {
		return false
	}
	for _, x := range s.Servers {
		if x.Name == name {
			return true
		}
	}
	return false
}

func doneText(d *adoptDone) string {
	var b strings.Builder
	b.WriteByte('\n')
	if len(d.MCP) > 0 {
		fmt.Fprintf(&b, "Added to mcp.toml: %s. afk mcp sync gives them to your other CLIs.\n", strings.Join(d.MCP, ", "))
	}
	if len(d.Skills) > 0 {
		fmt.Fprintf(&b, "Copied into AFK's central skills: %s. afk skills sync gives them to your other CLIs.\n", strings.Join(d.Skills, ", "))
	}
	if len(d.Files) > 0 {
		fmt.Fprintf(&b, "Noted %s as they are; an edit made in a CLI from now on shows as changed.\n", plural(len(d.Files), "file"))
	}
	for _, s := range d.Skipped {
		fmt.Fprintf(&b, "Skipped %s\n", s)
	}
	for _, s := range d.Failed {
		fmt.Fprintf(&b, "Failed %s\n", s)
	}
	if len(d.MCP)+len(d.Skills)+len(d.Files)+len(d.Skipped)+len(d.Failed) == 0 {
		b.WriteString("Nothing changed.\n")
	}
	return b.String()
}
