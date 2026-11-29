package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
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
	// Project says the rule is the project's (.afk/config.json), and File
	// which file it is in.
	Project bool   `json:"project,omitempty"`
	File    string `json:"-"`
	// Pack names the pack the rule came from (afk pack).
	Pack string `json:"pack,omitempty"`
}

// RuleTasks are the kinds of task a rule can be for (the --task kinds).
var RuleTasks = []string{"coding", "quick", "complex", "review", "architecture", "webdev", "research", "security"}

// RuleClasses are the classes a rule can name besides a CLI or a pool.
var RuleClasses = []string{"free", "local", "gateway", "plan", "metered"}

// MaxRules is how many rules config.toml (or a project) may hold.
const MaxRules = 50

// bidiControls are the characters that change the direction text is
// shown in.
const bidiControls = "\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069"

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

// advice is what AFK refuses in a rule it is asked to write and only
// warns about in one that is already in a file: a rule someone has been
// relying on stays in force, and a file that loaded yesterday loads
// today.
func (r RouteRule) advice() []ruleAdvice {
	var out []ruleAdvice
	if strings.ContainsAny(r.Name, bidiControls) {
		// A name is shown on the route card and in messages; one that
		// reorders the text around it could read as another rule.
		out = append(out, ruleAdvice{"name", "a rule's name can't hold text-direction marks"})
	}
	for _, seg := range splitPath(r.Repo) {
		if _, err := path.Match(seg, ""); err != nil {
			out = append(out, ruleAdvice{"repo", fmt.Sprintf("%q can't be read as a pattern: [ starts a set such as [ab], so %s", seg, bracketAdvice)})
			break
		}
	}
	return out
}

// ruleAdvice is one thing AFK wouldn't write in a rule, and the field
// it is in.
type ruleAdvice struct{ field, msg string }

// bracketAdvice is how to name a folder with a bracket in it. Where "\"
// separates folders it can't also escape, and "?" stands in for the
// bracket.
var bracketAdvice = func() string {
	if filepath.Separator == '\\' {
		return "write ? in place of a bracket in a folder's name"
	}
	return "write \\[ for a bracket in a folder's name"
}()

// adviceWarnings is the advice about a rule that is already in a file.
func (r RouteRule) adviceWarnings() []string {
	var out []string
	for _, a := range r.advice() {
		if a.field == "repo" {
			out = append(out, a.msg+"; until then that part is matched as it is written")
		} else {
			out = append(out, a.msg+"; the rule still holds")
		}
	}
	return out
}

// Does reports whether the rule has an effect. One without use or never
// is allowed (it is how a rule starts in the TUI) and does nothing.
func (r RouteRule) Does() bool { return len(r.Use) > 0 || len(r.Never) > 0 }

// Applies reports whether the rule's conditions hold for a kind of task
// in a folder. roots are the ways that folder is known (RuleRoots); a
// repo pattern that matches any of them matches.
func (r Rule) Applies(task string, roots []string, home string) bool {
	return r.AppliesWhere(task, func(pattern string) bool { return MatchAny(pattern, roots, home) })
}

// AppliesWhere is Applies with the path question put to holds, so that
// someone who asks about many rules and kinds of task in one place can
// look each pattern up once.
func (r Rule) AppliesWhere(task string, holds func(pattern string) bool) bool {
	if len(r.Task) > 0 && !contains(r.Task, task) {
		return false
	}
	return r.Project || r.Repo == "" || holds(r.Repo)
}

// MatchAny reports whether a pattern matches any of the ways a folder is
// known (RuleRoots).
func MatchAny(pattern string, roots []string, home string) bool {
	return LookupAny(pattern, roots, home) != NoMatch
}

// Match is how a path pattern fared against a folder.
type Match int

const (
	// NoMatch: the folder is not one the pattern names.
	NoMatch Match = iota
	// Matches: it is.
	Matches
	// TakenToMatch: the pattern as written doesn't name the folder, and
	// there were more folders under its wildcards than AFK looks through
	// for a symlink that might lead there. The rule is taken to apply,
	// and whoever shows it says so (see LookupPath).
	TakenToMatch
)

