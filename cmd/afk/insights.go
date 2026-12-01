package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/harnessfiles"
	"github.com/homelab-0/agent-flow-kit/internal/insights"
	"github.com/homelab-0/agent-flow-kit/internal/instructions"
	"github.com/homelab-0/agent-flow-kit/internal/mcp"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

const insightsHelp = `Usage: afk insights [checks|usage] [--days <n>] [--repo <dir>] [--json]

Checks how your agent CLIs are set up and used against AFK's list of best
practices, and sums AFK's own run records by kind of task and model.

  checks   what each practice found, with the files and figures it rests
           on, what to do about it, and the source it comes from
  usage    runs, average tokens (where the CLI reported them), ratings
           and follow-ups for each kind of task, CLI and model
  (none)   both

Everything is read from what AFK already sees: each CLI's files, the
project's instruction files (the folder you are in, or --repo), skills,
MCP servers and AFK's run records. No conversation is read, nothing runs
and nothing changes. A figure a CLI didn't report is unknown, never a
guess. Budgets such as an instruction file's size are AFK's own defaults.

  --days <n>    look at the last n days of runs (default 30)
  --repo <dir>  the project whose instruction files count (default: the
                folder you are in)
  --json        the report as afk-insights/1
`

type insightsDeps struct {
	now    func() time.Time
	cwd    string
	gather func(repo string) (insights.Inputs, []string)
}

func insightsCmd(argv []string, stdout, stderr io.Writer) int {
	cwd, _ := os.Getwd()
	return runInsights(insightsDeps{now: time.Now, cwd: cwd, gather: gatherInsights}, argv, stdout, stderr)
}

func runInsights(d insightsDeps, argv []string, stdout, stderr io.Writer) int {
	what, asJSON, days, repoFlag := "", false, 30, ""
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "-h" || a == "--help" || a == "help" && i == 0:
			fmt.Fprint(stdout, insightsHelp)
			return 0
		case a == "--json":
			asJSON = true
		case a == "--days" || a == "--repo" || strings.HasPrefix(a, "--days=") || strings.HasPrefix(a, "--repo="):
			name, val, has := strings.Cut(a, "=")
			if !has {
				if i+1 >= len(argv) {
					fmt.Fprintf(stderr, "afk insights: %s needs a value\n", a)
					return 2
				}
				i++
				val = argv[i]
			}
			if name == "--repo" {
				repoFlag = val
				break
			}
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 || n > 3650 {
				fmt.Fprintln(stderr, "afk insights: --days takes a number of days from 1 to 3650")
				return 2
			}
			days = n
		case (a == "checks" || a == "usage") && what == "":
			what = a
		default:
			fmt.Fprintf(stderr, "afk insights: unknown argument %q\n\n%s", a, insightsHelp)
			return 2
		}
	}
	repo := repoFlag
	if repo == "" {
		repo = d.cwd
	}
	if repo != "" {
		abs, err := filepath.Abs(repo)
		if fi, serr := os.Stat(abs); err != nil || serr != nil || !fi.IsDir() {
			if repoFlag != "" {
				fmt.Fprintf(stderr, "afk insights: --repo %s is not a folder\n", repoFlag)
				return 1
			}
			abs = ""
		}
		repo = abs
	}
	ps, err := insights.Practices()
	if err != nil {
		fmt.Fprintln(stderr, "afk insights:", err)
		return 1
	}
	in, problems := d.gather(repo)
	in.Now, in.Repo = d.now(), repo
	for i := range ps {
		if _, ok := ps[i].Params["days"]; ok {
			ps[i].Params["days"] = float64(days)
		}
	}
	r := insights.Report{Schema: insights.Schema, Repo: repo, Days: days, Findings: []insights.Finding{}, Usage: []insights.Usage{}, Practices: ps, Problems: problems, SawCLIs: len(in.CLIs) > 0}
	if what != "usage" {
		r.Findings = insights.Check(ps, in)
	}
	if what != "checks" {
		r.Usage = insights.Summarise(in.Runs, in.Now.AddDate(0, 0, -days))
	}
	if asJSON {
		return printJSON(stdout, stderr, r)
	}
	fmt.Fprint(stdout, renderInsights(r, what))
	return 0
}

