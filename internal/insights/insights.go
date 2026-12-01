// Package insights checks how each agent CLI is set up and used against
// AFK's list of best practices, and sums AFK's own run records by kind of
// task and model. Every check is deterministic and works from what AFK
// already sees: each CLI's files, the project's instruction files,
// skills, MCP servers and AFK's run records. It never reads a
// conversation, and a figure a CLI didn't report is shown as unknown,
// never estimated.
package insights

import (
	"bytes"
	_ "embed"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

// Schema is the JSON schema name of a Report.
const Schema = "afk-insights/1"

//go:embed practices.toml
var builtin []byte

// Practice is one best practice and the check that looks for it.
type Practice struct {
	ID    string `toml:"id" json:"id"`
	Check string `toml:"check" json:"check"`
	Title string `toml:"title" json:"title"`
	Why   string `toml:"why" json:"why"`
	Fix   string `toml:"fix" json:"fix"`
	// Params are the check's budgets (AFK's own defaults).
	Params map[string]float64 `toml:"params" json:"params,omitempty"`
	// Source is what the practice rests on; Checked when it was last read.
	Source  string `toml:"source" json:"source"`
	Checked string `toml:"checked" json:"checked"`
}

func (p Practice) param(name string, def float64) float64 {
	if v, ok := p.Params[name]; ok {
		return v
	}
	return def
}

// Practices is AFK's built-in list.
func Practices() ([]Practice, error) { return parse(builtin) }

func parse(b []byte) ([]Practice, error) {
	var doc struct {
		Practice []Practice `toml:"practice"`
	}
	dec := toml.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("practices: %w", err)
	}
	seen := map[string]bool{}
	for _, p := range doc.Practice {
		switch {
		case p.ID == "" || p.Title == "" || p.Source == "" || p.Checked == "":
			return nil, fmt.Errorf("practices: %q needs an id, a title, a source and a checked date", p.ID)
		case seen[p.ID]:
			return nil, fmt.Errorf("practices: %s is listed twice", p.ID)
		case checks[p.Check] == nil:
			return nil, fmt.Errorf("practices: %s: AFK has no check called %q", p.ID, p.Check)
		}
		if _, err := time.Parse("2006-01-02", p.Checked); err != nil {
			return nil, fmt.Errorf("practices: %s: checked is a date (2006-01-02)", p.ID)
		}
		seen[p.ID] = true
	}
	return doc.Practice, nil
}

// File is one file and its size.
type File struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Lines int    `json:"lines"`
}

// Agent is one sub-agent file.
type Agent struct {
	Name, Path, Model string
}

// Setting is a declared setting set to a value that loosens the CLI's
// permissions.
type Setting struct {
	Name, Value, File string
}

// CLI is what AFK sees of one installed CLI.
type CLI struct {
	Harness, Display string
	// Instructions are the instruction files it reads in every session:
	// its global one and the project's.
	Instructions []File
	// Agents are its sub-agent files; SubagentModels says AFK knows how
	// it puts a sub-agent on a model (its module has [subagents]).
	Agents         []Agent
	SubagentModels bool
	Loosened       []Setting
	// MCP are the MCP servers AFK gives it.
	MCP []string
}

// ProjectRow is one CLI's view of the project's instructions.
type ProjectRow struct {
	Harness, State, Note, Fix string
}

// Skill is one skill and the length of its description.
type Skill struct {
	Name, Path string
	// DescChars is the description's length in characters.
	DescChars int
}

// Inputs is everything the checks look at.
type Inputs struct {
	Now     time.Time
	Repo    string
	CLIs    []CLI
	Project []ProjectRow
	Skills  []Skill
	Runs    []runrec.Record
	// Assist is whether the assist model's reasoning slot is on, so a
	// fix can offer afk assist.
	Assist bool
}

// Finding is one place a practice isn't followed.
type Finding struct {
	Practice string `json:"practice"`
	Title    string `json:"title"`
	Harness  string `json:"harness,omitempty"`
	// What says what was found; Evidence the figures and files it rests on.
	What     string   `json:"what"`
	Evidence []string `json:"evidence,omitempty"`
	Fix      string   `json:"fix"`
	Why      string   `json:"why"`
	Source   string   `json:"source"`
	Checked  string   `json:"checked"`
}

type check func(p Practice, in Inputs) []Finding

var checks map[string]check

func init() {
	checks = map[string]check{
		"instructions-size":    checkInstructionsSize,
		"project-instructions": checkProjectInstructions,
		"agent-model":          checkAgentModel,
		"skill-description":    checkSkillDescription,
		"mcp-servers":          checkMCPServers,
		"loosened-permissions": checkLoosened,
		"quick-on-high-effort": checkQuickHighEffort,
		"billed-runs":          checkBilled,
	}
}

