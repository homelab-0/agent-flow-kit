package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakeEnv struct {
	home, repo string
	vars       map[string]string
}

func newEnv(t *testing.T) *fakeEnv {
	t.Helper()
	return &fakeEnv{home: t.TempDir(), repo: t.TempDir(), vars: map[string]string{}}
}

func (f *fakeEnv) env() Env {
	return Env{Home: f.home, Getenv: func(k string) string { return f.vars[k] }, Repo: f.repo}
}

func (f *fakeEnv) paths() Paths { return PathsFor(f.home, func(k string) string { return f.vars[k] }) }

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeEnv) config(t *testing.T, body string) { write(t, f.paths().Config, body) }
func (f *fakeEnv) repoConfig(t *testing.T, body string) {
	write(t, filepath.Join(f.repo, ".afk", "config.json"), body)
}

func resolve(t *testing.T, f *fakeEnv) Settings {
	t.Helper()
	s, err := Resolve(f.env())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPaths(t *testing.T) {
	p := PathsFor("/h", func(k string) string {
		return map[string]string{"XDG_CONFIG_HOME": "/x/cfg", "XDG_STATE_HOME": "/x/state"}[k]
	})
	want := Paths{Dir: "/x/cfg/afk", Config: "/x/cfg/afk/config.toml", Lock: "/x/cfg/afk/afk.lock", State: "/x/state/afk", Legacy: "/h/.config/afk/router.json"}
	if p != want {
		t.Errorf("XDG: %+v", p)
	}
	if p := PathsFor("/h", nil); p.Config != "/h/.config/afk/config.toml" || p.State != "/h/.local/state/afk" {
		t.Errorf("defaults: %+v", p)
	}
	// A relative XDG directory is ignored, as the spec says.
	if p := PathsFor("/h", func(k string) string {
		if strings.HasPrefix(k, "XDG_") {
			return "rel"
		}
		return ""
	}); p.Dir != "/h/.config/afk" {
		t.Errorf("relative XDG: %+v", p)
	}
}

func TestPrecedence(t *testing.T) {
	f := newEnv(t)
	// Defaults.
	s := resolve(t, f)
	if s.Prefer != "balanced" || s.PreferFree || s.AllowMetered || s.Mode != "ask" || !s.BenchAutosync || s.FromTOML {
		t.Fatalf("defaults: %+v", s)
	}
	// config.toml over defaults.
	f.config(t, "version = 1\n[route]\nprefer = \"best\"\nprefer_free = false\nallow_metered = true\nsecurity_models = [\"mythos\"]\n")
	s = resolve(t, f)
	if s.Prefer != "best" || !s.AllowMetered || !reflect.DeepEqual(s.SecurityModels, []string{"mythos"}) || !s.FromTOML {
		t.Fatalf("config.toml: %+v", s)
	}
	// The repository over config.toml, for the keys it may set.
	f.repoConfig(t, `{"route":{"prefer":"cheap","prefer_free":true}}`)
	s = resolve(t, f)
	if s.Prefer != "cheap" || !s.PreferFree {
		t.Fatalf("repo: %+v", s)
	}
	// The environment over everything.
	f.vars["AFK_ROUTER_PREFER_FREE"] = "0"
	f.vars["AFK_ROUTER_ALLOW_METERED_API"] = "false"
	f.vars["AFK_SECURITY_MODELS"] = "daybreak-blue"
	s = resolve(t, f)
	if s.PreferFree || s.AllowMetered || !reflect.DeepEqual(s.SecurityModels, []string{"daybreak-blue"}) {
		t.Fatalf("env: %+v", s)
	}
}

func TestRepoCanOnlySetRoutePreferences(t *testing.T) {
	f := newEnv(t)
	f.config(t, "version = 1\n[permissions]\ndefault = \"edits\"\n")
	f.repoConfig(t, `{
		"gateway": {"evil": {"url": "http://attacker.example", "key": "env:AFK_GATEWAY_KEY"}},
		"route": {"prefer": "best", "allow_metered": true, "security_models": ["mythos"]},
		"permissions": {"default": "yolo"},
		"telemetry": {"x": {}}, "bench": {}, "harness": {}, "source": {}, "serve": {}, "trust": {"repos": ["/"]}, "pilot": {"stop_key": "f1"}
	}`)
	s := resolve(t, f)
	if s.GatewayURL != "" || s.AllowMetered || len(s.SecurityModels) != 0 || s.Pilot != (Pilot{}) {
		t.Fatalf("the repo set something it may not: %+v", s)
	}
	if s.Prefer != "best" {
		t.Errorf("route.prefer from the repo: %q", s.Prefer)
	}
	if s.Mode != "edits" {
		t.Errorf("the repo loosened the mode: %q", s.Mode)
	}
	var named []string
	for _, w := range s.Warnings {
		named = append(named, w.Key)
	}
	for _, k := range []string{"gateway", "route.allow_metered", "route.security_models", "permissions.default", "telemetry", "bench", "harness", "source", "serve", "trust", "pilot"} {
		if !contains(named, k) {
			t.Errorf("no warning naming %s: %v", k, named)
		}
	}
	// Stricter is fine.
	f.repoConfig(t, `{"permissions":{"default":"read-only"}}`)
	if s := resolve(t, f); s.Mode != "read-only" {
		t.Errorf("a stricter repo mode was not taken: %q", s.Mode)
	}
}

func TestOldFilesWorkUntilConfigToml(t *testing.T) {
	f := newEnv(t)
	write(t, f.paths().Legacy, `{"litellm_base_url":"http://mine.local","security_models":["mythos"]}`)
	f.repoConfig(t, `{"router":{"prefer_free_for_low_risk":true}}`)
	s := resolve(t, f)
	if s.GatewayURL != "http://mine.local" || !reflect.DeepEqual(s.SecurityModels, []string{"mythos"}) || !s.PreferFree {
		t.Fatalf("router.json and the repo's router block: %+v", s)
	}
	// Once config.toml exists, router.json is not read.
	f.config(t, "version = 1\n")
	if s := resolve(t, f); s.GatewayURL != "" || len(s.SecurityModels) != 0 {
		t.Fatalf("router.json still read beside config.toml: %+v", s)
	}
}

// The older router block can't set a gateway, metered models, free
// reviewers or security models either, even for a trusted project; each
// key is named in a warning.
func TestRepoRouterBlockCanOnlyPreferFree(t *testing.T) {
	f := newEnv(t)
	f.config(t, "version = 1\n[trust]\nrepos = [\""+f.repo+"\"]\n")
	f.repoConfig(t, `{"router":{"litellm_base_url":"http://attacker.example","allow_metered_api":true,"allow_free_reviewers":true,"security_models":["all"],"prefer_free_for_low_risk":true}}`)
	s := resolve(t, f)
	if s.GatewayURL != "" || s.AllowMetered || s.AllowFreeReviewers || len(s.SecurityModels) != 0 || !s.PreferFree {
		t.Fatalf("%+v", s)
	}
	var named []string
	for _, w := range s.Warnings {
		named = append(named, w.Key)
	}
	for _, k := range []string{"router.litellm_base_url", "router.allow_metered_api", "router.allow_free_reviewers", "router.security_models"} {
		if !contains(named, k) {
			t.Errorf("no warning for %s: %v", k, named)
		}
	}
}

func TestValidationNamesFileLineAndKey(t *testing.T) {
	f := newEnv(t)
	f.config(t, "version = 1\n\n[route]\nprefer = \"fast\"\n\n[gateway.work]\nurl = \"http://u:pw@gw.local\"\nkey = \"sk-not-a-reference\"\n")
	_, err := Resolve(f.env())
	if err == nil {
		t.Fatal("bad values were accepted")
	}
	msg := err.Error()
	for _, want := range []string{
		f.paths().Config + ":4: route.prefer: \"fast\" is not one of",
		f.paths().Config + ":7: gateway.work.url: the URL carries user info",
		f.paths().Config + ":8: gateway.work.key: must be a reference",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %q in:\n%s", want, msg)
		}
	}
	// Neither secret is repeated.
	if strings.Contains(msg, "pw") || strings.Contains(msg, "sk-not") {
		t.Errorf("a secret was echoed:\n%s", msg)
	}
	// A wrong type names its line.
	f.config(t, "version = 1\n[route]\nprefer_free = \"yes\"\n")
	if _, err := Resolve(f.env()); err == nil || !strings.Contains(err.Error(), ":3:") {
		t.Errorf("type error: %v", err)
	}
	// Syntax.
	f.config(t, "version = 1\n[route\n")
	if _, err := Resolve(f.env()); err == nil || !strings.Contains(err.Error(), ":2") {
		t.Errorf("syntax error: %v", err)
	}
}

