package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeRulesConfig(t *testing.T, home, body string) Paths {
	t.Helper()
	paths := PathsFor(home, nil)
	if err := os.MkdirAll(paths.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Config, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return paths
}

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func realTemp(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return base
}

// A config.toml that loaded yesterday loads today: what AFK now refuses
// to write, it warns about in a file that already has it, and the rule
// can be repaired or removed with afk.
func TestAnExistingRuleAFKWouldNotWriteStillLoads(t *testing.T) {
	const body = "version = 1\n\n[route]\nprefer = \"cheap\"\n\n[[route.rule]]\nname = \"drafts\"\nrepo = \"~/work/[drafts\"\nnever = [\"free\"]\n"
	home := t.TempDir()
	paths := writeRulesConfig(t, home, body)
	s, err := Resolve(Env{Home: home})
	if err != nil || len(s.Rules) != 1 {
		t.Fatalf("Resolve: %+v %v", s.Rules, err)
	}
	warned := false
	for _, w := range s.Warnings {
		warned = warned || (strings.Contains(w.Msg, `the rule "drafts"`) && strings.Contains(w.Msg, "matched as it is written"))
	}
	if !warned {
		t.Errorf("no warning names the rule: %v", s.Warnings)
	}
	// Until it is repaired the part is matched as written: the rule holds
	// in the folder its author meant, and nowhere else.
	if !s.Rules[0].Applies("coding", []string{filepath.Join(home, "work", "[drafts")}, home) || s.Rules[0].Applies("coding", []string{filepath.Join(home, "work", "d")}, home) {
		t.Error("the rule doesn't hold where it is written for")
	}
	// Another field can be changed while the pattern is as it is.
	if err := SetRuleField(paths, "drafts", "never", "free,local"); err != nil {
		t.Errorf("set never: %v", err)
	}
	// The pattern itself can't be given another unreadable value...
	if err := SetRuleField(paths, "drafts", "repo", "~/work/[other"); err == nil {
		t.Error("set took another pattern that can't be read")
	}
	// ...and can be repaired.
	if err := SetRuleField(paths, "drafts", "repo", `~/work/\[drafts`); err != nil {
		t.Errorf("repair: %v", err)
	}
	if f, err := Load(paths.Config); err != nil || len(f.Warnings) != 0 || f.Config.Route.Rules[0].Repo != `~/work/\[drafts` {
		t.Errorf("after the repair: %+v %v", f, err)
	}
	// Or removed, as it was.
	paths = writeRulesConfig(t, home, body)
	if ok, err := RemoveRule(paths, "drafts"); err != nil || !ok {
		t.Errorf("remove: %v %v", ok, err)
	}
}

func TestAnExistingNameWithATextDirectionMarkStillHolds(t *testing.T) {
	home := t.TempDir()
	paths := writeRulesConfig(t, home, "version = 1\n\n[[route.rule]]\nname = \"‏no free\"\nnever = [\"free\"]\n")
	s, err := Resolve(Env{Home: home})
	if err != nil || len(s.Rules) != 1 || len(s.Warnings) != 1 || !strings.Contains(s.Warnings[0].Msg, "the rule still holds") {
		t.Errorf("config.toml: %+v %v %v", s.Rules, s.Warnings, err)
	}
	// It can be renamed to a plain name, and not to another marked one.
	if err := SetRuleField(paths, "‏no free", "name", "‎still marked"); err == nil {
		t.Error("renamed to a name with a mark")
	}
	if err := SetRuleField(paths, "‏no free", "name", "no free"); err != nil {
		t.Errorf("rename: %v", err)
	}
	// A project's rule that was in force stays in force.
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	mkdirs(t, filepath.Join(repo, ".afk"), filepath.Join(repo, ".git"))
	if err := os.WriteFile(filepath.Join(repo, ".afk", "config.json"), []byte("{\"route\":{\"rules\":[{\"name\":\"‏no codex\",\"never\":[\"codex\"]}]}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err = Resolve(Env{Home: base, Repo: repo})
	if err != nil || len(s.Rules) != 1 || len(s.Warnings) != 1 {
		t.Errorf("the project's rule: rules=%+v warnings=%v err=%v", s.Rules, s.Warnings, err)
	}
}

// Every .afk/config.json between a folder and the root of its repository
// counts: going deeper never loses a rule or loosens the mode.
func TestEveryProjectFileOnTheWayUpHolds(t *testing.T) {
	base := realTemp(t)
	repo := filepath.Join(base, "mono")
	svc := filepath.Join(repo, "svc")
	deep := filepath.Join(svc, "internal", "api")
	mkdirs(t, filepath.Join(repo, ".git"), filepath.Join(repo, ".afk"), filepath.Join(svc, ".afk"), filepath.Join(deep, ".afk"))
	files := map[string]string{
		repo: `{"permissions":{"default":"edits"},"route":{"prefer":"cheap","rules":[{"name":"root","never":["grok"]}]}}`,
		svc:  `{"permissions":{"default":"read-only"},"route":{"rules":[{"name":"svc stays off Codex","never":["codex"]}]}}`,
	}
	for dir, text := range files {
		if err := os.WriteFile(filepath.Join(dir, ".afk", "config.json"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	names := func(r *Repo) string {
		var out []string
		for i, ru := range r.Rules {
			out = append(out, ru.Name+"@"+filepath.Base(filepath.Dir(filepath.Dir(r.RuleFiles[i]))))
		}
		return strings.Join(out, ", ")
	}
	// No file of its own: the nearest one is the project's, and the
	// root's rule holds as well.
	r := LoadRepo(filepath.Join(svc, "internal"))
	if got := names(r); got != "svc stays off Codex@svc, root@mono" || r.Mode != "read-only" || r.Prefer != "cheap" || r.Path != filepath.Join(svc, ".afk", "config.json") {
		t.Errorf("svc/internal: %s mode=%q prefer=%q path=%s", got, r.Mode, r.Prefer, r.Path)
	}
	// An empty file deeper down takes nothing away.
	if err := os.WriteFile(filepath.Join(deep, ".afk", "config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r = LoadRepo(deep)
	if got := names(r); got != "svc stays off Codex@svc, root@mono" || r.Mode != "read-only" || r.Prefer != "cheap" {
		t.Errorf("svc/internal/api with an empty file: %s mode=%q prefer=%q", got, r.Mode, r.Prefer)
	}
	// A deeper file can be stricter and can prefer otherwise; it can't
	// be looser.
	if err := os.WriteFile(filepath.Join(deep, ".afk", "config.json"), []byte(`{"permissions":{"default":"auto"},"route":{"prefer":"best","rules":[{"name":"root","never":["claude"]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r = LoadRepo(deep)
	if got := names(r); got != "root@api, svc stays off Codex@svc, root@mono" || r.Mode != "read-only" || r.Prefer != "best" {
		t.Errorf("svc/internal/api with its own file: %s mode=%q prefer=%q", got, r.Mode, r.Prefer)
	}
	s, err := Resolve(Env{Home: base, Repo: deep})
	if err != nil || len(s.Rules) != 3 || s.Rules[1].File != filepath.Join(svc, ".afk", "config.json") {
		t.Errorf("Resolve: %+v %v", s.Rules, err)
	}
	// At the root, only the root's.
	if r := LoadRepo(repo); names(r) != "root@mono" || r.Mode != "edits" {
		t.Errorf("root: %s mode=%q", names(r), r.Mode)
	}
	// Outside a repository there is nothing above to read.
	lone := filepath.Join(base, "lone", "sub")
	mkdirs(t, filepath.Join(base, "lone", ".afk"), lone)
	if err := os.WriteFile(filepath.Join(base, "lone", ".afk", "config.json"), []byte(files[repo]), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := LoadRepo(lone); len(r.Rules) != 0 || r.Exists {
		t.Errorf("outside a repository: %+v", r)
	}
}

// Many folders beside a linked repository don't stop the rule from
// reaching it, and a home directory that is a link is followed whatever
// the folder holds.
func TestARuleReachesALinkedFolderAmongMany(t *testing.T) {
	base := realTemp(t)
	home := filepath.Join(base, "home")
	clients := filepath.Join(home, "clients")
	real := filepath.Join(base, "data", "acme")
	mkdirs(t, clients, real, filepath.Join(real, "api"))
	if err := os.Symlink(real, filepath.Join(clients, "acme")); err != nil {
		t.Skip(err)
	}
	for i := 0; i < 300; i++ {
		mkdirs(t, filepath.Join(clients, fmt.Sprintf("c%03d", i)))
	}
	for pattern, want := range map[string]bool{
		"~/clients/*": true, "~/clients/*/**": true, "~/clients/a*": true, "~/clients/ac?e": true,
		"~/clients/b*": false, "~/clients/*/api": false, "~/other/*": false,
	} {
		if got := MatchPath(pattern, real, home); got != want {
			t.Errorf("MatchPath(%q, the linked folder) = %v", pattern, got)
		}
	}
	if !MatchPath("~/clients/*/api", filepath.Join(real, "api"), home) || MatchPath("~/clients/*", filepath.Join(base, "data", "other"), home) {
		t.Error("a folder below the link, or one no link leads to")
	}

	realHome := filepath.Join(base, "vol", "u")
	linked := filepath.Join(base, "home-u")
	src := filepath.Join(realHome, "src")
	mkdirs(t, src)
	if err := os.Symlink(realHome, linked); err != nil {
		t.Skip(err)
	}
	for i := 0; i < 300; i++ {
		mkdirs(t, filepath.Join(src, fmt.Sprintf("r%03d", i)))
	}
	for _, pattern := range []string{"~/src/*", "~/src/*/**", "~/src/r00?", "~/*/r007"} {
		if !MatchPath(pattern, filepath.Join(src, "r007"), linked) {
			t.Errorf("home is a link: %q doesn't hold in ~/src/r007", pattern)
		}
	}
	if MatchPath("~/src/*", filepath.Join(base, "vol", "other"), linked) {
		t.Error("home is a link: the rule holds outside it")
	}
}

// A real folder's name is a name, even with a pattern's characters in it.
func TestARealPathIsNotReadAsAPattern(t *testing.T) {
	base := realTemp(t)
	home := filepath.Join(base, "home")
	real := filepath.Join(base, "vol[ab]", "work")
	other := filepath.Join(base, "vola", "work", "acme")
	mkdirs(t, home, filepath.Join(real, "acme"), other)
	if err := os.Symlink(real, filepath.Join(home, "work")); err != nil {
		t.Skip(err)
	}
	if !MatchPath("~/work/**", filepath.Join(real, "acme"), home) {
		t.Error("~/work -> vol[ab]/work: the rule doesn't hold in the folder it names")
	}
	if MatchPath("~/work/**", other, home) {
		t.Error("~/work -> vol[ab]/work: the rule holds in vola/work/acme, another folder")
	}
	for in, want := range map[string]string{"plain": "plain", "a*b": `a\*b`, "[x]": `\[x]`, `back\slash`: `back\\slash`, "q?": `q\?`} {
		if got := escapeSeg(in); got != want {
			t.Errorf("escapeSeg(%q) = %q", in, got)
		}
	}
}

// When a pattern's wildcards cover more folders than AFK looks through,
// the rule is taken to apply: it never quietly stops holding.
func TestALookupThatIsCutShortFailsClosed(t *testing.T) {
	base := realTemp(t)
	home := filepath.Join(base, "home")
	clients := filepath.Join(home, "clients")
	mkdirs(t, clients, filepath.Join(base, "targets"))
	for i := 0; i <= maxLookupLinks+1; i++ {
		target := filepath.Join(base, "targets", fmt.Sprintf("t%04d", i))
		mkdirs(t, target)
		if err := os.Symlink(target, filepath.Join(clients, fmt.Sprintf("c%04d", i))); err != nil {
			t.Skip(err)
		}
	}
	elsewhere := filepath.Join(base, "elsewhere")
	mkdirs(t, elsewhere)
	if !MatchPath("~/clients/*", elsewhere, home) {
		t.Error("more links than AFK follows, and the rule quietly doesn't apply")
	}
	// A pattern with no wildcard before ** never looks anything up.
	if MatchPath("~/clients/c0001/**", elsewhere, home) {
		t.Error("a pattern without wildcards matched a folder it doesn't name")
	}
}

func TestManyDoubleStarsAreQuick(t *testing.T) {
	pat := "/" + strings.Repeat("**/", 14) + "zz"
	dir := "/" + strings.Repeat("a/", 22) + "b"
	done := make(chan bool, 1)
	go func() { done <- MatchPath(pat, dir, "") }()
	select {
	case got := <-done:
		if got {
			t.Error("matched")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still matching after 5s")
	}
	if !MatchPath("/"+strings.Repeat("**/", 14)+"b", dir, "") {
		t.Error("the same pattern ending in the folder's name doesn't match")
	}
}

// A link inside one repository that leads into another is the other
// repository, and only that.
func TestRuleRootsOfALinkIntoAnotherRepository(t *testing.T) {
	base := realTemp(t)
	a, b := filepath.Join(base, "a"), filepath.Join(base, "b")
	mkdirs(t, filepath.Join(a, ".git"), filepath.Join(b, ".git"), filepath.Join(b, "sub"))
	if err := os.Symlink(filepath.Join(b, "sub"), filepath.Join(a, "link")); err != nil {
		t.Skip(err)
	}
	if roots := RuleRoots(filepath.Join(a, "link")); len(roots) != 1 || roots[0] != b {
		t.Errorf("roots %v", roots)
	}
	// A link to a repository's root is that repository under both names.
	if err := os.Symlink(b, filepath.Join(base, "b-link")); err != nil {
		t.Skip(err)
	}
	if roots := RuleRoots(filepath.Join(base, "b-link", "sub")); len(roots) != 2 || roots[0] != b || roots[1] != filepath.Join(base, "b-link") {
		t.Errorf("roots %v", roots)
	}
}

func TestRemovingARuleFromACRLFFile(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"between two": {
			"version = 1\r\n\r\n[route]\r\nprefer = \"cheap\"\r\n\r\n[[route.rule]]\r\nname = \"a\"\r\nnever = [\"free\"]\r\n\r\n[[route.rule]]\r\nname = \"b\"\r\nnever = [\"local\"]\r\n",
			"version = 1\r\n\r\n[route]\r\nprefer = \"cheap\"\r\n\r\n[[route.rule]]\r\nname = \"b\"\r\nnever = [\"local\"]\r\n",
		},
		"the last": {
			"version = 1\r\n\r\n[[route.rule]]\r\nname = \"a\"\r\nnever = [\"free\"]\r\n",
			"version = 1\r\n",
		},
	} {
		paths := writeRulesConfig(t, t.TempDir(), tc.in)
		ok, err := RemoveRule(paths, "a")
		got, _ := os.ReadFile(paths.Config)
		if err != nil || !ok || string(got) != tc.want {
			t.Errorf("%s: ok=%v err=%v\n got %q\nwant %q", name, ok, err, got, tc.want)
		}
	}
}
