package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	repair := `~/work/\[drafts`
	if runtime.GOOS == "windows" {
		// A backslash separates folders there: ? is the spelling the
		// advice names.
		repair = "~/work/?drafts"
	}
	if err := SetRuleField(paths, "drafts", "repo", repair); err != nil {
		t.Errorf("repair: %v", err)
	}
	if f, err := Load(paths.Config); err != nil || len(f.Warnings) != 0 || f.Config.Route.Rules[0].Repo != repair {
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
	paths := writeRulesConfig(t, home, "version = 1\n\n[[route.rule]]\nname = \"\u200fno free\"\nnever = [\"free\"]\n")
	s, err := Resolve(Env{Home: home})
	if err != nil || len(s.Rules) != 1 || len(s.Warnings) != 1 || !strings.Contains(s.Warnings[0].Msg, "the rule still holds") {
		t.Errorf("config.toml: %+v %v %v", s.Rules, s.Warnings, err)
	}
	// It can be renamed to a plain name, and not to another marked one.
	if err := SetRuleField(paths, "\u200fno free", "name", "\u200estill marked"); err == nil {
		t.Error("renamed to a name with a mark")
	}
	if err := SetRuleField(paths, "\u200fno free", "name", "no free"); err != nil {
		t.Errorf("rename: %v", err)
	}
	// A project's rule that was in force stays in force.
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	mkdirs(t, filepath.Join(repo, ".afk"), filepath.Join(repo, ".git"))
	if err := os.WriteFile(filepath.Join(repo, ".afk", "config.json"), []byte("{\"route\":{\"rules\":[{\"name\":\"\u200fno codex\",\"never\":[\"codex\"]}]}}"), 0o644); err != nil {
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

// A part AFK can't read as a pattern is matched as it is written, behind
// a linked home directory and when that folder is itself a link.
func TestAnUnreadablePartIsMatchedAsWrittenBehindALinkToo(t *testing.T) {
	base := realTemp(t)
	realHome := filepath.Join(base, "vol", "u")
	home := filepath.Join(base, "home-u")
	api := filepath.Join(realHome, "work", "[drafts", "api")
	mkdirs(t, api)
	if err := os.Symlink(realHome, home); err != nil {
		t.Skip(err)
	}
	// Control: with a home that is no link the rule holds as written.
	if !MatchPath("~/work/[drafts/api", api, realHome) {
		t.Fatal("control: as written, it should hold")
	}
	// Control: the last part before ** is handled.
	if !MatchPath("~/work/[drafts/**", api, home) {
		t.Error("linked home: ~/work/[drafts/** doesn't hold")
	}
	for _, pattern := range []string{"~/work/[drafts/api", "~/work/[drafts/api/**", "~/work/[drafts/*"} {
		if !MatchPath(pattern, api, home) {
			t.Errorf("linked home: %q doesn't hold in ~/work/[drafts/api though it is matched as written without the link", pattern)
		}
	}
	// And when the folder with the bracket is itself the link.
	data := filepath.Join(base, "data", "x")
	mkdirs(t, data, filepath.Join(realHome, "clients"))
	if err := os.Symlink(data, filepath.Join(realHome, "clients", "[acme")); err != nil {
		t.Skip(err)
	}
	if !MatchPath("~/clients/[acme/**", data, realHome) {
		t.Error("~/clients/[acme is a link: the rule doesn't hold in the folder it leads to")
	}
}

// The home directory "~" stands for is a folder: a bracket in its name is
// that bracket, not a set.
func TestAHomeDirectoryIsNotReadAsAPattern(t *testing.T) {
	base := realTemp(t)
	home := filepath.Join(base, "u[ab]")
	other := filepath.Join(base, "ua")
	mkdirs(t, filepath.Join(home, "work", "acme"), filepath.Join(other, "work", "acme"))
	if !MatchPath("~/work/**", filepath.Join(home, "work", "acme"), home) {
		t.Error("home is u[ab]: ~/work/** doesn't hold in ~/work/acme")
	}
	if MatchPath("~/work/**", filepath.Join(other, "work", "acme"), home) {
		t.Error("home is u[ab]: ~/work/** holds under ua, someone else's home")
	}
}

// A rule whose name AFK would no longer write still can't be given a
// pattern AFK can't read: each field being set is checked.
func TestSetRefusesAnUnreadablePatternWhateverElseIsWrongWithTheRule(t *testing.T) {
	home := t.TempDir()
	paths := writeRulesConfig(t, home, "version = 1\n\n[[route.rule]]\nname = \"\u200fno free\"\nnever = [\"free\"]\n")
	err := SetRuleField(paths, "\u200fno free", "repo", "~/work/[other")
	if err == nil {
		b, _ := os.ReadFile(paths.Config)
		t.Errorf("AFK wrote a pattern it can't read:\n%s", b)
	}
	// The same in one call that also leaves the name alone.
	paths = writeRulesConfig(t, home, "version = 1\n\n[[route.rule]]\nname = \"\u200fno free\"\nnever = [\"free\"]\n")
	if err := SetRuleFields(paths, "\u200fno free", []RuleField{{"never", "free,local"}, {"repo", "/srv/[x"}}); err == nil {
		t.Error("AFK wrote a pattern it can't read (several fields)")
	}
}

// "A route preference comes from the nearest file that sets one" holds
// when the nearest file uses the older router.prefer_free_for_low_risk
// and the repository root the newer route.prefer_free.
func TestTheNearestFileDecidesUnderTheOlderKeyToo(t *testing.T) {
	base := realTemp(t)
	repo := filepath.Join(base, "mono")
	svc := filepath.Join(repo, "svc")
	mkdirs(t, filepath.Join(repo, ".git"), filepath.Join(repo, ".afk"), filepath.Join(svc, ".afk"))
	if err := os.WriteFile(filepath.Join(repo, ".afk", "config.json"), []byte(`{"route":{"prefer_free":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svc, ".afk", "config.json"), []byte(`{"router":{"prefer_free_for_low_risk":false}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Resolve(Env{Home: base, Repo: svc})
	if err != nil {
		t.Fatal(err)
	}
	if s.PreferFree {
		t.Error("svc says prefer_free is off (older key); the root's route.prefer_free = true won")
	}
}

// A looser mode in a file above is warned about under that file's name,
// not the nearest file's.
func TestTheLooserModeWarningNamesTheFileTheKeyIsIn(t *testing.T) {
	base := realTemp(t)
	repo := filepath.Join(base, "mono")
	svc := filepath.Join(repo, "svc")
	mkdirs(t, filepath.Join(repo, ".git"), filepath.Join(repo, ".afk"), filepath.Join(svc, ".afk"))
	if err := os.WriteFile(filepath.Join(repo, ".afk", "config.json"), []byte(`{"permissions":{"default":"yolo"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svc, ".afk", "config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Resolve(Env{Home: base, Repo: svc})
	if err != nil {
		t.Fatal(err)
	}
	warned := false
	for _, w := range s.Warnings {
		if w.Key != "permissions.default" {
			continue
		}
		warned = true
		if w.File != filepath.Join(repo, ".afk", "config.json") {
			t.Errorf("the warning names %s; the key is in the root's file", strings.TrimPrefix(w.File, base))
		}
	}
	if !warned {
		t.Error("a looser mode in the root's file drew no warning")
	}
}

// More folders under a pattern's wildcards than AFK looks through: the
// rule is taken to apply, and that is a different answer from a match, so
// whoever shows the rule can say why it holds here.
func TestALookupCutShortSaysSo(t *testing.T) {
	base := realTemp(t)
	home := filepath.Join(base, "home")
	for i := 0; i < 70; i++ {
		for j := 0; j < 70; j++ {
			mkdirs(t, filepath.Join(home, "src", fmt.Sprintf("org%02d", i), fmt.Sprintf("repo%02d", j)))
		}
	}
	elsewhere := filepath.Join(base, "personal", "notes")
	mkdirs(t, elsewhere)
	inside := filepath.Join(home, "src", "org01", "repo02", "client-a")
	mkdirs(t, inside)
	const wide = "~/src/*/*/client-*"
	if got := LookupPath(wide, elsewhere, home); got != TakenToMatch {
		t.Errorf("LookupPath over 4,900 folders = %v, want TakenToMatch", got)
	}
	if got := LookupAny(wide, []string{elsewhere}, home); got != TakenToMatch || !MatchAny(wide, []string{elsewhere}, home) {
		t.Errorf("LookupAny = %v", got)
	}
	// The folder the pattern names as written is a match, with no lookup.
	if got := LookupPath(wide, inside, home); got != Matches {
		t.Errorf("the folder the pattern names: %v", got)
	}
	// A tree of ordinary size is looked through in full.
	if got := LookupPath("~/src/org0?/repo0?/client-*", elsewhere, home); got != NoMatch {
		t.Errorf("100 folders: %v, want NoMatch", got)
	}
	if TakenToMatchNote == "" {
		t.Error("nothing to say about it")
	}
}

// Links to files lead to no folder. A folder full of them doesn't use up
// the links AFK follows, so the one link that does lead to the task's
// folder is still found.
func TestLinksToFilesDoNotUseUpTheLookup(t *testing.T) {
	base := realTemp(t)
	home := filepath.Join(base, "home")
	clients := filepath.Join(home, "clients")
	target := filepath.Join(base, "vol", "acme")
	mkdirs(t, clients, target)
	file := filepath.Join(base, "a-file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= maxLookupLinks+10; i++ {
		if err := os.Symlink(file, filepath.Join(clients, fmt.Sprintf("a%04d", i))); err != nil {
			t.Skip(err)
		}
	}
	if err := os.Symlink(target, filepath.Join(clients, "zz-acme")); err != nil {
		t.Skip(err)
	}
	if got := LookupPath("~/clients/*", target, home); got != Matches {
		t.Errorf("the linked folder after %d links to files: %v, want Matches", maxLookupLinks+11, got)
	}
	elsewhere := filepath.Join(base, "elsewhere")
	mkdirs(t, elsewhere)
	if got := LookupPath("~/clients/*", elsewhere, home); got != NoMatch {
		t.Errorf("a folder no link leads to: %v, want NoMatch", got)
	}
}

func TestLiteralSegments(t *testing.T) {
	for seg, want := range map[string]string{
		"acme":      "acme",
		`\[acme`:    "[acme",
		`a\*b\?c`:   "a*b?c",
		"[drafts":   "[drafts", // unreadable: as written
		`trailing\`: `trailing\`,
	} {
		if got, ok := literal(seg); !ok || got != want {
			t.Errorf("literal(%q) = %q, %v; want %q", seg, got, ok, want)
		}
	}
	for _, seg := range []string{"*", "a?", "[ab]c", `\[a*`} {
		if got, ok := literal(seg); ok {
			t.Errorf("literal(%q) = %q, and it has a wildcard", seg, got)
		}
	}
}

// Where names are compared without regard to case, a class keeps the
// characters between its two ends as they are written.
func TestAClassKeepsItsRangeWhereCaseIsIgnored(t *testing.T) {
	was := foldCase
	defer func() { foldCase = was }()
	foldCase = true
	for _, tc := range []struct {
		pattern, dir string
		want         bool
	}{
		{"/work/[A-z]", "/work/_", true}, // _ is between Z and a
		{"/work/[A-z]", "/work/q", true},
		{"/work/Acme", "/work/acme", true},
		{"/work/[a-c]cme", "/work/Acme", true},
		{"/work/[a-c]cme", "/work/_cme", false},
	} {
		if got := MatchPath(tc.pattern, tc.dir, ""); got != tc.want {
			t.Errorf("%s against %s: %v, want %v", tc.pattern, tc.dir, got, tc.want)
		}
	}
	foldCase = false
	if MatchPath("/work/Acme", "/work/acme", "") {
		t.Error("with case kept, Acme matched acme")
	}
}

// A folder with more entries than one lookup reads is not read to its
// end: the lookup stops and the rule is taken to apply.
func TestAFolderTooLargeToReadCutsTheLookupShort(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	was := maxLookupEntries
	defer func() { maxLookupEntries = was }()
	maxLookupEntries = 50
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clients := filepath.Join(base, "clients")
	if err := os.MkdirAll(filepath.Join(base, "real", "acme"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(clients, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "real", "acme"), filepath.Join(clients, "acme")); err != nil {
		t.Skip(err)
	}
	pattern := filepath.ToSlash(clients) + "/*"
	if got := LookupPath(pattern, filepath.Join(base, "real", "acme"), ""); got != Matches {
		t.Fatalf("a small folder: %v, want Matches", got)
	}
	if got := LookupPath(pattern, filepath.Join(base, "elsewhere"), ""); got != NoMatch {
		t.Fatalf("a small folder, another project: %v, want NoMatch", got)
	}
	for i := 0; i < 60; i++ {
		if err := os.WriteFile(filepath.Join(clients, fmt.Sprintf("note-%03d.txt", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := LookupPath(pattern, filepath.Join(base, "elsewhere"), ""); got != TakenToMatch {
		t.Errorf("a folder over the limit: %v, want TakenToMatch", got)
	}
	// A match the pattern has as written needs no lookup at all.
	if got := LookupPath(pattern, filepath.Join(clients, "acme"), ""); got != Matches {
		t.Errorf("the path as written: %v, want Matches", got)
	}
}

// Each rule's warning points at its own [[route.rule]].
func TestARuleWarningPointsAtItsOwnRule(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	text := "version = 1\n\n[[route.rule]]\nname = \"one\"\nrepo = \"~/a/[\"\nnever = [\"free\"]\n\n[[route.rule]]\nname = \"two\"\nrepo = \"~/b/[\"\nnever = [\"free\"]\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Load(path)
	if err != nil || len(f.Warnings) != 2 {
		t.Fatalf("%+v %v", f, err)
	}
	if f.Warnings[0].Line != 3 || f.Warnings[1].Line != 8 || !strings.Contains(f.Warnings[1].Msg, `"two"`) {
		t.Errorf("warnings: %+v", f.Warnings)
	}
	// Two rules with one name: the error is at the second.
	text = strings.ReplaceAll(strings.ReplaceAll(text, "[\"\n", "x\"\n"), `"two"`, `"one"`)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Load(path)
	var probs Errors
	if !errors.As(err, &probs) || len(probs) != 1 || probs[0].Line != 8 {
		t.Errorf("two rules, one name: %v", err)
	}
}

// A project file above that is there and can't be read is said, not
// passed over as if the folder had none.
func TestAProjectFileThatCannotBeReadIsSaid(t *testing.T) {
	// The real path: on macOS the temp folder is behind a link.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "services", "api")
	for _, d := range []string{filepath.Join(root, ".git"), sub, filepath.Join(root, ".afk", "config.json")} {
		// A folder where the file would be: reading it fails for everyone,
		// root included.
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r := LoadRepo(sub)
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0].Msg, "can't be read") || r.Warnings[0].File != filepath.Join(root, ".afk", "config.json") {
		t.Errorf("from a subfolder: %+v", r.Warnings)
	}
	if r = LoadRepo(root); len(r.Warnings) != 1 || r.Exists {
		t.Errorf("at the root: %+v", r)
	}
	// No file, and a file where the .afk folder would be, are both no
	// config and no warning.
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, ".afk"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{other, t.TempDir()} {
		if r := LoadRepo(dir); len(r.Warnings) != 0 || r.Exists {
			t.Errorf("%s: %+v", dir, r)
		}
	}
}