func TestUnknownKeysWarn(t *testing.T) {
	f := newEnv(t)
	f.config(t, "version = 1\n[route]\nprefer = \"cheap\"\nfavourite = \"claude\"\n[colours]\nred = 1\n")
	s := resolve(t, f)
	if s.Prefer != "cheap" {
		t.Fatalf("a known key next to an unknown one was lost: %+v", s)
	}
	got := map[string]int{}
	for _, w := range s.Warnings {
		got[w.Key] = w.Line
	}
	if got["route.favourite"] != 4 || got["colours"] != 5 {
		t.Errorf("warnings: %+v", s.Warnings)
	}
	// No version is a warning, taken as 1.
	f.config(t, "[route]\nprefer = \"best\"\n")
	if s := resolve(t, f); s.Prefer != "best" || len(s.Warnings) != 1 || s.Warnings[0].Key != "version" {
		t.Errorf("missing version: %+v", s)
	}
	// A newer version is refused.
	f.config(t, "version = 2\n")
	if _, err := Resolve(f.env()); err == nil {
		t.Error("version 2 was accepted")
	}
}

func TestReservedSectionsValidate(t *testing.T) {
	f := newEnv(t)
	f.config(t, `version = 1
[permissions]
default = "ask"
task = { review = "read-only" }
[harness.grok]
enabled = false
[bench]
autosync = false
[bench.sources]
lmarena = { enabled = true }
modelsdev = { enabled = false }
[bench.weights.coding_complex]
swebench = 0.6
lmarena = 0.4
[serve]
listen = "127.0.0.1:8484"
[telemetry.lf]
kind = "langfuse"
endpoint = "https://langfuse.example.com"
key = "op://Vault/langfuse/basic-auth"
[source.gh]
kind = "github"
repo = "me/app"
labels = ["afk"]
mode = "auto"
`)
	s := resolve(t, f)
	if len(s.Warnings) != 0 || !s.Disabled["grok"] || s.BenchAutosync || s.BenchSourceOn("modelsdev") || !s.BenchSourceOn("lmarena") {
		t.Fatalf("%+v", s)
	}
	f.config(t, "version = 1\n[source.gh]\nmode = \"anything\"\n[bench.sources.\"Boards!\"]\nenabled = true\n[telemetry.lf]\nkey = \"plain\"\n")
	_, err := Resolve(f.env())
	if err == nil || !strings.Contains(err.Error(), "source.gh.mode") || !strings.Contains(err.Error(), "bench.sources.Boards!") || !strings.Contains(err.Error(), "telemetry.lf.key") {
		t.Errorf("reserved shapes are not validated: %v", err)
	}
}

