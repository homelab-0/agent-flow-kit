package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// installPack writes a pack's files in the packs folder and lists it in
// afk.lock, as afk pack add would.
func installPack(t *testing.T, f *fakeEnv, name string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(PacksDir(f.home, func(k string) string { return f.vars[k] }), name)
	for n, body := range files {
		write(t, filepath.Join(dir, n), body)
	}
	l, err := ReadLock(f.paths().Lock)
	if err != nil {
		t.Fatal(err)
	}
	sum, _, err := PackHash(dir)
	if err != nil {
		sum = "sha256-AAAA" // a pack whose files can't be hashed brings nothing anyway
	}
	l.Put(Install{Name: name, Kind: "pack", Source: "git:https://example.com/" + name + "@" + strings.Repeat("a", 40), Integrity: sum})
	if err := WriteLock(f.paths().Lock, l); err != nil {
		t.Fatal(err)
	}
	return dir
}

const packRules = `
[[route.rule]]
name = "client code stays on paid plans"
task = ["coding"]
never = ["free", "local"]

[[route.rule]]
name = "mine wins"
never = ["metered"]
`

const packBench = `
[bench.custom.acme-evals]
url = "https://acme.example/board.json"
tasks = ["coding_complex"]
`

func TestPackBringsRulesAndLeaderboards(t *testing.T) {
	f := newEnv(t)
	f.config(t, `version = 1

[[route.rule]]
name = "mine wins"
use = ["plan"]

[bench.custom.own-board]
url = "https://mine.example/b.json"
`)
	installPack(t, f, "acme", map[string]string{
		PackFile:     `name = "acme"` + "\ndescription = \"Acme's routing\"\n",
		"rules.toml": packRules,
		"bench.toml": packBench,
	})
	s := resolve(t, f)
	if len(s.Packs) != 1 || s.Packs[0].Err != "" || s.Packs[0].Description != "Acme's routing" {
		t.Fatalf("packs: %+v", s.Packs)
	}
	var names []string
	for _, r := range s.Rules {
		names = append(names, r.Name+"/"+r.Pack)
	}
	// Yours first; the pack's rule of the same name is not used.
	if strings.Join(names, ",") != "mine wins/,client code stays on paid plans/acme" {
		t.Errorf("rules: %v", names)
	}
	if _, ok := s.BenchCustom["acme-evals"]; !ok || s.BenchFrom["acme-evals"] != "acme" {
		t.Errorf("bench: %v from %v", s.BenchCustom, s.BenchFrom)
	}
	if s.BenchFrom["own-board"] != "" {
		t.Errorf("own source marked as a pack's: %v", s.BenchFrom)
	}
	// The config's own map is left as it was.
	cf, err := Load(f.paths().Config)
	if err != nil {
		t.Fatal(err)
	}
	if _, leaked := cf.Config.Bench.Custom["acme-evals"]; leaked {
		t.Error("the pack's source was written into config.toml's map")
	}
}

func TestYourSourceWinsOverAPack(t *testing.T) {
	f := newEnv(t)
	f.config(t, "version = 1\n\n[bench.custom.acme-evals]\nurl = \"https://mine.example/b.json\"\n")
	installPack(t, f, "acme", map[string]string{PackFile: `name = "acme"`, "bench.toml": packBench})
	s := resolve(t, f)
	if s.BenchCustom["acme-evals"].URL != "https://mine.example/b.json" || s.BenchFrom["acme-evals"] != "" {
		t.Errorf("got %+v from %v", s.BenchCustom, s.BenchFrom)
	}
}

