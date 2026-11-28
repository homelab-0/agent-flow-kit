package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
	"github.com/pelletier/go-toml/v2"
)

// RouteRule is one rule about where work may go: [[route.rule]] in
// config.toml, or an entry of route.rules in a project's .afk/config.json.
// A rule only narrows routing. It has conditions (task, repo; none means
// always) and effects (use, never).
type RouteRule struct {
	// Name is how the rule is shown and removed.
	Name string `toml:"name" json:"name"`
	// Task are the kinds of task the rule is for; empty means every kind.
	Task []string `toml:"task,omitempty" json:"task,omitempty"`
	// Repo is a path pattern matched against the git root the task runs
	// in (the folder itself outside a repository); empty means anywhere.
	// A project's own rule has none: it is for that project.
	Repo string `toml:"repo,omitempty" json:"repo,omitempty"`
	// Use keeps only the routes it names; Never drops them. An entry is
	// a CLI's name, a pool id, or one of RuleClasses.
	Use   []string `toml:"use,omitempty" json:"use,omitempty"`
	Never []string `toml:"never,omitempty" json:"never,omitempty"`
}

// Rule is a route rule in effect, with where it came from.
type Rule struct {
	RouteRule
	// Project says the rule is the project's (.afk/config.json).
	Project bool `json:"project,omitempty"`
}

// RuleTasks are the kinds of task a rule can be for (the --task kinds).
var RuleTasks = []string{"coding", "quick", "complex", "review", "architecture", "webdev", "research", "security"}

// RuleClasses are the classes a rule can name besides a CLI or a pool.
var RuleClasses = []string{"free", "local", "gateway", "plan", "metered"}

// MaxRules is how many rules config.toml (or a project) may hold.
const MaxRules = 50

var ruleTokenRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// problem says what is wrong with a rule ("" when nothing is).
func (r RouteRule) problem(project bool) (field, msg string) {
	switch {
	case strings.TrimSpace(r.Name) == "":
		return "name", "a rule needs a name"
	case len(r.Name) > 80 || plain(r.Name) != r.Name || strings.TrimSpace(r.Name) != r.Name:
		return "name", "a rule's name is one short line"
	}
	for _, t := range r.Task {
		if !contains(RuleTasks, t) {
			return "task", fmt.Sprintf("%q is not a kind of task (one of %s)", t, strings.Join(RuleTasks, ", "))
		}
	}
	if r.Repo != "" {
		switch {
		case project:
			return "repo", "a project's rule is for that project; it takes no repo"
		case plain(r.Repo) != r.Repo:
			return "repo", "a path pattern, without control characters"
		case r.Repo != "~" && !strings.HasPrefix(r.Repo, "~/") && !filepath.IsAbs(r.Repo):
			return "repo", "an absolute path or one under ~, such as ~/work/acme/**"
		}
	}
	for field, list := range map[string][]string{"use": r.Use, "never": r.Never} {
		for _, t := range list {
			if !ruleTokenRE.MatchString(t) {
				return field, fmt.Sprintf("%q is not a CLI, a pool or one of %s", plain(t), strings.Join(RuleClasses, ", "))
			}
		}
	}
	return "", ""
}

// Does reports whether the rule has an effect. One without use or never
// is allowed (it is how a rule starts in the TUI) and does nothing.
func (r RouteRule) Does() bool { return len(r.Use) > 0 || len(r.Never) > 0 }

// Applies reports whether the rule's conditions hold for a kind of task
// in a folder. root is the git root the task runs in, or the folder
// itself outside a repository.
func (r Rule) Applies(task, root, home string) bool {
	if len(r.Task) > 0 && !contains(r.Task, task) {
		return false
	}
	return r.Project || r.Repo == "" || MatchPath(r.Repo, root, home)
}