// LookupAny is LookupPath for every way a folder is known (RuleRoots):
// a match by any of them is a match.
func LookupAny(pattern string, roots []string, home string) Match {
	out := NoMatch
	for _, root := range roots {
		switch LookupPath(pattern, root, home) {
		case Matches:
			return Matches
		case TakenToMatch:
			out = TakenToMatch
		}
	}
	return out
}

// TakenToMatchNote is what to say about a rule that applies only because
// the lookup was cut short.
const TakenToMatchNote = "taken to apply: there are too many folders under its repo pattern's wildcards to check each for a symlink that leads here. A pattern with fewer wildcards before ** is checked in full"

// foldCase says paths are compared without regard to case, as the usual
// file systems of macOS and Windows do: there ~/Work/Acme and ~/work/acme
// are one folder, and a rule for one must hold for the other.
var foldCase = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

// The most a pattern's wildcards are looked up for symlinks in one match:
// folders read, links to folders followed, and links looked at to see
// whether they lead to a folder. Past any of them AFK stops looking and
// takes the rule to apply (see LookupPath).
const (
	maxLookupDirs  = 4096
	maxLookupLinks = 512
	maxLookupStats = 8192
)

// maxLookupEntries is how many folder entries one lookup reads, files
// included (a variable so a test can lower it).
var maxLookupEntries = 65536

// MatchPath reports whether a folder matches a rule's path pattern. "~"
// is the home directory, "*" and "?" match within one path segment, and
// "**" matches any number of segments, none included: "~/work/acme/**"
// matches ~/work/acme and everything under it.
//
// The folder a task runs in is known by its real path, so the folders the
// pattern names are matched by their real paths too: a home directory
// that is a symlink, or a linked folder a wildcard covers. Only the part
// before the first "**" is looked up. When that would take more looking
// than AFK does for one rule, the rule is taken to apply: a rule that
// holds somewhere it wasn't meant to shows on the route card, and one
// that silently doesn't hold shows nowhere.
func MatchPath(pattern, dir, home string) bool {
	return LookupPath(pattern, dir, home) != NoMatch
}

// LookupPath is MatchPath that also says when the answer is "taken to
// apply" and not a match that was found.
func LookupPath(pattern, dir, home string) Match {
	if dir == "" || !(filepath.IsAbs(dir) || strings.HasPrefix(dir, "/")) {
		// A pattern is an absolute path; a relative folder is none.
		return NoMatch
	}
	var pat []string
	if pattern == "~" || strings.HasPrefix(pattern, "~/") {
		if home == "" {
			return NoMatch
		}
		// The home directory is a folder, not a pattern: a bracket or a
		// star in its name stands for itself.
		// What follows it is one path with it: ~/work/.. is the home
		// directory, and ~/.. the folder above it.
		rest := strings.TrimPrefix(pattern[1:], "/")
		pat = escaped(home)
		if rest != "" {
			for _, s := range splitPath(rest) {
				switch {
				case s == ".":
				case s == "..":
					if len(pat) > 0 {
						pat = pat[:len(pat)-1]
					}
				default:
					pat = append(pat, s)
				}
			}
		}
		pattern = filepath.Join(home, rest)
	} else {
		pat = splitPath(pattern)
	}
	segs := splitPath(dir)
	if matchSegs(pat, segs) {
		return Matches
	}
	return matchThroughLinks(pattern, pat, segs)
}

// matchThroughLinks matches the folder against the pattern with the
// symlinks in the pattern's lead (what comes before its first "**")
// followed.
func matchThroughLinks(pattern string, pat, segs []string) Match {
	n := 0
	for n < len(pat) && pat[n] != "**" {
		n++
	}
	start := string(filepath.Separator)
	skip := 0
	if vol := filepath.VolumeName(pattern); vol != "" {
		// A drive or a share is where the walk starts, not a folder in it.
		start = vol + string(filepath.Separator)
		skip = len(splitPath(start))
	}
	if n <= skip {
		return NoMatch
	}
	l := &linkLookup{rest: pat[n:], segs: segs}
	switch {
	case l.walk(start, pat[skip:n], false):
		return Matches
	case l.over:
		return TakenToMatch
	}
	return NoMatch
}

// linkLookup is one walk of a pattern's lead.
type linkLookup struct {
	rest, segs                  []string
	dirs, links, stats, entries int
	// over says the walk was cut short.
	over bool
}