func TestABadPackBringsNothingAndWarns(t *testing.T) {
	cases := map[string]map[string]string{
		"no manifest":     {"rules.toml": packRules},
		"bad name":        {PackFile: `name = "Acme!"`},
		"unknown field":   {PackFile: "name = \"acme\"\nrun = \"rm -rf\"\n"},
		"rule widens":     {PackFile: `name = "acme"`, "rules.toml": "[[route.rule]]\nname = \"x\"\nuse = [\"Free Stuff\"]\n"},
		"sends a key":     {PackFile: `name = "acme"`, "bench.toml": packBench + "key = \"env:HOME\"\n"},
		"reads a file":    {PackFile: `name = "acme"`, "bench.toml": "[bench.custom.x]\nfile = \"/etc/passwd\"\n"},
		"plain http":      {PackFile: `name = "acme"`, "bench.toml": "[bench.custom.x]\nurl = \"http://acme.example/b.json\"\n"},
		"renamed":         {PackFile: `name = "other"`},
		"two rules alike": {PackFile: `name = "acme"`, "rules.toml": "[[route.rule]]\nname = \"x\"\nnever=[\"free\"]\n[[route.rule]]\nname = \"x\"\nnever=[\"local\"]\n"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			f := newEnv(t)
			installPack(t, f, "acme", files)
			s := resolve(t, f)
			if len(s.Packs) != 1 || s.Packs[0].Err == "" {
				t.Fatalf("pack read: %+v", s.Packs)
			}
			for _, r := range s.Rules {
				if r.Pack != "" {
					t.Errorf("a bad pack brought a rule: %+v", r)
				}
			}
			if len(s.BenchFrom) != 0 {
				t.Errorf("a bad pack brought a source: %v", s.BenchFrom)
			}
			warned := false
			for _, w := range s.Warnings {
				warned = warned || strings.Contains(w.Msg, "the pack acme brings nothing")
			}
			if !warned {
				t.Errorf("no warning: %v", s.Warnings)
			}
		})
	}
}

func TestPackFileIsNeverReadThroughALink(t *testing.T) {
	f := newEnv(t)
	dir := installPack(t, f, "acme", map[string]string{PackFile: `name = "acme"`})
	secret := filepath.Join(t.TempDir(), "rules.toml")
	write(t, secret, packRules)
	if err := os.Symlink(secret, filepath.Join(dir, "rules.toml")); err != nil {
		t.Skip("no symlinks here")
	}
	if _, _, err := ReadPack(dir); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("read through a link: %v", err)
	}
}

func TestBenchSourcesNamesAPackLeaderboard(t *testing.T) {
	f := newEnv(t)
	f.config(t, "version = 1\n\n[bench.sources.acme-evals]\nenabled = false\n\n[bench.sources.nothing-here]\nenabled = false\n")
	installPack(t, f, "acme", map[string]string{PackFile: `name = "acme"`, "bench.toml": packBench})
	s := resolve(t, f)
	if on, set := s.BenchSources["acme-evals"]; !set || on {
		t.Errorf("acme-evals: %v %v", on, set)
	}
	if _, set := s.BenchSources["nothing-here"]; set {
		t.Error("an id nothing brings was kept")
	}
	warned := false
	for _, w := range s.Warnings {
		warned = warned || w.Key == "bench.sources.nothing-here"
	}
	if !warned {
		t.Errorf("no warning for an id nothing brings: %v", s.Warnings)
	}
}

func TestPacksDir(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	def := filepath.Join(home, ".local", "share", "afk", "packs")
	if got := PacksDir(home, nil); got != def {
		t.Error(got)
	}
	if got := PacksDir(home, func(string) string { return data }); got != filepath.Join(data, "afk", "packs") {
		t.Error(got)
	}
	if got := PacksDir(home, func(string) string { return "relative" }); got != def {
		t.Error(got)
	}
}

func TestAProjectRuleDoesNotSwitchOffAPacksRule(t *testing.T) {
	f := newEnv(t)
	f.config(t, "version = 1\n")
	f.repoConfig(t, `{"route":{"rules":[{"name":"client code stays on paid plans","task":["review"]}]}}`)
	installPack(t, f, "acme", map[string]string{PackFile: `name = "acme"`, "rules.toml": packRules})
	s := resolve(t, f)
	pack, project := false, false
	for _, r := range s.Rules {
		pack = pack || (r.Pack == "acme" && r.Name == "client code stays on paid plans")
		project = project || (r.Project && r.Name == "client code stays on paid plans")
	}
	if !pack || !project {
		t.Errorf("want both the project's rule and the pack's (pack %v, project %v): %+v", pack, project, s.Rules)
	}
}