func renderInsights(r insights.Report, what string) string {
	var b strings.Builder
	if what != "usage" {
		switch {
		case len(r.Findings) == 0 && (len(r.Problems) > 0 || !r.SawCLIs):
			b.WriteString("No findings in what AFK could read; some of it couldn't be read (below).\n")
			if !r.SawCLIs {
				b.WriteString("No installed CLI was found.\n")
			}
		case len(r.Findings) == 0:
			fmt.Fprintf(&b, "All %d practices check out.\n", len(r.Practices))
		}
		for i, f := range r.Findings {
			if i > 0 {
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "%s\n  %s\n", f.Title, f.What)
			for _, e := range f.Evidence {
				fmt.Fprintf(&b, "    %s\n", e)
			}
			fmt.Fprintf(&b, "  fix: %s\n  why: %s\n  source: %s (checked %s)\n", f.Fix, f.Why, f.Source, f.Checked)
		}
	}
	if what != "checks" {
		if what == "" {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "Runs in the last %d days, by kind of task\n", r.Days)
		if len(r.Usage) == 0 {
			b.WriteString("  no runs recorded\n")
		}
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		if len(r.Usage) > 0 {
			fmt.Fprintln(tw, "  task\tcli\tmodel\truns\tavg tokens in/out\tsolved\tfollow-ups")
		}
		for _, u := range r.Usage {
			tok := "unknown"
			if u.In != nil && u.Out != nil {
				tok = fmt.Sprintf("%s / %s", tokText(int(*u.In)), tokText(int(*u.Out)))
				if u.TokenRuns < u.Runs {
					tok += fmt.Sprintf(" (%d of %d runs)", u.TokenRuns, u.Runs)
				}
			}
			solved := "not rated"
			if u.Rated > 0 {
				solved = fmt.Sprintf("%d of %d rated", u.Solved, u.Rated)
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%d\t%s\t%s\t%d\n", u.Task, orUnknown(u.Harness), orUnknown(u.Model), u.Runs, tok, solved, u.FollowUps)
		}
		_ = tw.Flush()
	}
	for _, p := range r.Problems {
		fmt.Fprintf(&b, "! %s\n", p)
	}
	return b.String()
}

// gatherInsights reads what the checks look at from this machine.
func gatherInsights(repo string) (insights.Inputs, []string) {
	var in insights.Inputs
	var problems []string
	if st, err := core.New().LoadSettings(repo); err == nil {
		in.Assist = st.Assist.Reasoning != "off"
	}
	he := harness.HostEnv()
	fd := hostHarnessFiles()
	files, err := fd.env.Scan(fd.targets, fd.unsupported)
	if err != nil {
		problems = append(problems, err.Error())
		files = &harnessfiles.Report{}
	}
	byCLI := map[string]*insights.CLI{}
	var order []string
	add := func(name, display string) *insights.CLI {
		if c := byCLI[name]; c != nil {
			return c
		}
		c := &insights.CLI{Harness: name, Display: display}
		byCLI[name] = c
		order = append(order, name)
		return c
	}
	for _, h := range files.Harnesses {
		c := add(h.Harness, h.Display)
		if m, ok := harness.ManifestFor(h.Harness); ok {
			// Only where the agent's file is the one place its model is
			// set: OpenCode can set it in opencode.json too.
			c.SubagentModels = slices.Contains(m.Subagents.Ways, "agent-file") && !slices.Contains(m.Subagents.Ways, "config")
		}
		if h.Harness == "claude" && os.Getenv("CLAUDE_CODE_SUBAGENT_MODEL") != "" {
			// Every sub-agent with no model of its own runs on this one.
			c.SubagentModels = false
		}
		for _, it := range h.Items {
			switch {
			case it.Kind == harnessfiles.KindInstructions && it.Exists:
				c.Instructions = append(c.Instructions, insights.File{Path: it.Path, Bytes: it.Bytes, Lines: it.Lines})
			case it.Kind == harnessfiles.KindAgent && it.Exists:
				c.Agents = append(c.Agents, insights.Agent{Name: it.Name, Path: it.Path, Model: it.Model})
			}
		}
		for _, s := range h.Settings {
			if s.Set && slices.Contains(s.Loosens, s.Value) {
				c.Loosened = append(c.Loosened, insights.Setting{Name: s.Name, Value: s.Value, File: h.SettingsFile})
			}
		}
	}
	r := harness.Discover(context.Background(), he, harness.Options{SkipVersion: true})
	for _, h := range r.Installed() {
		add(h.Name, h.Display)
	}
	if repo != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		root := core.InstructionsRoot(repo)
		st := instructions.Scan(root, core.New().InstructionReaders(ctx))
		cancel()
		for _, row := range st.Rows {
			in.Project = append(in.Project, insights.ProjectRow{Harness: row.Harness, State: row.State, Note: row.Note, Fix: instructionsFix(row)})
			c := byCLI[row.Harness]
			if c == nil || row.State == instructions.Unknown {
				continue
			}
			for _, name := range row.Reads {
				p := filepath.Join(root, filepath.FromSlash(name))
				if f, ok := sizeOf(p); ok {
					c.Instructions = append(c.Instructions, f)
				}
			}
		}
	}
	if md, err := hostMCP(); err == nil {
		for _, t := range md.targets {
			c := byCLI[t.Harness]
			if c == nil {
				continue
			}
			names, err := mcp.InFile(t)
			if err != nil {
				problems = append(problems, "MCP servers of "+t.Harness+": "+err.Error())
				continue
			}
			c.MCP = append(c.MCP, names...)
		}
	} else {
		problems = append(problems, "MCP servers: "+err.Error())
	}
	for _, name := range order {
		c := byCLI[name]
		slices.Sort(c.MCP)
		c.MCP = slices.Compact(c.MCP)
		c.Instructions = sameFilesOnce(c.Instructions)
		in.CLIs = append(in.CLIs, *c)
	}
	sd := hostSkills()
	if names, err := sd.env.CentralSkills(); err == nil {
		for _, n := range names {
			p := filepath.Join(sd.env.Central, n, "SKILL.md")
			if desc, ok := skillDescription(p); ok {
				in.Skills = append(in.Skills, insights.Skill{Name: n, Path: p, DescChars: utf8.RuneCountInString(desc)})
			}
		}
	}
	if dir, err := runrec.Dir(); err == nil {
		in.Runs = runrec.LoadAll(dir, time.Now().AddDate(-10, 0, 0))
	}
	return in, problems
}

