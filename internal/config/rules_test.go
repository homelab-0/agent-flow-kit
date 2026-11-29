package config

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestRouteRulesParseAndValidate(t *testing.T) {
	doc := `version = 1

[[route.rule]]
name = "security work goes to Claude"
task = ["security"]
use = ["claude"]

[[route.rule]]
name = "client code stays on paid plans"
repo = "~/work/acme/**"
never = ["free", "local", "gateway"]
`
	f, err := Parse("config.toml", []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	want := []RouteRule{
		{Name: "security work goes to Claude", Task: []string{"security"}, Use: []string{"claude"}},
		{Name: "client code stays on paid plans", Repo: "~/work/acme/**", Never: []string{"free", "local", "gateway"}},
	}
	if !reflect.DeepEqual(f.Config.Route.Rules, want) {
		t.Fatalf("rules %+v", f.Config.Route.Rules)
	}
	if len(f.Warnings) != 0 {
		t.Errorf("warnings %v", f.Warnings)
	}
	for name, body := range map[string]string{
		"no name":         `use = ["claude"]`,
		"unknown task":    "name = \"x\"\ntask = [\"sleeping\"]",
		"relative repo":   "name = \"x\"\nrepo = \"work/acme\"",
		"odd name in use": "name = \"x\"\nuse = [\"Claude Code\"]",
		"two-line name":   "name = \"a\\nb\"",
	} {
		if _, err := Parse("config.toml", []byte("version = 1\n[[route.rule]]\n"+body+"\n")); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	twice := "version = 1\n[[route.rule]]\nname = \"a\"\nuse = [\"claude\"]\n[[route.rule]]\nname = \"a\"\nnever = [\"free\"]\n"
	if _, err := Parse("config.toml", []byte(twice)); err == nil || !strings.Contains(err.Error(), `two rules are called "a"`) {
		t.Errorf("two rules with one name: %v", err)
	}
}

func TestMatchPath(t *testing.T) {
	home := "/home/me"
	for _, tc := range []struct {
		pattern, dir string
		want         bool
	}{
		{"~/work/acme/**", "/home/me/work/acme", true},
		{"~/work/acme/**", "/home/me/work/acme/api", true},
		{"~/work/acme/**", "/home/me/work/acme/api/v2", true},
		{"~/work/acme/**", "/home/me/work/acme-old", false},
		{"~/work/acme/**", "/home/me/work", false},
		{"~/work/acme", "/home/me/work/acme", true},
		{"~/work/acme", "/home/me/work/acme/api", false},
		{"~/work/*", "/home/me/work/acme", true},
		{"~/work/*", "/home/me/work/acme/api", false},
		{"~/work/*-client", "/home/me/work/big-client", true},
		{"/srv/**/secret", "/srv/a/b/secret", true},
		{"/srv/**/secret", "/srv/secret", true},
		{"/srv/**/secret", "/srv/a/open", false},
		{"~", "/home/me", true},
		{"/**", "/anything/at/all", true},
		// A part that can't be read as a pattern is matched as written.
		{"~/work/[", "/home/me/work/[", true},
		{"~/work/[", "/home/me/work/x", false},
		{"~/work/[drafts/**", "/home/me/work/[drafts/api", true},
		{"/a/b", "a/b", false}, // a relative folder is not /a/b
		{"/", "/", true},
		{"/", "/x", false},
	} {
		if got := MatchPath(tc.pattern, tc.dir, home); got != tc.want {
			t.Errorf("MatchPath(%q, %q) = %v", tc.pattern, tc.dir, got)
		}
	}
}

func TestRuleApplies(t *testing.T) {
	home := "/home/me"
	sec := Rule{RouteRule: RouteRule{Name: "s", Task: []string{"security", "review"}, Use: []string{"claude"}}}
	if !sec.Applies("security", []string{"/x"}, home) || !sec.Applies("review", []string{"/x"}, home) || sec.Applies("coding", []string{"/x"}, home) {
		t.Error("task condition")
	}
	acme := Rule{RouteRule: RouteRule{Name: "a", Repo: "~/work/acme/**", Never: []string{"free"}}}
	if !acme.Applies("coding", []string{"/home/me/work/acme/api"}, home) || acme.Applies("coding", []string{"/home/me/play"}, home) {
		t.Error("repo condition")
	}
	both := Rule{RouteRule: RouteRule{Name: "b", Task: []string{"security"}, Repo: "~/work/**", Use: []string{"claude"}}}
	if both.Applies("security", []string{"/elsewhere"}, home) || both.Applies("coding", []string{"/home/me/work/x"}, home) || !both.Applies("security", []string{"/home/me/work/x"}, home) {
		t.Error("both conditions must hold")
	}
	always := Rule{RouteRule: RouteRule{Name: "all", Never: []string{"metered"}}}
	if !always.Applies("quick", []string{"/anywhere"}, home) {
		t.Error("a rule with no condition always applies")
	}
	// A project's rule is for that project, wherever it is checked out.
	proj := Rule{RouteRule: RouteRule{Name: "p", Never: []string{"free"}}, Project: true}
	if !proj.Applies("coding", []string{"/tmp/clone"}, home) {
		t.Error("project rule")
	}
	if (RouteRule{Name: "empty"}).Does() || !(RouteRule{Name: "x", Never: []string{"free"}}).Does() {
		t.Error("Does")
	}
}

func TestProjectRulesOnlyNarrow(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "proj")
	if err := os.MkdirAll(filepath.Join(repo, ".afk"), 0o755); err != nil {
		t.Fatal(err)
	}
	paths := PathsFor(home, nil)
	if err := AddRule(paths, RouteRule{Name: "mine", Never: []string{"metered"}}); err != nil {
		t.Fatal(err)
	}
	project := `{"route": {"rules": [
		{"name": "no free tiers for this code", "never": ["free"]},
		{"name": "reviews stay on Claude", "task": ["review"], "use": ["claude"]},
		{"name": "elsewhere", "repo": "~/other/**", "never": ["plan"]},
		{"name": "bad task", "task": ["napping"], "never": ["plan"]},
		{"name": "no free tiers for this code", "never": ["local"]}
	]}}`
	if err := os.WriteFile(filepath.Join(repo, ".afk", "config.json"), []byte(project), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Resolve(Env{Home: home, Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, ru := range s.Rules {
		names = append(names, ru.Name)
		if ru.Project != (ru.Name != "mine") {
			t.Errorf("%s: project %v", ru.Name, ru.Project)
		}
	}
	// Your rule stays, and the project's well-formed ones are added.
	if got := strings.Join(names, "|"); got != "mine|no free tiers for this code|reviews stay on Claude" {
		t.Errorf("rules %q", got)
	}
	var warned []string
	for _, w := range s.Warnings {
		warned = append(warned, w.String())
	}
	all := strings.Join(warned, "\n")
	for _, want := range []string{"route.rules[2].repo", "route.rules[3].task", "route.rules[4].name"} {
		if !strings.Contains(all, want) {
			t.Errorf("no warning for %s in\n%s", want, all)
		}
	}
	// Anything but a list of rules is ignored whole, with a warning.
	if err := os.WriteFile(filepath.Join(repo, ".afk", "config.json"), []byte(`{"route": {"rules": [{"name": "x", "allow": ["metered"]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err = Resolve(Env{Home: home, Repo: repo})
	if err != nil || len(s.Rules) != 1 || len(s.Warnings) == 0 {
		t.Errorf("an unknown field: rules %+v warnings %v err %v", s.Rules, s.Warnings, err)
	}
}

func TestRulesAreEditedInPlace(t *testing.T) {
	home := t.TempDir()
	paths := PathsFor(home, nil)
	if err := os.MkdirAll(paths.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	start := `version = 1

# how I route
[route]
prefer = "cheap" # keep this

# the security rule
[[route.rule]]
name = "security work goes to Claude" # named by me
task = ["security"]
use = ["claude"]

# trusted folders
[trust]
repos = ["~/src"]
`
	if err := os.WriteFile(paths.Config, []byte(start), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		b, err := os.ReadFile(paths.Config)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if err := AddRule(paths, RouteRule{Name: "client code stays on paid plans", Repo: "~/work/acme/**", Never: []string{"free", "local"}}); err != nil {
		t.Fatal(err)
	}
	got := read()
	if !strings.HasPrefix(got, start) || !strings.HasSuffix(got, "\n[[route.rule]]\nname = \"client code stays on paid plans\"\nrepo = \"~/work/acme/**\"\nnever = [\"free\", \"local\"]\n") {
		t.Fatalf("after add:\n%s", got)
	}
	if err := AddRule(paths, RouteRule{Name: "client code stays on paid plans", Never: []string{"free"}}); err == nil {
		t.Error("a second rule with the same name was added")
	}
	// Change one field, add one, take one out; the rest is untouched.
	for _, c := range [][3]string{
		{"security work goes to Claude", "use", "claude, codex"},
		{"security work goes to Claude", "never", "free"},
		{"security work goes to Claude", "task", ""},
		{"client code stays on paid plans", "repo", "~/work/**"},
	} {
		if err := SetRuleField(paths, c[0], c[1], c[2]); err != nil {
			t.Fatalf("%v: %v", c, err)
		}
	}
	got = read()
	for _, want := range []string{
		"# the security rule\n[[route.rule]]\nname = \"security work goes to Claude\" # named by me\nuse = [\"claude\", \"codex\"]\nnever = [\"free\"]\n\n# trusted folders\n[trust]",
		"repo = \"~/work/**\"\n",
		"prefer = \"cheap\" # keep this",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	// A value the file can't take is refused and nothing is written.
	before := read()
	if err := SetRuleField(paths, "security work goes to Claude", "task", "napping"); err == nil {
		t.Error("an unknown task was saved")
	}
	if err := SetRuleField(paths, "no such rule", "use", "claude"); err == nil {
		t.Error("a rule that isn't there was changed")
	}
	if err := SetRuleField(paths, "security work goes to Claude", "name", "client code stays on paid plans"); err == nil {
		t.Error("a rule was renamed to another's name")
	}
	if read() != before {
		t.Error("a refused change touched the file")
	}
	if err := SetRuleField(paths, "security work goes to Claude", "name", "security goes to Claude"); err != nil {
		t.Fatal(err)
	}
	// Removing a rule takes its comment with it and leaves the next table's.
	if ok, err := RemoveRule(paths, "security goes to Claude"); err != nil || !ok {
		t.Fatalf("remove: %v %v", ok, err)
	}
	got = read()
	if strings.Contains(got, "security") || !strings.Contains(got, "prefer = \"cheap\" # keep this\n\n# trusted folders\n[trust]\nrepos = [\"~/src\"]\n") {
		t.Errorf("after remove:\n%s", got)
	}
	if ok, err := RemoveRule(paths, "security goes to Claude"); err != nil || ok {
		t.Errorf("removing it twice: %v %v", ok, err)
	}
	s, err := Resolve(Env{Home: home})
	if err != nil || len(s.Rules) != 1 || s.Rules[0].Repo != "~/work/**" {
		t.Errorf("left: %+v %v", s.Rules, err)
	}
}

func TestAddRuleStartsTheFile(t *testing.T) {
	home := t.TempDir()
	paths := PathsFor(home, nil)
	if err := AddRule(paths, RouteRule{Name: "draft"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(paths.Config)
	if string(b) != Template+"\n[[route.rule]]\nname = \"draft\"\n" {
		t.Errorf("file:\n%s", b)
	}
	if err := AddRule(paths, RouteRule{Name: ""}); err == nil {
		t.Error("a rule with no name was added")
	}
}

// A task's folder is known by its real path, so a pattern that reaches it
// through a symlink (a home directory that is one) still matches.
func TestMatchPathThroughASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realHome := filepath.Join(base, "real-home")
	if err := os.MkdirAll(filepath.Join(realHome, "work", "acme", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	if err := os.Symlink(realHome, home); err != nil {
		t.Fatal(err)
	}
	api := filepath.Join(realHome, "work", "acme", "api")
	for pattern, want := range map[string]bool{
		"~/work/acme/**":       true,
		"~/work/*/api":         true,
		"~/work/acme/api":      true,
		"~/work/acme/not-yet":  false,
		"~/work/other/**":      false,
		home + "/work/acme/**": true,
	} {
		if got := MatchPath(pattern, api, home); got != want {
			t.Errorf("MatchPath(%q) = %v, want %v", pattern, got, want)
		}
	}
	// A pattern for a folder that doesn't exist yet matches once it does.
	later := filepath.Join(realHome, "work", "next", "app")
	if MatchPath("~/work/next/**", later, home) != true {
		t.Error("a pattern whose folder doesn't exist yet doesn't match its path")
	}
}

func TestMatchPathEdges(t *testing.T) {
	home := "/home/me"
	for _, tc := range []struct {
		pattern, dir string
		want         bool
	}{
		{"~/work/acme/", "/home/me/work/acme", true},
		{"~/work/acme/**/", "/home/me/work/acme/x", true},
		{"~/work/acme/../acme/**", "/home/me/work/acme/x", true},
		{"~//work//acme", "/home/me/work/acme", true},
		{"~/**/acme", "/home/me/acme", true},
		{`~/work/acme \[old]/**`, "/home/me/work/acme [old]/x", true},
		{"~/**", "", false}, // no folder is known: no path rule applies
		// What follows ~ is one path with it.
		{"~/work/..", "/home/me", true},
		{"~/work/../**", "/home/me/x", true},
		{"~/./work", "/home/me/work", true},
		{"~/..", "/home", true},
		{"~/../you/**", "/home/you/x", true},
		{"~/../..", "/home", false},
	} {
		if runtime.GOOS == "windows" && strings.Contains(tc.pattern, `\`) {
			continue // a backslash separates folders there
		}
		if got := MatchPath(tc.pattern, tc.dir, home); got != tc.want {
			t.Errorf("MatchPath(%q, %q) = %v, want %v", tc.pattern, tc.dir, got, tc.want)
		}
	}
	if MatchPath("~/work/acme/**", "/work/acme/x", "") {
		t.Error("with no home, ~/work/acme/** matched /work/acme/x")
	}
}

// macOS and Windows open ~/Work/Acme and ~/work/acme as one folder, so a
// rule for one holds for the other there. Linux keeps them apart.
func TestMatchPathFoldsCaseWhereTheFileSystemDoes(t *testing.T) {
	was := foldCase
	defer func() { foldCase = was }()
	foldCase = true
	if !MatchPath("~/Work/Acme/**", "/home/me/work/acme/api", "/home/me") || !MatchPath("/srv/client-*", "/srv/Client-A", "") {
		t.Error("a pattern that differs only in case didn't match")
	}
	if MatchPath("~/work/acme/**", "/home/me/work/other", "/home/me") {
		t.Error("folding case matched another folder")
	}
	foldCase = false
	if MatchPath("~/Work/Acme/**", "/home/me/work/acme/api", "/home/me") {
		t.Error("case was folded where the file system keeps it")
	}
}

// A repository reached through a symlink that a wildcard covers
// (~/clients/acme -> /data/acme with a rule for ~/clients/*) is matched
// whichever path the task was started from.
func TestARuleHoldsThroughASymlinkAWildcardCovers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(base, "data", "acme")
	home := filepath.Join(base, "home")
	for _, d := range []string{filepath.Join(real, ".git"), filepath.Join(real, "api"), filepath.Join(home, "clients")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(home, "clients", "acme")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	for _, started := range []string{link, filepath.Join(link, "api"), real, filepath.Join(real, "api")} {
		roots := RuleRoots(started)
		if roots[0] != real {
			t.Fatalf("RuleRoots(%s) = %v, want the real git root first", started, roots)
		}
		for pattern, want := range map[string]bool{
			"~/clients/acme/**": true,
			"~/clients/acme":    true,
			"~/clients/*":       true,
			"~/clients/*/**":    true,
			"~/clients/**":      strings.HasPrefix(started, link), // "**" is not walked to find links
			"~/clients/a?me":    true,
			"~/clients/other":   false,
			"~/other/*":         false,
		} {
			ru := Rule{RouteRule: RouteRule{Name: "x", Repo: pattern, Never: []string{"free"}}}
			if got := ru.Applies("coding", roots, home); got != want {
				t.Errorf("started in %s: %q applies = %v, want %v", strings.TrimPrefix(started, base), pattern, got, want)
			}
		}
	}
	if got := RuleRoots(""); got != nil {
		t.Errorf("RuleRoots of no folder: %v", got)
	}
}

func TestARepoPatternThatCannotBeReadIsRefused(t *testing.T) {
	repos := []string{"~/work/[", "~/work/[a-/**"}
	if runtime.GOOS != "windows" {
		// On Windows a backslash separates folders and escapes nothing.
		repos = append(repos, `~/work/x\`)
	}
	for _, repo := range repos {
		ru := RouteRule{Name: "x", Repo: repo, Never: []string{"free"}}
		if got := ru.advice(); len(got) != 1 || got[0].field != "repo" || got[0].msg == "" {
			t.Errorf("%q was accepted (%v)", repo, got)
		}
		if err := AddRule(PathsFor(t.TempDir(), nil), ru); err == nil || !strings.Contains(err.Error(), "can't be read as a pattern") {
			t.Errorf("afk rules add took %q: %v", repo, err)
		}
	}
	if err := AddRule(PathsFor(t.TempDir(), nil), RouteRule{Name: "safe\u202eeerf", Never: []string{"free"}}); err == nil || !strings.Contains(err.Error(), "text-direction") {
		t.Errorf("a name that reorders text was added: %v", err)
	}
	for _, repo := range []string{"~/work/[ab]cme/**", `~/work/acme \[old]`, "~/work/*/?", "/"} {
		if got := (RouteRule{Name: "x", Repo: repo, Never: []string{"free"}}).advice(); len(got) != 0 {
			t.Errorf("%q was refused: %v", repo, got)
		}
	}
	home := t.TempDir()
	if err := AddRule(PathsFor(home, nil), RouteRule{Name: "x", Repo: "~/work/[", Never: []string{"free"}}); err == nil || !strings.Contains(err.Error(), "repo") {
		t.Errorf("afk rules add took a pattern that matches nothing: %v", err)
	}
	if runtime.GOOS == "windows" {
		return // the escaped bracket below is a Unix spelling
	}
	// A bracket in a folder's name survives the trip through config.toml.
	const lit = `~/work/acme \[old]/**`
	if err := AddRule(PathsFor(home, nil), RouteRule{Name: "old", Repo: lit, Never: []string{"free"}}); err != nil {
		t.Fatal(err)
	}
	s, err := Resolve(Env{Home: home})
	if err != nil || len(s.Rules) != 1 || s.Rules[0].Repo != lit || !s.Rules[0].Applies("coding", []string{filepath.Join(home, "work", "acme [old]", "api")}, home) {
		t.Errorf("after a round trip: %+v %v", s.Rules, err)
	}
}

// Removing a rule takes the rule and the comment right above it, and
// nothing else: what follows it stays, and so do the blank lines of the
// rest of the file.
func TestRemovingARuleKeepsWhatFollowsIt(t *testing.T) {
	home := t.TempDir()
	paths := PathsFor(home, nil)
	if err := os.MkdirAll(paths.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const rule = "# the rule\n[[route.rule]]\nname = \"gone\"\nnever = [\"free\"]\n"
	for name, tc := range map[string][2]string{
		"a comment after the last rule": {
			"version = 1\n\n" + rule + "\n# TODO: ask Sam about the gateway\n# second line\n",
			"version = 1\n\n# TODO: ask Sam about the gateway\n# second line\n",
		},
		"a comment before the next table, a blank line apart": {
			"version = 1\n\n" + rule + "\n# a note of mine\n\n# trusted folders\n[trust]\nrepos = [\"~/src\"]\n",
			"version = 1\n\n# a note of mine\n\n# trusted folders\n[trust]\nrepos = [\"~/src\"]\n",
		},
		"blank lines elsewhere": {
			"version = 1\n\n\n\n[route]\nprefer = \"cheap\"\n\n\n" + rule + "\n\n[trust]\nrepos = [\"~/src\"]\n",
			"version = 1\n\n\n\n[route]\nprefer = \"cheap\"\n\n\n[trust]\nrepos = [\"~/src\"]\n",
		},
		"the only thing in the file": {
			"version = 1\n\n" + rule,
			"version = 1\n",
		},
		"between two rules": {
			"version = 1\n\n[[route.rule]]\nname = \"a\"\nuse = [\"claude\"]\n\n" + rule + "\n[[route.rule]]\nname = \"b\"\nuse = [\"codex\"]\n",
			"version = 1\n\n[[route.rule]]\nname = \"a\"\nuse = [\"claude\"]\n\n[[route.rule]]\nname = \"b\"\nuse = [\"codex\"]\n",
		},
	} {
		if err := os.WriteFile(paths.Config, []byte(tc[0]), 0o600); err != nil {
			t.Fatal(err)
		}
		if ok, err := RemoveRule(paths, "gone"); err != nil || !ok {
			t.Fatalf("%s: %v %v", name, ok, err)
		}
		if b, _ := os.ReadFile(paths.Config); string(b) != tc[1] {
			t.Errorf("%s: file is now\n%q\nwant\n%q", name, b, tc[1])
		}
	}
}

// Several fields are changed in one write, or not at all.
func TestSetRuleFieldsIsAllOrNothing(t *testing.T) {
	home := t.TempDir()
	paths := PathsFor(home, nil)
	if err := AddRule(paths, RouteRule{Name: "r", Task: []string{"security"}, Use: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(paths.Config)
	for name, fields := range map[string][]RuleField{
		"a bad later field":      {{"use", "codex"}, {"never", "Not A Token"}},
		"a bad task":             {{"never", "free"}, {"task", "napping"}},
		"an empty name":          {{"use", "codex"}, {"name", " "}},
		"a field a rule has not": {{"use", "codex"}, {"colour", "red"}},
	} {
		if err := SetRuleFields(paths, "r", fields); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if b, _ := os.ReadFile(paths.Config); string(b) != string(before) {
			t.Fatalf("%s: a refused change wrote part of itself:\n%s", name, b)
		}
	}
	// The new name comes last however the fields are ordered.
	if err := SetRuleFields(paths, "r", []RuleField{{"name", "renamed"}, {"use", "codex"}, {"task", ""}, {"repo", "~/work/**"}}); err != nil {
		t.Fatal(err)
	}
	s, err := Resolve(Env{Home: home})
	want := RouteRule{Name: "renamed", Repo: "~/work/**", Use: []string{"codex"}}
	if err != nil || len(s.Rules) != 1 || !reflect.DeepEqual(s.Rules[0].RouteRule, want) {
		t.Errorf("after the change: %+v %v", s.Rules, err)
	}
}

// A rule written as an inline list is read, and AFK says why it can't
// change it instead of saying it isn't there.
func TestARuleInAnInlineListIsNotReportedMissing(t *testing.T) {
	home := t.TempDir()
	paths := PathsFor(home, nil)
	if err := os.MkdirAll(paths.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := "version = 1\n\n[route]\nrule = [{ name = \"inline\", never = [\"free\"] }]\n"
	if err := os.WriteFile(paths.Config, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := Resolve(Env{Home: home}); err != nil || len(s.Rules) != 1 {
		t.Fatalf("the inline rule isn't read: %+v %v", s.Rules, err)
	}
	if ok, err := RemoveRule(paths, "inline"); ok || err == nil || !strings.Contains(err.Error(), "afk config edit") {
		t.Errorf("remove: %v %v", ok, err)
	}
	if err := SetRuleField(paths, "inline", "use", "claude"); err == nil || !strings.Contains(err.Error(), "afk config edit") {
		t.Errorf("set: %v", err)
	}
	if ok, err := RemoveRule(paths, "not there"); ok || err != nil {
		t.Errorf("a rule that isn't there: %v %v", ok, err)
	}
	if b, _ := os.ReadFile(paths.Config); string(b) != doc {
		t.Errorf("the file changed:\n%s", b)
	}
}

// A project's file holds in the project's subfolders: going deeper never
// loses a rule.
func TestTheProjectFileHoldsInSubfolders(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "repos", "app")
	sub := filepath.Join(repo, "internal", "api")
	for _, d := range []string{filepath.Join(repo, ".git"), filepath.Join(repo, ".afk"), sub} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	rootFile := `{"route":{"prefer":"cheap","rules":[{"name":"no Codex in this repo","never":["codex"]}]}}`
	if err := os.WriteFile(filepath.Join(repo, ".afk", "config.json"), []byte(rootFile), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{repo, sub} {
		s, err := Resolve(Env{Home: home, Repo: dir})
		if err != nil || len(s.Rules) != 1 || s.Rules[0].Name != "no Codex in this repo" || !s.Rules[0].Project || s.Prefer != "cheap" {
			t.Errorf("in %s: rules %+v prefer %q err %v", strings.TrimPrefix(dir, home), s.Rules, s.Prefer, err)
		}
	}
	// A subfolder with a file of its own sets its own preference, and the
	// root's rules still hold.
	if err := os.MkdirAll(filepath.Join(sub, ".afk"), 0o755); err != nil {
		t.Fatal(err)
	}
	subFile := `{"route":{"prefer":"best","rules":[{"name":"the API stays off free tiers","never":["free"]}]}}`
	if err := os.WriteFile(filepath.Join(sub, ".afk", "config.json"), []byte(subFile), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Resolve(Env{Home: home, Repo: sub})
	if err != nil || len(s.Rules) != 2 || s.Rules[0].Name != "the API stays off free tiers" || s.Rules[1].Name != "no Codex in this repo" || s.Prefer != "best" {
		t.Errorf("with a file of its own: rules %+v prefer %q err %v", s.Rules, s.Prefer, err)
	}
	// A folder outside any repository reads only its own file.
	out := filepath.Join(home, "notes")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	if s, err := Resolve(Env{Home: home, Repo: out}); err != nil || len(s.Rules) != 0 {
		t.Errorf("outside a repository: %+v %v", s.Rules, err)
	}
}
