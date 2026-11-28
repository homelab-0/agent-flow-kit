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
		{"~/work/[", "/home/me/work/[", false}, // a broken pattern matches nothing
	} {
		if got := MatchPath(tc.pattern, tc.dir, home); got != tc.want {
			t.Errorf("MatchPath(%q, %q) = %v", tc.pattern, tc.dir, got)
		}
	}
}

func TestRuleApplies(t *testing.T) {
	home := "/home/me"
	sec := Rule{RouteRule: RouteRule{Name: "s", Task: []string{"security", "review"}, Use: []string{"claude"}}}
	if !sec.Applies("security", "/x", home) || !sec.Applies("review", "/x", home) || sec.Applies("coding", "/x", home) {
		t.Error("task condition")
	}
	acme := Rule{RouteRule: RouteRule{Name: "a", Repo: "~/work/acme/**", Never: []string{"free"}}}
	if !acme.Applies("coding", "/home/me/work/acme/api", home) || acme.Applies("coding", "/home/me/play", home) {
		t.Error("repo condition")
	}
	both := Rule{RouteRule: RouteRule{Name: "b", Task: []string{"security"}, Repo: "~/work/**", Use: []string{"claude"}}}
	if both.Applies("security", "/elsewhere", home) || both.Applies("coding", "/home/me/work/x", home) || !both.Applies("security", "/home/me/work/x", home) {
		t.Error("both conditions must hold")
	}
	always := Rule{RouteRule: RouteRule{Name: "all", Never: []string{"metered"}}}
	if !always.Applies("quick", "/anywhere", home) {
		t.Error("a rule with no condition always applies")
	}
	// A project's rule is for that project, wherever it is checked out.
	proj := Rule{RouteRule: RouteRule{Name: "p", Never: []string{"free"}}, Project: true}
	if !proj.Applies("coding", "/tmp/clone", home) {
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