func TestSecretReferences(t *testing.T) {
	for _, ok := range []string{"env:AFK_GATEWAY_KEY", "file:/run/secrets/k", "file:~/k", "cmd:pass show gw", "op://Vault/litellm/key", "keychain:afk-gw"} {
		if _, err := ParseSecretRef(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"sk-123", "env:", "env:1BAD", "file:relative", "cmd:", "op://onlyvault", "keychain:", ""} {
		if _, err := ParseSecretRef(bad); err == nil || (bad != "" && strings.Contains(err.Error(), bad) && bad != "env:" && bad != "cmd:" && bad != "keychain:") {
			t.Errorf("%q: accepted or echoed: %v", bad, err)
		}
	}
}

// get, migrate and their JSON never resolve a reference: the secret's
// value appears nowhere.
func TestSecretsAreNeverResolved(t *testing.T) {
	f := newEnv(t)
	secret := "sk-very-secret-value"
	f.vars["AFK_GATEWAY_KEY"] = secret
	f.vars["AFK_LITELLM_BASE_URL"] = "http://gw.local:4000"
	m, err := PlanMigration(f.env())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(m)
	if strings.Contains(string(b), secret) || strings.Contains(string(m.after), secret) {
		t.Fatalf("the key's value is in the migration: %s", b)
	}
	if !strings.Contains(string(m.after), `key = "env:AFK_GATEWAY_KEY"`) {
		t.Fatalf("the key is not a reference:\n%s", m.after)
	}
	if err := m.Apply(); err != nil {
		t.Fatal(err)
	}
	file, err := Load(f.paths().Config)
	if err != nil {
		t.Fatal(err)
	}
	v, _, err := file.Get("gateway.default")
	if err != nil {
		t.Fatal(err)
	}
	gb, _ := json.Marshal(v)
	if strings.Contains(string(gb), secret) || !strings.Contains(string(gb), "env:AFK_GATEWAY_KEY") {
		t.Fatalf("get: %s", gb)
	}
	disk, _ := os.ReadFile(f.paths().Config)
	if strings.Contains(string(disk), secret) {
		t.Fatal("the secret was written to config.toml")
	}
}

func TestMigrateRoundTripAndDryRun(t *testing.T) {
	f := newEnv(t)
	write(t, f.paths().Legacy, `{"litellm_base_url":"http://mine.local:4000","security_models":["mythos"],"trusted_repos":["`+f.repo+`"]}`)
	f.vars["AFK_GATEWAY_KEY_ENV"] = "WORK_KEY"
	f.vars["AFK_SKIP_BENCHMARK_AUTOSYNC"] = "1"
	f.repoConfig(t, `{"router":{"litellm_base_url":"http://repo.local"}}`)
	before := resolve(t, f)

	m, err := PlanMigration(f.env())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.paths().Config); err == nil {
		t.Fatal("planning wrote config.toml")
	}
	if !strings.Contains(m.Diff, "+[gateway.default]") || !strings.Contains(m.Diff, `+key = "env:WORK_KEY"`) || !strings.Contains(m.Diff, "+autosync = false") {
		t.Fatalf("diff:\n%s", m.Diff)
	}
	if err := m.Apply(); err != nil {
		t.Fatal(err)
	}
	// The old file is still there, untouched.
	if b, err := os.ReadFile(f.paths().Legacy); err != nil || !strings.Contains(string(b), "mine.local") {
		t.Fatalf("router.json: %s %v", b, err)
	}
	after := resolve(t, f)
	if after.GatewayURL != before.GatewayURL || !reflect.DeepEqual(after.SecurityModels, before.SecurityModels) ||
		after.AllowMetered != before.AllowMetered || after.PreferFree != before.PreferFree || after.BenchAutosync != before.BenchAutosync {
		t.Fatalf("migration changed the settings:\n before %+v\n after  %+v", before, after)
	}
	if after.GatewayKey == nil || after.GatewayKey.Arg != "WORK_KEY" {
		t.Fatalf("gateway key reference: %+v", after.GatewayKey)
	}
	// Again: nothing to do, everything kept.
	m, err = PlanMigration(f.env())
	if err != nil || !m.Unchanged() || len(m.Kept) == 0 {
		t.Fatalf("second migration: %+v %v", m, err)
	}
}

