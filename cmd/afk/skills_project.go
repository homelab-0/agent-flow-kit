package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/skills"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// A repository's own skills live in <repo>/.agents/skills. Most CLIs read
// that folder themselves; for the rest AFK copies a skill into the CLI's
// project folder (claude: .claude/skills), and lists the copy in the
// repository's .git/info/exclude so it is never committed. Before it
// copies a skill anywhere AFK asks: this project only, or every project
// (copied into the central skills folder and synced like any other).

// projectSkillsDir is where a repository keeps its skills.
const projectSkillsDir = ".agents/skills"

type projectSkills struct {
	root   string     // the repository
	user   skills.Env // the central (global) skills
	deps   skillsDeps // Central is <root>/.agents/skills, Ask is set
	native []string   // CLIs that read .agents/skills themselves
}

// repoRoot is the git repository dir is in, else dir itself.
func repoRoot(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return dir
	}
	if r := strings.TrimSpace(string(out)); r != "" {
		return r
	}
	return dir
}

// projectSkillsFor is the repository at root's skills, or nil when it
// has no .agents/skills folder.
func projectSkillsFor(root string, he harness.Env, getenv func(string) string) *projectSkills {
	src := filepath.Join(root, filepath.FromSlash(projectSkillsDir))
	if fi, err := os.Stat(src); err != nil || !fi.IsDir() {
		return nil
	}
	sum := sha256.Sum256([]byte(root))
	dir := config.PathsFor(he.Home, getenv).Dir
	p := &projectSkills{root: root, user: skillsEnvFor(he.Home, getenv)}
	p.deps.env = skills.Env{
		Central: src,
		State:   filepath.Join(dir, "state", "skills-projects", hex.EncodeToString(sum[:6])+".json"),
		Ask:     true,
	}
	r := harness.Discover(context.Background(), he, harness.Options{SkipVersion: true})
	for _, h := range r.Installed() {
		m, ok := harness.ManifestFor(h.Name)
		pd := ""
		if ok {
			pd = m.Skills.ProjectDir
		}
		switch filepath.ToSlash(filepath.Clean(pd)) {
		case ".":
			p.deps.unsupported = append(p.deps.unsupported, h.Name)
		case projectSkillsDir:
			p.native = append(p.native, h.Name)
		default:
			p.deps.targets = append(p.deps.targets, skills.Target{Harness: h.Name, Dir: filepath.Join(root, filepath.FromSlash(pd))})
		}
	}
	return p
}

// sync copies project-scoped skills into the CLIs' project folders and
// keeps .git/info/exclude in step with AFK's copies.
func (p *projectSkills) sync() (*skills.Result, error) {
	res, err := p.deps.env.Sync(p.deps.targets)
	if err != nil {
		return nil, err
	}
	if err := p.exclude(res.Done); err != nil {
		return res, fmt.Errorf("synced, but couldn't update .git/info/exclude: %w", err)
	}
	return res, nil
}

// setScope records a skill's scope. Global first copies it into the
// central skills folder.
func (p *projectSkills) setScope(skill, scope string) error {
	if scope == skills.ScopeGlobal {
		if err := p.deps.env.CopyInto(skill, p.user.Central); err != nil {
			return err
		}
	}
	return p.deps.env.SetScope(skill, scope)
}

// undecided are the project skills still waiting for a scope.
func (p *projectSkills) undecided() ([]string, error) {
	st, err := p.deps.env.Scan(p.deps.targets)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, sk := range st.Skills {
		if sk.Central && sk.Scope == "" {
			out = append(out, sk.Name)
		}
	}
	return out, nil
}