func finding(p Practice, harness, what string, evidence ...string) Finding {
	return Finding{Practice: p.ID, Title: p.Title, Harness: harness, What: what, Evidence: evidence, Fix: p.Fix, Why: p.Why, Source: p.Source, Checked: p.Checked}
}

func checkInstructionsSize(p Practice, in Inputs) []Finding {
	maxBytes, maxLines := int64(p.param("bytes", 20000)), int(p.param("lines", 300))
	var out []Finding
	for _, c := range in.CLIs {
		var b int64
		var l int
		var ev []string
		for _, f := range c.Instructions {
			b += f.Bytes
			l += f.Lines
			ev = append(ev, fmt.Sprintf("%s: %d bytes, %d lines", f.Path, f.Bytes, f.Lines))
		}
		if b > maxBytes || l > maxLines {
			f := finding(p, c.Harness, fmt.Sprintf("%s loads %d bytes and %d lines of instructions in every session (AFK's budget: %d bytes or %d lines)", c.Display, b, l, maxBytes, maxLines), ev...)
			if in.Assist && len(c.Instructions) > 0 {
				big := c.Instructions[0]
				for _, x := range c.Instructions[1:] {
					if x.Bytes > big.Bytes {
						big = x
					}
				}
				f.Fix += "; or have the assist model propose a shorter one, shown as a diff: afk assist shorten " + shellArg(big.Path)
			}
			out = append(out, f)
		}
	}
	return out
}

func checkProjectInstructions(p Practice, in Inputs) []Finding {
	var out []Finding
	for _, r := range in.Project {
		if r.State != "missing" && r.State != "shadowed" && r.State != "stale" {
			continue
		}
		f := finding(p, r.Harness, r.Note)
		if r.Fix != "" {
			f.Fix = r.Fix
		}
		out = append(out, f)
	}
	return out
}

func checkAgentModel(p Practice, in Inputs) []Finding {
	var out []Finding
	for _, c := range in.CLIs {
		if !c.SubagentModels {
			continue
		}
		var names, ev []string
		for _, a := range c.Agents {
			if m := strings.TrimSpace(a.Model); m == "" || m == "inherit" {
				names = append(names, a.Name)
				ev = append(ev, a.Path)
			}
		}
		if len(names) > 0 {
			f := finding(p, c.Harness, fmt.Sprintf("%s: %s with no model of %s own, so %s on the main session's model (%s)", c.Display, plural(len(names), "sub-agent"), map[bool]string{true: "its", false: "their"}[len(names) == 1], map[bool]string{true: "it runs", false: "they run"}[len(names) == 1], strings.Join(names, ", ")), ev...)
			f.Fix = strings.ReplaceAll(f.Fix, "<cli>", c.Harness)
			out = append(out, f)
		}
	}
	return out
}

func checkSkillDescription(p Practice, in Inputs) []Finding {
	limit := int(p.param("chars", 500))
	var out []Finding
	for _, s := range in.Skills {
		if s.DescChars > limit {
			out = append(out, finding(p, "", fmt.Sprintf("skill %s has a %d-character description (AFK's budget: %d)", s.Name, s.DescChars, limit), s.Path))
		}
	}
	return out
}

func checkMCPServers(p Practice, in Inputs) []Finding {
	limit := int(p.param("servers", 10))
	var out []Finding
	for _, c := range in.CLIs {
		if len(c.MCP) > limit {
			out = append(out, finding(p, c.Harness, fmt.Sprintf("%s is given %d MCP servers (AFK's budget: %d)", c.Display, len(c.MCP), limit), strings.Join(c.MCP, ", ")))
		}
	}
	return out
}

func checkLoosened(p Practice, in Inputs) []Finding {
	var out []Finding
	for _, c := range in.CLIs {
		for _, s := range c.Loosened {
			out = append(out, finding(p, c.Harness, fmt.Sprintf("%s's %s is %s for every project", c.Display, s.Name, s.Value), s.File))
		}
	}
	return out
}

func since(in Inputs, p Practice) time.Time {
	return in.Now.AddDate(0, 0, -int(p.param("days", 30)))
}

func started(r runrec.Record) time.Time {
	t, _ := time.Parse(time.RFC3339, r.StartedAt)
	return t
}

func checkQuickHighEffort(p Practice, in Inputs) []Finding {
	from, min := since(in, p), int(p.param("min_runs", 3))
	high := map[string]int{}
	quick := map[string]int{}
	for _, r := range in.Runs {
		if r.Route.TaskClass != "quick" || started(r).Before(from) {
			continue
		}
		quick[r.Route.Harness]++
		if r.Route.Effort == "xhigh" || r.Route.Effort == "max" {
			high[r.Route.Harness]++
		}
	}
	var out []Finding
	for _, h := range sortedKeys(high) {
		if high[h] >= min {
			out = append(out, finding(p, h, fmt.Sprintf("%d of %d quick runs on %s in the last %d days ran at xhigh or max effort", high[h], quick[h], h, int(p.param("days", 30))), "afk runs"))
		}
	}
	return out
}