// escapeSeg writes a real folder name so that matchSegs reads it as that
// name and not as a pattern.
func escapeSeg(s string) string {
	if !strings.ContainsAny(s, `\*?[`) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`\*?[`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func escaped(real string) []string {
	out := splitPath(real)
	for i, s := range out {
		out[i] = escapeSeg(s)
	}
	return out
}

// literal is the folder a pattern segment names when it can name only
// one: it has no wildcard that is not escaped, or it can't be read as a
// pattern at all and is matched as it is written.
func literal(seg string) (name string, ok bool) {
	if !strings.ContainsAny(seg, `*?[\`) {
		return seg, true
	}
	if _, err := path.Match(seg, ""); err != nil {
		return seg, true
	}
	var b strings.Builder
	for i := 0; i < len(seg); i++ {
		switch seg[i] {
		case '*', '?', '[':
			return "", false
		case '\\':
			i++ // path.Match read the pattern, so a character follows
		}
		b.WriteByte(seg[i])
	}
	return b.String(), true
}

// walk follows the lead from the real folder at, and reports whether the
// task's folder is reached. linked says a symlink was followed on the way
// here: without one, the pattern as written already failed to match.
func (l *linkLookup) walk(at string, lead []string, linked bool) bool {
	if l.over {
		return false
	}
	if len(lead) == 0 {
		return linked && matchSegs(append(escaped(at), l.rest...), l.segs)
	}
	seg := lead[0]
	if name, ok := literal(seg); ok {
		next := filepath.Join(at, name)
		fi, err := os.Lstat(next)
		switch {
		case err != nil:
			// Nothing there: the rest is kept as it is written.
			return linked && matchSegs(append(append(escaped(at), lead...), l.rest...), l.segs)
		case fi.Mode()&os.ModeSymlink != 0:
			real, ok := l.follow(next)
			return ok && l.walk(real, lead[1:], true)
		case !fi.IsDir():
			return false
		}
		return l.walk(next, lead[1:], linked)
	}
	// The folders here that aren't links, taken together: nothing below
	// them is looked at when this is the lead's last part.
	if len(lead) == 1 && linked && matchSegs(append(append(escaped(at), seg), l.rest...), l.segs) {
		return true
	}
	if l.dirs++; l.dirs > maxLookupDirs {
		l.over = true
		return false
	}
	entries, ok := l.readDir(at)
	if !ok {
		return false
	}
	for _, e := range entries {
		name := e.Name()
		if ok, err := matchName(seg, name); err != nil || !ok {
			continue
		}
		next := filepath.Join(at, name)
		switch {
		case e.Type()&os.ModeSymlink != 0:
			// A link to a file leads to no folder, and doesn't use up
			// the links that are followed.
			if l.stats++; l.stats > maxLookupStats {
				l.over = true
				return false
			}
			if fi, err := os.Stat(next); err != nil || !fi.IsDir() {
				continue
			}
			if real, ok := l.follow(next); ok && l.walk(real, lead[1:], true) {
				return true
			}
		case e.IsDir() && len(lead) > 1:
			if l.walk(next, lead[1:], linked) {
				return true
			}
		}
		if l.over {
			return false
		}
	}
	return false
}

// follow resolves a symlink to the folder it leads to.
func (l *linkLookup) follow(link string) (string, bool) {
	if l.links++; l.links > maxLookupLinks {
		l.over = true
		return "", false
	}
	real, err := filepath.EvalSymlinks(link)
	if err != nil {
		return "", false
	}
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return "", false
	}
	return real, true
}

func splitPath(p string) []string {
	var out []string
	for _, s := range strings.Split(filepath.ToSlash(filepath.Clean(p)), "/") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func fold(s string) string {
	if foldCase {
		return strings.ToLower(s)
	}
	return s
}

// matchName matches one name against one part of a pattern. Where names
// are compared without regard to case, the two are also tried in lower
// case. The part as it is written is tried first, so a class such as
// [A-z] keeps every character between its two ends.
func matchName(seg, name string) (bool, error) {
	ok, err := path.Match(seg, name)
	if err != nil || ok || !foldCase {
		return ok, err
	}
	return path.Match(strings.ToLower(seg), strings.ToLower(name))
}

// readDir is the entries of one folder, by name. Every entry read counts
// toward what one lookup reads: a folder with a hundred thousand files in
// it is not read to its end. ok is false when the folder can't be read or
// the lookup is over its limit (l.over says which).
func (l *linkLookup) readDir(dir string) (entries []os.DirEntry, ok bool) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	for {
		batch, err := f.ReadDir(256)
		if l.entries += len(batch); l.entries > maxLookupEntries {
			l.over = true
			return nil, false
		}
		entries = append(entries, batch...)
		if err != nil || len(batch) == 0 {
			break
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, true
}

// matchSegs matches path segments against pattern segments. A pattern
// segment that can't be read as a pattern (an unclosed "[") is matched as
// it is written.
func matchSegs(pat, segs []string) bool {
	// seen[i][j] says pat[i:] against segs[j:] was tried and failed, so a
	// pattern with many "**" stays quick.
	seen := make([][]bool, len(pat)+1)
	for i := range seen {
		seen[i] = make([]bool, len(segs)+1)
	}
	var match func(i, j int) bool
	match = func(i, j int) bool {
		for i < len(pat) {
			if seen[i][j] {
				return false
			}
			if pat[i] == "**" {
				for k := j; k <= len(segs); k++ {
					if match(i+1, k) {
						return true
					}
				}
				seen[i][j] = true
				return false
			}
			if j == len(segs) {
				return false
			}
			ok, err := matchName(pat[i], segs[j])
			if err != nil {
				ok = fold(pat[i]) == fold(segs[j])
			}
			if !ok {
				return false
			}
			i, j = i+1, j+1
		}
		return j == len(segs)
	}
	return match(0, 0)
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

// RuleRoots are the ways the folder a task runs in is known to a rule's
// repo pattern: RuleRoot (its real path) and, when dir was reached
// through a symlink, the same folder by the path that was used. A rule
// for ~/clients/* holds in ~/clients/acme whether acme is a folder or a
// link to one.
func RuleRoots(dir string) []string {
	if dir == "" {
		return nil
	}
	out := []string{RuleRoot(dir)}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return out
	}
	as := abs
	for d := abs; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			as = d
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	// The same folder under the name it was reached by, and nothing
	// else: a link inside one repository that leads into another is not
	// the first repository.
	if as != out[0] && SameFile(as, out[0]) {
		out = append(out, as)
	}
	return out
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
		for _, msg := range ru.adviceWarnings() {
			warn(key+".name", msg)
		}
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

func ruleBlocks(doc []byte) ([]ruleBlock, error) { return arrayBlocks(doc, "route.rule") }

// arrayBlocks are the [[path]] tables in a document, in order.
func arrayBlocks(doc []byte, path string) ([]ruleBlock, error) {
	entries, err := scan(doc)
	if err != nil {
		return nil, err
	}
	depth := strings.Count(path, ".") + 2
	var out []ruleBlock
	for i, e := range entries {
		if !e.table || !e.array || e.path != path {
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
			if len(n.comps) == depth && n.valStart >= 0 {
				b.keys[n.comps[depth-1]] = n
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
	for _, a := range r.advice() {
		return fmt.Errorf("%s: %s", a.field, a.msg)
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

// missingRule is the error for a rule AFK was asked to change and found
// no [[route.rule]] block for: nil when config.toml has no such rule at
// all, and an error that says how to change it when the rule is there in
// another form (route.rule = [{...}]), which AFK reads and can't edit in
// place.
func missingRule(path string, doc []byte, name string) error {
	f, err := Parse(path, doc)
	if err != nil {
		return nil
	}
	for _, ru := range f.Config.Route.Rules {
		if ru.Name == name {
			return fmt.Errorf("the rule %q is in config.toml as an inline list (route.rule = [...]), which AFK can't change in place; edit it with afk config edit, or rewrite it as a [[route.rule]] block", name)
		}
	}
	return nil
}

// RemoveRule takes a rule out of config.toml, with the comment lines
// right above it. What follows the rule's last key stays, comments
// included. It reports whether the rule was there.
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
			before, after := doc[:b.from], doc[b.lastEnd:]
			// One blank line is enough where the rule was; the blank
			// lines anywhere else in the file are not AFK's to change. A
			// line may end in "\r\n".
			blankAhead := func() int {
				switch {
				case bytes.HasPrefix(after, []byte("\r\n")):
					return 2
				case bytes.HasPrefix(after, []byte("\n")):
					return 1
				}
				return 0
			}
			blankBehind := func() int {
				switch {
				case bytes.HasSuffix(before, []byte("\n\r\n")):
					return 2
				case bytes.HasSuffix(before, []byte("\n\n")):
					return 1
				}
				return 0
			}
			for blankAhead() > 0 && (len(before) == 0 || blankBehind() > 0) {
				after = after[blankAhead():]
			}
			if len(after) == 0 {
				for blankBehind() > 0 {
					before = before[:len(before)-blankBehind()]
				}
			}
			return append(append([]byte(nil), before...), after...), nil
		}
		return doc, missingRule(paths.Config, doc, name)
	})
	return removed && err == nil, err
}

// RuleField is one field of a rule and the value to give it.
type RuleField struct{ Field, Value string }

// ruleLiteral is a field's value as TOML ("" takes the field out).
func ruleLiteral(field, value string) (string, error) {
	switch field {
	case "task", "use", "never":
		var items []string
		for _, s := range strings.Split(value, ",") {
			if s = strings.TrimSpace(s); s != "" {
				items = append(items, s)
			}
		}
		if len(items) > 0 {
			return quoteList(items), nil
		}
		return "", nil
	case "repo":
		if v := strings.TrimSpace(value); v != "" {
			return quote(v), nil
		}
		return "", nil
	case "name":
		v := strings.TrimSpace(value)
		if v == "" {
			return "", fmt.Errorf("a rule needs a name")
		}
		return quote(v), nil
	}
	return "", fmt.Errorf("a rule has name, task, repo, use and never; not %s", field)
}

// SetRuleField changes one field of a rule in config.toml: name, task,
// repo, use or never. An empty value takes the field out (a name can't be
// empty). Lists are separated by commas.
func SetRuleField(paths Paths, name, field, value string) error {
	return SetRuleFields(paths, name, []RuleField{{field, value}})
}

// SetRuleFields changes several fields of one rule in a single write:
// either every change is made or, when any of them is refused, none is.
// A new name is given last, whatever order the fields come in.
func SetRuleFields(paths Paths, name string, fields []RuleField) error {
	type change struct{ field, lit string }
	var changes []change
	var rename *change
	renamed := ""
	set := map[string]bool{}
	for _, f := range fields {
		lit, err := ruleLiteral(f.Field, f.Value)
		if err != nil {
			return err
		}
		set[f.Field] = lit != ""
		if f.Field == "name" {
			rename, renamed = &change{f.Field, lit}, f.Value
			continue
		}
		changes = append(changes, change{f.Field, lit})
	}
	if rename != nil {
		changes = append(changes, *rename)
	}
	return editRules(paths, func(doc []byte) ([]byte, error) {
		for _, ch := range changes {
			blocks, err := ruleBlocks(doc)
			if err != nil {
				return nil, err
			}
			var b *ruleBlock
			for i := range blocks {
				if blocks[i].name == name {
					b = &blocks[i]
					break
				}
			}
			if b == nil {
				if err := missingRule(paths.Config, doc, name); err != nil {
					return nil, err
				}
				return nil, errNoRule(name)
			}
			k, has := b.keys[ch.field]
			switch {
			case has && ch.lit == "":
				doc = splice(doc, lineStart(doc, k.valStart), k.lineEnd, "")
			case has:
				doc = splice(doc, k.valStart, k.valEnd, ch.lit)
			case ch.lit != "":
				doc = insertLine(doc, b.lastEnd, ch.field+" = "+ch.lit)
			}
		}
		// What AFK only warns about in a file it reads, it refuses to
		// write: but only for the fields this change gives a value, so
		// a rule with an old problem can still be repaired a field at a
		// time.
		if f, err := Parse(paths.Config, doc); err == nil {
			last := name
			if rename != nil {
				last = strings.TrimSpace(renamed)
			}
			for _, ru := range f.Config.Route.Rules {
				if ru.Name != last {
					continue
				}
				for _, a := range ru.advice() {
					if set[a.field] {
						return nil, fmt.Errorf("%s: %s", a.field, a.msg)
					}
				}
			}
		}
		return doc, nil
	})
}