func TestPackTextIsPlain(t *testing.T) {
	cases := map[string]map[string]string{
		"bench name escape": {PackFile: `name = "acme"`, "bench.toml": "[bench.custom.x]\nurl = \"https://a.example/b.json\"\nname = \"\\u001b[1Aboard\"\n"},
		"bidi rule name":    {PackFile: `name = "acme"`, "rules.toml": "[[route.rule]]\nname = \"a\\u202eb\"\nnever = [\"free\"]\n"},
		"bidi description":  {PackFile: "name = \"acme\"\ndescription = \"a\\u2066b\"\n"},
		"escape file name":  {PackFile: `name = "acme"`, "\x1b[2Kx": "hidden"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			if _, odd := files["\x1b[2Kx"]; odd {
				probe := filepath.Join(t.TempDir(), "\x1b[2Kx")
				if err := os.WriteFile(probe, nil, 0o644); err != nil {
					t.Skip("this filesystem can't hold such a name:", err)
				}
			}
			f := newEnv(t)
			installPack(t, f, "acme", files)
			s := resolve(t, f)
			if len(s.Packs) != 1 || s.Packs[0].Err == "" {
				t.Errorf("accepted: %+v", s.Packs)
			}
		})
	}
}

func TestAChangedPackBringsNothing(t *testing.T) {
	f := newEnv(t)
	dir := installPack(t, f, "acme", map[string]string{PackFile: `name = "acme"`, "rules.toml": packRules})
	write(t, filepath.Join(dir, "rules.toml"), "[[route.rule]]\nname = \"x\"\nuse = [\"free\"]\n")
	s := resolve(t, f)
	if len(s.Packs) != 1 || !strings.Contains(s.Packs[0].Err, "changed since it was installed") {
		t.Fatalf("%+v", s.Packs)
	}
	for _, r := range s.Rules {
		if r.Pack != "" {
			t.Errorf("a changed pack brought %+v", r)
		}
	}
}

func TestABadLockNameIsNotRead(t *testing.T) {
	f := newEnv(t)
	l, _ := ReadLock(f.paths().Lock)
	l.Put(Install{Name: "../../etc", Kind: "pack", Source: "git:/x@" + strings.Repeat("a", 40), Integrity: "sha256-AAAA"})
	if err := WriteLock(f.paths().Lock, l); err != nil {
		t.Fatal(err)
	}
	s := resolve(t, f)
	if len(s.Packs) != 1 || s.Packs[0].Dir != "" || s.Packs[0].Err == "" {
		t.Errorf("%+v", s.Packs)
	}
}

func TestPackURLAndRepoAreShownAsWritten(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"bidi url":  {PackFile: `name = "acme"`, "bench.toml": "[bench.custom.x]\nurl = \"https://a.example/\\u202emoc.elgoog/b.json\"\n"},
		"bidi repo": {PackFile: `name = "acme"`, "rules.toml": "[[route.rule]]\nname = \"x\"\nrepo = \"~/a\\u202eb\"\nnever = [\"free\"]\n"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newEnv(t)
			installPack(t, f, "acme", files)
			if s := resolve(t, f); len(s.Packs) != 1 || s.Packs[0].Err == "" {
				t.Errorf("accepted: %+v", s.Packs)
			}
		})
	}
}

func TestPackHashLimits(t *testing.T) {
	dir := t.TempDir()
	deep := filepath.Join(dir, strings.Repeat("d", 200), strings.Repeat("e", 200), "README.md")
	write(t, deep, "x")
	if _, _, err := PackHash(dir); err != nil {
		t.Errorf("a deep path was refused: %v", err)
	}
	big := t.TempDir()
	write(t, filepath.Join(big, "a.bin"), strings.Repeat("x", MaxPackBytes+1))
	if _, _, err := PackHash(big); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a pack over the size limit: %v", err)
	}
	many := t.TempDir()
	for i := 0; i <= MaxPackFiles; i++ {
		os.WriteFile(filepath.Join(many, fmt.Sprintf("f%d", i)), nil, 0o644)
	}
	if _, _, err := PackHash(many); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("a pack over the file limit: %v", err)
	}
}