func checkBilled(p Practice, in Inputs) []Finding {
	from := since(in, p)
	n := map[string]int{}
	for _, r := range in.Runs {
		if started(r).Before(from) {
			continue
		}
		if r.Route.ExtraUsage || r.Route.CostClass == "api-metered" {
			n[r.Route.Harness]++
		}
	}
	var out []Finding
	for _, h := range sortedKeys(n) {
		out = append(out, finding(p, h, fmt.Sprintf("%s on %s in the last %d days were billed beyond the plan", plural(n[h], "run"), h, int(p.param("days", 30))), "afk runs"))
	}
	return out
}

// Check runs every practice's check.
func Check(ps []Practice, in Inputs) []Finding {
	out := []Finding{}
	for _, p := range ps {
		out = append(out, checks[p.Check](p, in)...)
	}
	return out
}

// Usage is the runs of one kind of task on one CLI and model.
type Usage struct {
	Task    string `json:"task"`
	Harness string `json:"harness"`
	Model   string `json:"model"`
	Runs    int    `json:"runs"`
	// TokenRuns are the runs whose CLI reported tokens; In and Out are
	// their averages per run (null when none did).
	TokenRuns int      `json:"token_runs"`
	In        *float64 `json:"avg_input_tokens"`
	Out       *float64 `json:"avg_output_tokens"`
	// Rated are the runs you rated; Solved those rated solved.
	Rated  int `json:"rated"`
	Solved int `json:"solved"`
	// FollowUps are runs that carried on a conversation (a later turn).
	FollowUps int `json:"follow_ups"`
}

// Summarise sums the runs since from by kind of task, CLI and model.
func Summarise(runs []runrec.Record, from time.Time) []Usage {
	type key struct{ task, harness, model string }
	sums := map[key]*Usage{}
	in, out := map[key]int{}, map[key]int{}
	for _, r := range runs {
		if started(r).Before(from) {
			continue
		}
		task := r.Route.TaskClass
		if task == "" {
			task = "unknown"
		}
		model := r.Route.CanonicalModel
		if model == "" {
			model = r.Route.Model
		}
		k := key{task, r.Route.Harness, model}
		u := sums[k]
		if u == nil {
			u = &Usage{Task: task, Harness: r.Route.Harness, Model: model}
			sums[k] = u
		}
		u.Runs++
		if r.Tokens != nil {
			u.TokenRuns++
			in[k] += r.Tokens.Input
			out[k] += r.Tokens.Output
		}
		if r.Outcome != nil {
			u.Rated++
			if *r.Outcome == runrec.Solved {
				u.Solved++
			}
		}
		if r.Turn > 1 {
			u.FollowUps++
		}
	}
	res := make([]Usage, 0, len(sums))
	for k, u := range sums {
		if u.TokenRuns > 0 {
			a, b := float64(in[k])/float64(u.TokenRuns), float64(out[k])/float64(u.TokenRuns)
			u.In, u.Out = &a, &b
		}
		res = append(res, *u)
	}
	sort.Slice(res, func(i, j int) bool {
		a, b := res[i], res[j]
		if a.Task != b.Task {
			return a.Task < b.Task
		}
		if a.Runs != b.Runs {
			return a.Runs > b.Runs
		}
		return a.Harness+a.Model < b.Harness+b.Model
	})
	return res
}

// Report is afk insights' answer.
type Report struct {
	Schema   string    `json:"schema"`
	Repo     string    `json:"repo,omitempty"`
	Days     int       `json:"days"`
	Findings []Finding `json:"findings"`
	Usage    []Usage   `json:"usage"`
	// Practices are the practices checked, with their sources.
	Practices []Practice `json:"practices"`
	Problems  []string   `json:"problems,omitempty"`
	// SawCLIs is whether any installed CLI was found to check.
	SawCLIs bool `json:"saw_clis"`
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func plural(n int, s string) string {
	if n == 1 {
		return "1 " + s
	}
	return fmt.Sprintf("%d %ss", n, s)
}

// shellArg is path as one shell argument: as it is when that is safe,
// else quoted (double quotes on Windows, single quotes elsewhere).
func shellArg(path string) string {
	return shellArgFor(runtime.GOOS, path)
}

func shellArgFor(goos, path string) string {
	extra := "/._+:,@="
	if goos == "windows" {
		extra += `\`
	}
	safe := path != "" && !strings.HasPrefix(path, "-") && !strings.HasPrefix(path, "~") && !strings.HasPrefix(path, "=")
	for _, r := range path {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '~' || strings.ContainsRune(extra, r)) {
			safe = false
			break
		}
	}
	switch {
	case safe:
		return path
	case goos == "windows":
		return `"` + strings.ReplaceAll(path, `"`, `""`) + `"`
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}