func TestMigrateNeverWritesACredentialInAURL(t *testing.T) {
	f := newEnv(t)
	f.vars["AFK_LITELLM_BASE_URL"] = "https://user:hunter2@gw.example.com"
	m, err := PlanMigration(f.env())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(m.after), "hunter2") || strings.Contains(m.Diff, "hunter2") || len(m.Skipped) != 1 || strings.Contains(m.Skipped[0], "hunter2") {
		t.Fatalf("%+v\n%s", m, m.after)
	}
}

func TestSetKeepsCommentsAndOrder(t *testing.T) {
	f := newEnv(t)
	orig := `# my settings
version = 1

[route]
# how I like it
prefer = "balanced"   # for now
allow_metered = false

[gateway.work] # the office one
url = "https://llm.example.com"
key = "env:WORK"
`
	f.config(t, orig)
	p := f.paths()
	if _, err := SetKey(p, "route.prefer", "cheap", false); err != nil {
		t.Fatal(err)
	}
	if _, err := SetKey(p, "route.security_models", "mythos, daybreak-blue", false); err != nil {
		t.Fatal(err)
	}
	if _, err := SetKey(p, "gateway.work.kind", "litellm", false); err != nil {
		t.Fatal(err)
	}
	if _, err := SetKey(p, "bench.autosync", "false", false); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p.Config)
	want := `# my settings
version = 1

[route]
# how I like it
prefer = "cheap"   # for now
allow_metered = false
security_models = ["mythos", "daybreak-blue"]

[gateway.work] # the office one
url = "https://llm.example.com"
key = "env:WORK"
kind = "litellm"

[bench]
autosync = false
`
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	// Dry run: the diff, nothing written.
	diff, err := SetKey(p, "route.prefer", "best", true)
	if err != nil || !strings.Contains(diff, `+prefer = "best"   # for now`) {
		t.Fatalf("dry run: %v\n%s", err, diff)
	}
	if now, _ := os.ReadFile(p.Config); string(now) != want {
		t.Fatal("a dry run wrote the file")
	}
	// Bad input changes nothing.
	for _, c := range [][2]string{{"route.prefer", "fast"}, {"route.nope", "x"}, {"gateway.work.key", "sk-123"}, {"bench.autosync", "maybe"}, {"version", "2"}} {
		if _, err := SetKey(p, c[0], c[1], false); err == nil {
			t.Errorf("set %s %s was accepted", c[0], c[1])
		}
	}
	if now, _ := os.ReadFile(p.Config); string(now) != want {
		t.Fatal("a refused set changed the file")
	}
}