// MatchPath reports whether a folder matches a rule's path pattern. "~"
// is the home directory, "*" and "?" match within one path segment, and
// "**" matches any number of segments, none included: "~/work/acme/**"
// matches ~/work/acme and everything under it.
func MatchPath(pattern, dir, home string) bool {
	if pattern == "~" {
		pattern = home
	} else if strings.HasPrefix(pattern, "~/") {
		pattern = filepath.Join(home, pattern[2:])
	}
	split := func(p string) []string {
		var out []string
		for _, s := range strings.Split(filepath.ToSlash(filepath.Clean(p)), "/") {
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	if matchSegs(split(pattern), split(dir)) {
		return true
	}
	// The folder a task runs in is known by its real path. When the
	// pattern reaches it through a symlink (a home directory that is
	// one, say), match the pattern's fixed start by its real path too.
	fixed, rest := pattern, ""
	if i := strings.IndexAny(pattern, "*?["); i >= 0 {
		j := strings.LastIndexAny(pattern[:i], `/\`)
		if j < 0 {
			return false
		}
		fixed, rest = pattern[:j+1], pattern[j+1:]
	}
	for d := filepath.Clean(fixed); ; d = filepath.Dir(d) {
		// The deepest part of the fixed start that exists is resolved;
		// what follows it is kept as written.
		if real, err := filepath.EvalSymlinks(d); err == nil {
			tail, _ := filepath.Rel(d, filepath.Clean(fixed))
			resolved := filepath.Join(real, tail, rest)
			return resolved != pattern && matchSegs(split(resolved), split(dir))
		}
		if filepath.Dir(d) == d {
			return false
		}
	}
}

func matchSegs(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(segs); i++ {
				if matchSegs(pat[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, err := path.Match(pat[0], segs[0]); err != nil || !ok {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}

// RuleRoot is the folder a rule's repo pattern is matched against for a
// task run in dir: its git root, or dir itself outside a repository.
func RuleRoot(dir string) string {
	if dir == "" {
		return ""
	}
	if root := GitRoot(dir); root != "" {
		return root
	}
	return realDir(dir)
}

// repoRules reads route.rules from a project's file. A rule that is not
// well formed is left out with a warning, like any other key there.
func (r *Repo) repoRules(raw json.RawMessage, warn func(key, msg string)) {
	var list []RouteRule
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&list); err != nil {
		warn("route.rules", "must be a list of rules, each with name and use or never (and task); ignored")
		return
	}
	if len(list) > MaxRules {
		warn("route.rules", fmt.Sprintf("more than %d rules; ignored", MaxRules))
		return
	}
	seen := map[string]bool{}
	for i, ru := range list {
		key := fmt.Sprintf("route.rules[%d]", i)
		if field, msg := ru.problem(true); msg != "" {
			warn(key+"."+field, msg+"; this rule is ignored")
			continue
		}
		if seen[ru.Name] {
			warn(key+".name", "another rule here has this name; this one is ignored")
			continue
		}
		seen[ru.Name] = true
		r.Rules = append(r.Rules, ru)
	}
}

// --- editing [[route.rule]] in config.toml -----------------------------

// ruleBlock is one [[route.rule]] in a document: where it starts (with
// the comment lines right above it) and ends, its name, and its keys.
type ruleBlock struct {
	name     string
	from, to int
	headEnd  int // just after the header line
	keys     map[string]entry
	lastEnd  int // just after its last key's line (headEnd when it has none)
}

func ruleBlocks(doc []byte) ([]ruleBlock, error) {
	entries, err := scan(doc)
	if err != nil {
		return nil, err
	}
	var out []ruleBlock
	for i, e := range entries {
		if !e.table || !e.array || e.path != "route.rule" {
			continue
		}
		b := ruleBlock{headEnd: e.lineEnd, lastEnd: e.lineEnd, to: len(doc), keys: map[string]entry{}}
		b.from = lineStart(doc, e.lineEnd-1)
		for b.from > 0 {
			prev := lineStart(doc, b.from-1)
			if !bytes.HasPrefix(bytes.TrimLeft(doc[prev:b.from], " \t"), []byte("#")) {
				break
			}
			b.from = prev
		}
		for _, n := range entries[i+1:] {
			if n.table {
				b.to = lineStart(doc, n.lineEnd-1)
				// The next table's own comment lines stay with it.
				for b.to > b.lastEnd {
					prev := lineStart(doc, b.to-1)
					if !bytes.HasPrefix(bytes.TrimLeft(doc[prev:b.to], " \t"), []byte("#")) {
						break
					}
					b.to = prev
				}
				break
			}
			if len(n.comps) == 3 && n.valStart >= 0 {
				b.keys[n.comps[2]] = n
				b.lastEnd = n.lineEnd
			}
		}
		if k, ok := b.keys["name"]; ok {
			var v struct {
				X string `toml:"x"`
			}
			if toml.Unmarshal(append([]byte("x = "), doc[k.valStart:k.valEnd]...), &v) == nil {
				b.name = v.X
			}
		}
		out = append(out, b)
	}
	return out, nil
}

// ruleText is a rule as a [[route.rule]] block.
func ruleText(r RouteRule) string {
	var b strings.Builder
	b.WriteString("[[route.rule]]\nname = " + quote(r.Name) + "\n")
	if len(r.Task) > 0 {
		b.WriteString("task = " + quoteList(r.Task) + "\n")
	}
	if r.Repo != "" {
		b.WriteString("repo = " + quote(r.Repo) + "\n")
	}
	if len(r.Use) > 0 {
		b.WriteString("use = " + quoteList(r.Use) + "\n")
	}
	if len(r.Never) > 0 {
		b.WriteString("never = " + quoteList(r.Never) + "\n")
	}
	return b.String()
}

func quoteList(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = quote(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// editRules changes config.toml under its lock: fn gets the document (the
// template when there is no file yet) and returns the new one. The result
// is validated before it is written.
func editRules(paths Paths, fn func(doc []byte) ([]byte, error)) error {
	return withLock(paths.Config, func() error {
		f, err := Load(paths.Config)
		if err != nil {
			return err
		}
		doc := []byte(Template)
		if f.Exists {
			doc = f.Raw
		} else if _, err := os.Stat(paths.Legacy); err == nil {
			return errLegacyFirst(paths)
		}
		after, err := fn(doc)
		if err != nil {
			return err
		}
		if _, err := Parse(paths.Config, after); err != nil {
			return err
		}
		if string(after) == string(doc) && f.Exists {
			return nil
		}
		return statefile.WriteFile(paths.Config, after)
	})
}

// AddRule appends a rule to config.toml. The rest of the file is kept as
// it is.
func AddRule(paths Paths, r RouteRule) error {
	if field, msg := r.problem(false); msg != "" {
		return fmt.Errorf("%s: %s", field, msg)
	}
	return editRules(paths, func(doc []byte) ([]byte, error) {
		blocks, err := ruleBlocks(doc)
		if err != nil {
			return nil, err
		}
		for _, b := range blocks {
			if b.name == r.Name {
				return nil, fmt.Errorf("there is already a rule called %q", r.Name)
			}
		}
		out := append([]byte(nil), doc...)
		if len(bytes.TrimSpace(out)) > 0 {
			if !bytes.HasSuffix(out, []byte("\n")) {
				out = append(out, '\n')
			}
			out = append(out, '\n')
		}
		return append(out, ruleText(r)...), nil
	})
}

// errNoRule is a rule that isn't in config.toml as a [[route.rule]] block
// AFK can edit in place.
func errNoRule(name string) error {
	return fmt.Errorf("config.toml has no [[route.rule]] called %q (afk rules lists them)", name)
}

// RemoveRule takes a rule out of config.toml, with the comment lines
// right above it. It reports whether the rule was there.
func RemoveRule(paths Paths, name string) (bool, error) {
	removed := false
	err := editRules(paths, func(doc []byte) ([]byte, error) {
		blocks, err := ruleBlocks(doc)
		if err != nil {
			return nil, err
		}
		for _, b := range blocks {
			if b.name != name {
				continue
			}
			removed = true
			out := splice(doc, b.from, b.to, "")
			for bytes.Contains(out, []byte("\n\n\n")) {
				out = bytes.ReplaceAll(out, []byte("\n\n\n"), []byte("\n\n"))
			}
			return out, nil
		}
		return doc, nil
	})
	return removed && err == nil, err
}

// SetRuleField changes one field of a rule in config.toml: name, task,
// repo, use or never. An empty value takes the field out (a name can't be
// empty). Lists are separated by commas.
func SetRuleField(paths Paths, name, field, value string) error {
	var lit string
	switch field {
	case "task", "use", "never":
		var items []string
		for _, s := range strings.Split(value, ",") {
			if s = strings.TrimSpace(s); s != "" {
				items = append(items, s)
			}
		}
		if len(items) > 0 {
			lit = quoteList(items)
		}
	case "repo":
		if v := strings.TrimSpace(value); v != "" {
			lit = quote(v)
		}
	case "name":
		v := strings.TrimSpace(value)
		if v == "" {
			return fmt.Errorf("a rule needs a name")
		}
		lit = quote(v)
	default:
		return fmt.Errorf("a rule has name, task, repo, use and never; not %s", field)
	}
	return editRules(paths, func(doc []byte) ([]byte, error) {
		blocks, err := ruleBlocks(doc)
		if err != nil {
			return nil, err
		}
		for _, b := range blocks {
			if b.name != name {
				continue
			}
			k, has := b.keys[field]
			switch {
			case has && lit == "":
				return splice(doc, lineStart(doc, k.valStart), k.lineEnd, ""), nil
			case has:
				return splice(doc, k.valStart, k.valEnd, lit), nil
			case lit == "":
				return doc, nil
			}
			return insertLine(doc, b.lastEnd, field+" = "+lit), nil
		}
		return nil, errNoRule(name)
	})
}