// ask puts each undecided skill to the user: p this project, g every
// project, Enter to decide later.
func (p *projectSkills) ask(in io.Reader, out io.Writer) error {
	names, err := p.undecided()
	if err != nil || len(names) == 0 {
		return err
	}
	r := bufio.NewReader(in)
	for _, n := range names {
		fmt.Fprintf(out, "Project skill %s: install it for p) this project only, g) every project, or Enter to decide later? ", n)
		line, err := r.ReadString('\n')
		var scope string
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "p", "project":
			scope = skills.ScopeProject
		case "g", "global":
			scope = skills.ScopeGlobal
		}
		if scope != "" {
			if err := p.setScope(n, scope); err != nil {
				fmt.Fprintf(out, "  %s: %v\n", n, err)
			}
		}
		if err != nil {
			break // end of input: the rest wait
		}
	}
	return nil
}

// excludeMark heads AFK's lines in .git/info/exclude.
const excludeMark = "# afk: files AFK wrote in this repository (skills, MCP servers, instruction files)"

// oldExcludeMark is the heading AFK wrote before it kept instruction
// files there too.
const oldExcludeMark = "# afk: copies AFK made of this repository's skills and MCP servers"

// exclude adds AFK's new copies to .git/info/exclude and drops the ones
// it removed. Nothing happens outside a git repository.
func (p *projectSkills) exclude(done []skills.Action) error {
	var add, drop []string
	for _, a := range done {
		rel, err := filepath.Rel(p.root, a.Path)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		pat := "/" + filepath.ToSlash(rel) + "/"
		if a.Kind == "remove" {
			drop = append(drop, pat)
		} else {
			add = append(add, pat)
		}
	}
	return gitExclude(p.root, add, drop)
}