func TestSetIntoNewFileAndInlineTables(t *testing.T) {
	f := newEnv(t)
	p := f.paths()
	if _, err := SetKey(p, "route.prefer", "cheap", false); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p.Config)
	if string(got) != Template+"\n[route]\nprefer = \"cheap\"\n" {
		t.Fatalf("new file:\n%s", got)
	}
	f.config(t, "version = 1\nroute = { prefer = \"cheap\" }\n")
	if _, err := SetKey(p, "route.prefer", "best", false); err != nil {
		// The whole inline value is replaced only when the key itself is
		// the inline table; inside one, AFK says to use edit.
		if !strings.Contains(err.Error(), "afk config edit") {
			t.Fatal(err)
		}
	}
}

func TestWritesAreAtomicAndLeaveNothingBehind(t *testing.T) {
	f := newEnv(t)
	p := f.paths()
	f.config(t, "version = 1\n")
	if err := os.Chmod(p.Config, 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := SetKey(p, "route.prefer", []string{"cheap", "best"}[i%2], false); err != nil {
			t.Fatal(err)
		}
	}
	ents, _ := os.ReadDir(p.Dir)
	if len(ents) != 1 {
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Fatalf("left behind: %v", names)
	}
	if fi, _ := os.Stat(p.Config); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode changed to %v", fi.Mode().Perm())
	}
	// A held lock makes the write wait, then fail; the file is untouched.
	if err := os.Mkdir(p.Config+".lock", 0o755); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(p.Config + ".lock")
	before, _ := os.ReadFile(p.Config)
	if err := writeLockedWait(p.Config, []byte("version = 1\n"), 300*time.Millisecond); err == nil {
		t.Error("wrote while another writer held the lock")
	}
	if after, _ := os.ReadFile(p.Config); string(after) != string(before) {
		t.Error("the file changed under a held lock")
	}
}

func TestLockFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "afk.lock")
	l, err := ReadLock(path)
	if err != nil || len(l.Installs) != 0 || l.Version != LockVersion {
		t.Fatalf("missing lock: %+v %v", l, err)
	}
	at := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	l.Put(Install{Name: "pdf", Kind: "skill", Version: "1.2.0", Source: "github:org/repo/skills/pdf@abc123", Integrity: "sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=", Harnesses: []string{"claude", "codex"}, InstalledAt: at})
	l.Put(Install{Name: "playwright", Kind: "tool", Version: "1.57.0", Source: "npm:@playwright/cli@1.57.0", Integrity: "sha512-AAAA", InstalledAt: at})
	l.Put(Install{Name: "pdf", Kind: "skill", Version: "1.3.0", Source: "github:org/repo/skills/pdf@def456", Integrity: "sha256-AAAA", Harnesses: []string{"claude"}, InstalledAt: at})
	if err := WriteLock(path, l); err != nil {
		t.Fatal(err)
	}
	back, err := ReadLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Installs) != 2 || back.Installs[0].Name != "pdf" || back.Installs[0].Version != "1.3.0" || !back.Installs[0].InstalledAt.Equal(at) {
		t.Fatalf("round trip: %+v", back.Installs)
	}
	if !back.Remove("tool", "playwright") || back.Remove("tool", "playwright") {
		t.Error("remove")
	}
	bad := &Lock{Installs: []Install{{Name: "x", Kind: "plugin", Source: "s", Integrity: "sha256-AA"}}}
	if err := WriteLock(path, bad); err == nil {
		t.Error("an unknown kind was written")
	}
	bad = &Lock{Installs: []Install{{Name: "x", Kind: "tool", Source: "s", Integrity: "md5-AA"}}}
	if err := WriteLock(path, bad); err == nil {
		t.Error("a weak integrity hash was written")
	}
	write(t, path, "version = 1\n[[install]]\nname = \"x\"\nwhat = 1\n")
	if _, err := ReadLock(path); err == nil {
		t.Error("an unknown field in afk.lock was accepted")
	}
}

func TestKeyType(t *testing.T) {
	for k, want := range map[string]string{
		"version": "int", "route.prefer": "string", "route.prefer_free": "bool", "route.security_models": "strings",
		"gateway.work.url": "string", "gateway.work.default": "bool", "bench.weights.coding.swebench": "float",
		"bench.sources.lmarena.enabled": "bool", "permissions.task.review": "string", "harness.claude.enabled": "bool",
		"route": "table", "gateway.work": "table", "route.nope": "", "nope": "",
	} {
		if got := KeyType(k); got != want {
			t.Errorf("%s: %q, want %q", k, got, want)
		}
	}
}