func sizeOf(p string) (insights.File, bool) {
	f, err := os.Open(p)
	if err != nil {
		return insights.File{}, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return insights.File{}, false
	}
	lines, last := 0, byte('\n')
	buf := make([]byte, 64*1024)
	for {
		n, err := f.Read(buf)
		for _, c := range buf[:n] {
			if c == '\n' {
				lines++
			}
		}
		if n > 0 {
			last = buf[n-1]
		}
		if err != nil {
			break
		}
	}
	if fi.Size() > 0 && last != '\n' {
		lines++
	}
	return insights.File{Path: p, Bytes: fi.Size(), Lines: lines}, true
}

// sameFilesOnce keeps one of files that are the same file on disk (the
// global CLAUDE.md seen again as a project file from the home folder, or
// CLAUDE.md linked to AGENTS.md).
func sameFilesOnce(fs []insights.File) []insights.File {
	var out []insights.File
	var seen []os.FileInfo
	for _, f := range fs {
		fi, err := os.Stat(f.Path)
		if err == nil && slices.ContainsFunc(seen, func(o os.FileInfo) bool { return os.SameFile(o, fi) }) {
			continue
		}
		if err == nil {
			seen = append(seen, fi)
		}
		out = append(out, f)
	}
	return out
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// skillDescription is the description: line of a SKILL.md's front
// matter, folded lines included.
func skillDescription(p string) (string, bool) {
	f, err := os.Open(p)
	if err != nil {
		return "", false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "---" {
		return "", false
	}
	var desc []string
	in := false
	for sc.Scan() {
		l := sc.Text()
		if strings.TrimSpace(l) == "---" {
			break
		}
		if in && (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") || strings.TrimSpace(l) == "") {
			if t := strings.TrimSpace(l); t != "" {
				desc = append(desc, t)
			}
			continue
		}
		in = false
		if v, ok := strings.CutPrefix(l, "description:"); ok {
			v = strings.TrimSpace(v)
			if v == ">" || v == "|" || v == ">-" || v == "|-" {
				v = ""
			}
			desc = append(desc, strings.Trim(v, `"'`))
			in = true
		}
	}
	s := strings.TrimSpace(strings.Join(desc, " "))
	return s, s != ""
}

// isInsightsCommand says argv is afk insights: the word on its own or
// with its own words and options only, so a prompt such as "insights on
// the parser" is still routed as a prompt.
func isInsightsCommand(argv []string) bool {
	if len(argv) == 0 || argv[0] != "insights" {
		return false
	}
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "checks", a == "usage", a == "--json", a == "-h", a == "--help", a == "help" && i == 1,
			strings.HasPrefix(a, "--days="), strings.HasPrefix(a, "--repo="):
		case a == "--days", a == "--repo":
			i++
		default:
			return false
		}
	}
	return true
}

// instructionsFix is the command that fixes a CLI's project instructions.
func instructionsFix(r instructions.Row) string {
	switch r.Fix {
	case instructions.FixSync:
		return "afk instructions sync"
	case instructions.FixLink, instructions.FixAdopt:
		if r.File != "" {
			return "afk instructions " + r.Fix + " " + r.File
		}
	}
	if r.Fix != "" {
		return "afk instructions " + r.Fix
	}
	return ""
}