// gitExclude adds patterns to the repository's .git/info/exclude, under
// AFK's mark, and takes others out. Only AFK's own lines are ever taken
// out: the ones under its mark, up to the next blank line or comment. A
// line with the same text that someone put elsewhere in the file is
// theirs. Nothing happens outside a git repository.
func gitExclude(root string, add, drop []string) error {
	if len(add) == 0 && len(drop) == 0 {
		return nil
	}
	out, err := exec.Command("git", "-C", root, "rev-parse", "--git-path", "info/exclude").Output()
	if err != nil {
		return nil // not a git repository
	}
	file := strings.TrimSpace(string(out))
	if !filepath.IsAbs(file) {
		file = filepath.Join(root, file)
	}
	b, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	text, changed := excludeEdit(string(b), add, drop)
	if !changed {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return statefile.WriteFile(file, []byte(text))
}

// excludeEdit is gitExclude's change to the file's text.
func excludeEdit(text string, add, drop []string) (string, bool) {
	var lines []string
	if strings.TrimRight(text, "\n") != "" {
		lines = strings.Split(strings.TrimRight(text, "\n"), "\n")
	}
	// AFK's lines: from its mark to the next blank line or comment.
	from, to := -1, -1
	for i, l := range lines {
		if t := strings.TrimRight(l, "\r"); t == excludeMark || t == oldExcludeMark {
			from, to = i+1, i+1
			for to < len(lines) && strings.TrimSpace(lines[to]) != "" && !strings.HasPrefix(strings.TrimSpace(lines[to]), "#") {
				to++
			}
			break
		}
	}
	gone := map[string]bool{}
	for _, d := range drop {
		gone[d] = true
	}
	has := map[string]bool{}
	var own []string
	changed := false
	if from >= 0 {
		for _, l := range lines[from:to] {
			if gone[strings.TrimRight(l, "\r")] {
				changed = true
				continue
			}
			own = append(own, l)
			has[strings.TrimRight(l, "\r")] = true
		}
	}
	for _, a := range add {
		if !has[a] {
			own = append(own, a)
			has[a] = true
			changed = true
		}
	}
	if !changed {
		return text, false
	}
	var out []string
	if from >= 0 {
		out = append(out, lines[:from]...)
		out = append(out, own...)
		out = append(out, lines[to:]...)
	} else {
		out = append(append(append(out, lines...), excludeMark), own...)
	}
	return strings.Join(out, "\n") + "\n", true
}

// noteUndecided says which project skills still wait for a scope.
func (p *projectSkills) noteUndecided(w io.Writer) {
	names, err := p.undecided()
	if err != nil || len(names) == 0 {
		return
	}
	fmt.Fprintf(w, "%s in %s %s for you to choose: afk skills scope <skill> project|global\n",
		strings.Join(names, ", "), projectSkillsDir, map[bool]string{true: "waits", false: "wait"}[len(names) == 1])
}

// renderProjectSkills is the project's skills as a grid: the CLIs AFK
// copies into, then the ones that read .agents/skills themselves.
func renderProjectSkills(p *projectSkills, s *skills.Status) string {
	if len(s.Skills) == 0 {
		return "No skills in " + projectSkillsDir + ".\n"
	}
	var b strings.Builder
	w := 6
	for _, sk := range s.Skills {
		w = max(w, len(sk.Name))
	}
	cols := harnessNames(s.Targets)
	b.WriteString(pad("SKILL", w+2) + pad("SCOPE", 10))
	for _, c := range append(append(append([]string{}, cols...), p.native...), p.deps.unsupported...) {
		b.WriteString(pad(c, len(c)+2))
	}
	b.WriteString("\n")
	for _, sk := range s.Skills {
		scope := sk.Scope
		if scope == "" {
			scope = "?"
		}
		if !sk.Central {
			scope = "gone"
		}
		b.WriteString(pad(sk.Name, w+2) + pad(scope, 10))
		for _, c := range cols {
			b.WriteString(pad(projectMark(sk.Cells[c]), len(c)+2))
		}
		for _, c := range p.native {
			m := "✓"
			if !sk.Central {
				m = "·"
			}
			b.WriteString(pad(m, len(c)+2))
		}
		for _, c := range p.deps.unsupported {
			b.WriteString(pad("–", len(c)+2))
		}
		b.WriteString("\n")
	}
	if len(p.native) > 0 {
		fmt.Fprintf(&b, "%s %s %s %s.\n", strings.Join(p.native, ", "), map[bool]string{true: "reads", false: "read"}[len(p.native) == 1], projectSkillsDir, map[bool]string{true: "itself", false: "themselves"}[len(p.native) == 1])
	}
	return b.String()
}

func projectMark(c skills.Cell) string {
	switch c {
	case skills.Ask:
		return "?"
	case skills.Global:
		return "g"
	}
	return cellMark(c)
}

// projectSkillsDo runs a Skills tab action on the project's skills.
func projectSkillsDo(p *projectSkills, op string, args ...string) (string, error) {
	two := func() (string, string, error) {
		if len(args) != 2 {
			return "", "", fmt.Errorf("skills %s needs a skill and a second argument", op)
		}
		return args[0], args[1], nil
	}
	d := p.deps
	switch op {
	case "scope":
		sk, scope, err := two()
		if err != nil {
			return "", err
		}
		if err := p.setScope(sk, scope); err != nil {
			return "", err
		}
		if _, err := p.sync(); err != nil {
			return "", err
		}
		if scope == skills.ScopeGlobal {
			return sk + " is now a central skill too. Press s to copy it into every CLI.", nil
		}
		return sk + " is installed for this project.", nil
	case "keep", "restore":
		sk, h, err := two()
		if err != nil {
			return "", err
		}
		if op == "keep" {
			if _, err := d.env.Keep(d.targets, sk, h); err != nil {
				return "", err
			}
			return fmt.Sprintf("%s's %s is now the project's copy. Press s to copy it into the other CLIs.", h, sk), nil
		}
		res, err := d.env.Restore(d.targets, sk, h)
		if err != nil {
			return "", err
		}
		_ = p.exclude(res.Done)
		return fmt.Sprintf("Put the project's %s back in %s (its copy is backed up).", sk, h), nil
	case "enable", "disable":
		sk, h, err := two()
		if err != nil {
			return "", err
		}
		if err := d.env.SetEnabled(sk, h, op == "enable"); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s %sd for %s in this project. Press s to apply it.", sk, op, h), nil
	}
	return "", fmt.Errorf("unknown project skills action %q", op)
}