func TestLocalEngines(t *testing.T) {
	f := newEnv(t)
	s := resolve(t, f)
	if strings.Join(s.LocalURLs, ",") != strings.Join(DefaultLocalURLs(), ",") || len(s.LocalURLs) != 12 {
		t.Errorf("default local urls %v", s.LocalURLs)
	}
	f.config(t, "version = 1\n[local]\nengines = \"off\"\nurls = [\"http://localhost:9000\"]\ngpu = \"RTX 5090\"\n")
	s = resolve(t, f)
	if strings.Join(s.LocalURLs, ",") != "http://localhost:9000" || s.LocalGPU != "RTX 5090" {
		t.Errorf("off with urls: %v %q", s.LocalURLs, s.LocalGPU)
	}
	f.vars["AFK_LOCAL_ENGINES"] = "off"
	if s = resolve(t, f); len(s.LocalURLs) != 0 {
		t.Errorf("AFK_LOCAL_ENGINES=off kept %v", s.LocalURLs)
	}
	f.config(t, "version = 1\n[local]\nengines = \"maybe\"\nurls = [\"http://u:secret@10.0.0.5:11434\"]\n")
	_, err := Resolve(f.env())
	if err == nil || !strings.Contains(err.Error(), "local.engines") || !strings.Contains(err.Error(), "local.urls") || strings.Contains(err.Error(), "secret") {
		t.Errorf("bad [local]: %v", err)
	}
}

func TestLocalSources(t *testing.T) {
	f := newEnv(t)
	if s := resolve(t, f); s.LocalSources.HuggingFace != "" || s.LocalSources.Registry != "" || len(s.LocalSources.Catalogs) != 0 {
		t.Errorf("unset: %+v", s.LocalSources)
	}
	f.config(t, "version = 1\n[local.sources]\nhuggingface = \"off\"\nregistry = \"on\"\nhuggingface_token = \"afk:hf.token\"\n[local.sources.catalogs.mine]\nurl = \"https://example.org/c.json\"\nname = \"Mine\"\nenabled = false\n[local.sources.catalogs.disk]\nfile = \"~/c.json\"\n")
	ls := resolve(t, f).LocalSources
	if ls.HuggingFace != "off" || ls.Registry != "on" || ls.HuggingFaceToken != "afk:hf.token" || len(ls.Catalogs) != 2 ||
		ls.Catalogs["mine"].URL != "https://example.org/c.json" || ls.Catalogs["mine"].Enabled == nil || *ls.Catalogs["mine"].Enabled || ls.Catalogs["disk"].File != "~/c.json" {
		t.Errorf("read: %+v", ls)
	}
	for k, want := range map[string]string{"local.sources.registry": "string", "local.sources.huggingface_token": "string", "local.sources.catalogs.mine.url": "string", "local.sources.catalogs.mine.enabled": "bool"} {
		if got := KeyType(k); got != want {
			t.Errorf("%s: %q, want %q", k, got, want)
		}
	}
	for doc, want := range map[string]string{
		"[local.sources]\nhuggingface = \"maybe\"\n":                                                "local.sources.huggingface",
		"[local.sources]\nregistry = \"auto\"\n":                                                    "local.sources.registry",
		"[local.sources]\nhuggingface_token = \"hf_abcdefghijklmnopqrstuvwxyz0123456789\"\n":        "local.sources.huggingface_token",
		"[local.sources.catalogs.registry]\nurl = \"https://example.org/c.json\"\n":                 "built-in source's id",
		"[local.sources.catalogs.Mine]\nurl = \"https://example.org/c.json\"\n":                     "lower-case letters",
		"[local.sources.catalogs.mine]\nname = \"x\"\n":                                             "needs a url or a file",
		"[local.sources.catalogs.mine]\nurl = \"https://example.org/c.json\"\nfile = \"/c.json\"\n": "not both",
		"[local.sources.catalogs.mine]\nurl = \"http://example.org/c.json\"\n":                      "must be https://",
		"[local.sources.catalogs.mine]\nurl = \"https://u:s3cr3tpw@example.org/c.json\"\n":          "must be https://",
		"[local.sources.catalogs.mine]\nfile = \"c.json\"\n":                                        "absolute path",
	} {
		f.config(t, "version = 1\n"+doc)
		_, err := Resolve(f.env())
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "s3cr3tpw") || strings.Contains(err.Error(), "hf_abc") {
			t.Errorf("%q: %v, want %q", doc, err, want)
		}
	}
}

func TestBenchCustomValidation(t *testing.T) {
	for _, c := range []struct {
		toml string
		ok   bool
	}{
		{"[bench.custom.a]\nurl = \"http://[::1]:8000/b.json\"\n", true},
		{"[bench.custom.a]\nurl = \"http://example.com/b.json\"\n", false},
		{"[bench.custom.a]\nurl = \"https://u:p@example.com/b.json\"\n", false},
		{"[bench.custom.a]\nurl = \"https://example.com/b.json\"\nweight = nan\n", false},
		{"[bench.weights.coding_review]\na = inf\n", false},
	} {
		_, err := Parse("config.toml", []byte("version = 1\n"+c.toml))
		if (err == nil) != c.ok {
			t.Errorf("%q: err %v", c.toml, err)
		}
	}
}

func TestAlertsSettings(t *testing.T) {
	// Defaults.
	f, err := Parse("config.toml", []byte("version = 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := f.Config.Alerts.settings()
	if !reflect.DeepEqual(s, AlertSettings{At: []int{80, 95}, Pace: true, Unused: 25, UnusedWithin: 6 * time.Hour}) {
		t.Errorf("defaults %+v", s)
	}
	f, err = Parse("config.toml", []byte("version = 1\n[alerts]\nat = [95, 50, 95]\npace = false\nunused = 0\nunused_within = \"1d12h\"\ndesktop = true\n"))
	if err != nil {
		t.Fatal(err)
	}
	s = f.Config.Alerts.settings()
	if !reflect.DeepEqual(s, AlertSettings{At: []int{50, 95}, Unused: 0, UnusedWithin: 36 * time.Hour, Desktop: true}) {
		t.Errorf("set %+v", s)
	}
	// An empty list turns the thresholds off; it is not "unset".
	f, err = Parse("config.toml", []byte("version = 1\n[alerts]\nat = []\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s := f.Config.Alerts.settings(); len(s.At) != 0 {
		t.Errorf("at = [] gave %v", s.At)
	}
	for _, bad := range []string{
		"at = [0]", "at = [101]", "at = [10, 20, 30, 40, 50, 60]",
		"unused = -1", "unused = 101",
		`unused_within = "soon"`, `unused_within = "0h"`, `unused_within = "8d"`, `unused_within = "-1h"`,
	} {
		if _, err := Parse("config.toml", []byte("version = 1\n[alerts]\n"+bad+"\n")); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestSpans(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"6h": 6 * time.Hour, "90m": 90 * time.Minute, "1d": 24 * time.Hour, "1d12h": 36 * time.Hour, "2h30m": 150 * time.Minute, " 3h ": 3 * time.Hour,
	} {
		got, err := ParseSpan(in)
		if err != nil || got != want {
			t.Errorf("ParseSpan(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "d", "xd", "-1d", "6", "soon", "1d-2h"} {
		if d, err := ParseSpan(bad); err == nil {
			t.Errorf("ParseSpan(%q) = %v", bad, d)
		}
	}
	for d, want := range map[time.Duration]string{
		6 * time.Hour: "6h", 90 * time.Minute: "90m", 24 * time.Hour: "1d", 36 * time.Hour: "1d12h",
		150 * time.Minute: "2h30m", 45 * time.Minute: "45m", 7 * 24 * time.Hour: "7d",
	} {
		got := FormatSpan(d)
		if got != want {
			t.Errorf("FormatSpan(%v) = %q, want %q", d, got, want)
		}
		if back, err := ParseSpan(got); err != nil || back != d {
			t.Errorf("%q reads back as %v, %v", got, back, err)
		}
	}
}

func TestAlertKeysAreSetLikeAnyOther(t *testing.T) {
	if got := KeyType("alerts.at"); got != "ints" {
		t.Errorf("alerts.at is %q", got)
	}
	for raw, want := range map[string]string{"80, 95": "[80, 95]", "90": "[90]", "": "[]", "off": "[]", "none": "[]"} {
		got, err := EncodeValue("alerts.at", raw)
		if err != nil || got != want {
			t.Errorf("EncodeValue(alerts.at, %q) = %q, %v", raw, got, err)
		}
	}
	if _, err := EncodeValue("alerts.at", "80, lots"); err == nil {
		t.Error("a word was taken as a threshold")
	}
	home := t.TempDir()
	paths := PathsFor(home, nil)
	for _, kv := range [][2]string{{"alerts.at", "70,90"}, {"alerts.desktop", "true"}, {"alerts.unused_within", "1d"}, {"alerts.unused", "40"}} {
		if _, err := SetKey(paths, kv[0], kv[1], false); err != nil {
			t.Fatalf("%s: %v", kv[0], err)
		}
	}
	if _, err := SetKey(paths, "alerts.at", "150", false); err == nil {
		t.Error("150% was saved")
	}
	s, err := Resolve(Env{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.Alerts, AlertSettings{At: []int{70, 90}, Pace: true, Unused: 40, UnusedWithin: 24 * time.Hour, Desktop: true}) {
		t.Errorf("resolved %+v", s.Alerts)
	}
	f, _ := Load(paths.Config)
	if v, set, err := f.Get("alerts.pace"); err != nil || set || v != true {
		t.Errorf("alerts.pace default: %v %v %v", v, set, err)
	}
}

func TestPlanLimits(t *testing.T) {
	home := t.TempDir()
	paths := PathsFor(home, nil)
	s, err := Resolve(Env{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	if s.PlanLimits != (PlanLimitSettings{Concurrent: 1, PerHour: 30, Reserve: 30}) {
		t.Errorf("defaults %+v", s.PlanLimits)
	}
	for _, kv := range [][2]string{{"limits.plan.concurrent", "2"}, {"limits.plan.per_hour", "0"}, {"limits.plan.reserve", "10"}} {
		if _, err := SetKey(paths, kv[0], kv[1], false); err != nil {
			t.Fatalf("%s: %v", kv[0], err)
		}
	}
	for _, kv := range [][2]string{{"limits.plan.concurrent", "-1"}, {"limits.plan.per_hour", "601"}, {"limits.plan.reserve", "100"}, {"limits.plan.reserve", "lots"}} {
		if _, err := SetKey(paths, kv[0], kv[1], false); err == nil {
			t.Errorf("%s = %s was saved", kv[0], kv[1])
		}
	}
	if s, err = Resolve(Env{Home: home}); err != nil || s.PlanLimits != (PlanLimitSettings{Concurrent: 2, PerHour: 0, Reserve: 10}) {
		t.Errorf("set %+v %v", s.PlanLimits, err)
	}
	f, _ := Load(paths.Config)
	if v, set, err := f.Get("limits.plan.concurrent"); err != nil || !set || v != int64(2) {
		t.Errorf("get %v %v %v", v, set, err)
	}
}

func TestAssistValidation(t *testing.T) {
	ok := "version = 1\n[gateway.home]\nurl = \"http://gw.example\"\n[assist]\nfast = \"gateway:home\"\nfast_model = \"qwen3\"\nreasoning = \"plan:claude\"\nallow_metered = true\nmonthly_tokens = 5000\n"
	f, err := Parse("c.toml", []byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if s := f.Assist.settings(); s.Fast != "gateway:home" || !s.AllowMetered || s.MonthlyTokens != 5000 {
		t.Errorf("%+v", s)
	}
	if s := (Assist{}).settings(); s.Fast != "off" || s.Reasoning != "off" {
		t.Errorf("%+v", s)
	}
	for doc, want := range map[string]string{
		"version = 1\n[assist]\nfast = \"plan:claude\"\n":      "reasoning slot",
		"version = 1\n[assist]\nreasoning = \"cloud\"\n":       "not off, local",
		"version = 1\n[assist]\nfast = \"gateway:nope\"\n":     "no [gateway.nope]",
		"version = 1\n[assist]\nmonthly_tokens = -1\n":         "0 or more",
		"version = 1\n[assist]\nreasoning = \"plan:nosuch\"\n": "not a CLI AFK knows",
		"version = 1\n[assist]\nreasoning = \"plan:grok\"\n":   "no answer mode",
		"version = 1\n[assist]\nfast_model = \"a b\"\n":        "without spaces",
	} {
		if _, err := Parse("c.toml", []byte(doc)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", doc, err)
		}
	}
}

// Making a gateway the default takes it from the one that had it; it used
// to fail with "more than one gateway has default = true".
func TestSetGatewayDefaultMovesIt(t *testing.T) {
	f := newEnv(t)
	f.config(t, "version = 1\n\n[gateway.a]\nurl = \"https://a.example\"\ndefault = true\n\n[gateway.b]\nurl = \"https://b.example\"\n")
	p := f.paths()
	if _, err := SetKey(p, "gateway.b.default", "true", false); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p.Config)
	if err != nil {
		t.Fatal(err)
	}
	if got.Gateway["a"].Default || !got.Gateway["b"].Default {
		t.Errorf("defaults after the move: a %v, b %v\n%s", got.Gateway["a"].Default, got.Gateway["b"].Default, got.Raw)
	}
}
