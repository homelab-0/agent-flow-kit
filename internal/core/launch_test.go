package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/launch"
	"github.com/homelab-0/agent-flow-kit/internal/secrets"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

type planCase struct {
	Name   string          `json:"name"`
	Route  json.RawMessage `json:"route"`
	Mode   string          `json:"mode"`
	Yolo   bool            `json:"yolo"`
	Pass   []string        `json:"pass"`
	Prompt string          `json:"prompt"`
	Want   struct {
		OK       bool              `json:"ok"`
		Error    string            `json:"error"`
		Argv     []string          `json:"argv"`
		EnvSet   map[string]string `json:"env_set"`
		EnvFrom  map[string]string `json:"env_from"`
		EnvUnset []string          `json:"env_unset"`
		Answer   json.RawMessage   `json:"answer"`
	} `json:"want"`
}

func testCore(t *testing.T) (*Core, string) {
	t.Helper()
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"claude", "codex", "opencode", "grok", "agy", "pi"} {
		if err := os.WriteFile(filepath.Join(bin, h), []byte("#!/bin/sh\necho 1.0.0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{"AFK_GATEWAY_KEY": "k", "AFK_LITELLM_BASE_URL": "http://gw:4000"}
	return &Core{
		Home: home, Getenv: func(k string) string { return env[k] }, Cwd: home,
		Harness: harness.Env{Home: home, Path: bin, BinDir: bin, OS: runtime.GOOS, Getenv: func(string) string { return "" }},
		Environ: func() []string { return []string{"PATH=/usr/bin", "CLAUDE_CODE_SOMETHING=x"} },
	}, bin
}

// trustRepo makes c's working directory a git repository that config.toml
// trusts, so yolo plans may be built there.
func trustRepo(t *testing.T, c *Core) {
	t.Helper()
	repo := filepath.Join(c.Home, "repos", "app")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.PathsFor(c.Home, c.Getenv).Config
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("version = 1\n\n[trust]\nrepos = ["+strconv.Quote(repo)+"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.Cwd = repo
}

// TestLaunchPlansMatchBash compares every plan with what the bash engine's
// agent --launch-plan printed for the same route (testdata/plans.json, a
// frozen fixture: the bash engine was removed after the legacy-bash-final
// tag).
func TestLaunchPlansMatchBash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	b, err := os.ReadFile("testdata/plans.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []planCase
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	c, bin := testCore(t)
	trustRepo(t, c)
	freeOpenCode(t, c)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			var r engine.Route
			if err := json.Unmarshal(tc.Route, &r); err != nil {
				t.Fatal(err)
			}
			perm := "ask"
			if tc.Yolo {
				perm = "yolo"
			}
			p, err := c.LaunchPlan(context.Background(), r, tc.Mode, perm, tc.Pass, tc.Prompt)
			if tc.Name == "opencode-pass-model" {
				// The legacy plan let a second -m override a verified free choice.
				if err == nil || !strings.Contains(err.Error(), "override the destination") {
					t.Fatalf("allowed model substitution: %v", err)
				}
				return
			}
			if !tc.Want.OK {
				var pe *engine.PlanError
				if !errors.As(err, &pe) || pe.Reason != tc.Want.Error {
					t.Fatalf("got %v, want refusal %q", err, tc.Want.Error)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cx := ""
			var ans struct {
				File string `json:"file"`
			}
			_ = json.Unmarshal(p.Answer, &ans)
			if ans.File != "" {
				cx = ans.File
				defer os.Remove(cx)
			}
			norm := func(s string) string {
				s = strings.ReplaceAll(s, bin+"/", "$BIN/")
				if cx != "" {
					s = strings.ReplaceAll(s, cx, "$CXOUT")
				}
				return strings.ReplaceAll(s, c.Home, "$HOME")
			}
			var argv []string
			for _, a := range p.Argv {
				argv = append(argv, norm(a))
			}
			// The bash engine passed nothing for ask. AFK now pins ask
			// with the CLI's own flag, so a setting in the CLI can't
			// loosen it: check those flags are there, then compare the
			// rest with bash.
			if !tc.Yolo {
				var r engine.Route
				_ = json.Unmarshal(tc.Route, &r)
				if m, ok := harness.ManifestFor(r.Harness); ok {
					ask, _, _, _ := m.ModeFlags("ask", tc.Mode == "print")
					if !hasRun(tc.Want.Argv, ask) {
						argv = dropRun(t, argv, ask)
					}
				}
			}
			if !reflect.DeepEqual(argv, tc.Want.Argv) {
				t.Errorf("argv\n got  %q\n want %q", argv, tc.Want.Argv)
			}
			set := map[string]string{}
			for k, v := range p.EnvSet {
				set[k] = norm(v)
			}
			// The bash engine never turned compaction off; AFK does on
			// every launch (TestNoCompactEnv).
			if m, ok := harness.ManifestFor(r.Harness); ok {
				for k := range m.Context.NoCompactEnv {
					delete(set, k)
				}
			}
			if !reflect.DeepEqual(set, tc.Want.EnvSet) || !reflect.DeepEqual(p.EnvFrom, tc.Want.EnvFrom) {
				t.Errorf("env\n got  %v %v\n want %v %v", set, p.EnvFrom, tc.Want.EnvSet, tc.Want.EnvFrom)
			}
			// AFK's own key is removed from every launch; the bash engine
			// left it (TestOwnSecretsStayOutOfTheCLI).
			var unset []string
			for _, n := range p.EnvUnset {
				if n != "AFK_GATEWAY_KEY" {
					unset = append(unset, n)
				}
			}
			sort.Strings(unset)
			want := tc.Want.EnvUnset
			if strings.HasSuffix(r.LaunchClass, "-gateway") {
				// The engine also unsets the Claude variables of this
				// environment; the bash run had none.
				want = append(append([]string(nil), want...), "CLAUDE_CODE_SOMETHING")
				sort.Strings(want)
			}
			if !(len(unset) == 0 && len(want) == 0) && !reflect.DeepEqual(unset, want) {
				t.Errorf("env_unset\n got  %v\n want %v", unset, want)
			}
			gotAns := norm(string(p.Answer))
			var g, w any
			_ = json.Unmarshal([]byte(gotAns), &g)
			_ = json.Unmarshal(tc.Want.Answer, &w)
			if !reflect.DeepEqual(g, w) {
				t.Errorf("answer %s, want %s", gotAns, tc.Want.Answer)
			}
		})
	}
}

func TestGatewayPlanNeedsAKeyFromAPlainVariable(t *testing.T) {
	c, _ := testCore(t)
	r := engine.Route{Harness: "claude", Model: "q", EntitlementPool: "litellm-local", CostClass: "free", LaunchClass: "claude-gateway", GatewayURL: "http://gw"}
	for env, want := range map[string]string{
		"ANTHROPIC_API_KEY": "AFK_GATEWAY_KEY_ENV must name a plain variable",
		"MY_KEY":            "the gateway needs its key in $MY_KEY",
	} {
		c.Getenv = func(k string) string {
			switch k {
			case "AFK_GATEWAY_KEY_ENV":
				return env
			case "AFK_LITELLM_BASE_URL":
				return "http://gw"
			}
			return ""
		}
		_, err := c.LaunchPlan(context.Background(), r, "interactive", "", nil, "")
		var pe *engine.PlanError
		if !errors.As(err, &pe) || !strings.HasPrefix(pe.Reason, want) {
			t.Errorf("%s: %v", env, err)
		}
	}
}

// A gateway's key goes only to that gateway's own url.
func TestGatewayKeyIsBoundToItsGateway(t *testing.T) {
	c, _ := testCore(t)
	env := map[string]string{"WORK_KEY": "w", "HOME_KEY": "h", "AFK_GATEWAY_KEY": "legacy"}
	c.Getenv = func(k string) string { return env[k] }
	cfg := filepath.Join(c.Home, ".config", "afk", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("version = 1\n[gateway.work]\nurl = \"https://work.example/\"\nkey = \"env:WORK_KEY\"\ndefault = true\n[gateway.home]\nurl = \"http://home.local:4000\"\nkey = \"env:HOME_KEY\"\n")
	route := func(u string) engine.Route {
		return engine.Route{Harness: "claude", Model: "q", EntitlementPool: "litellm-local", CostClass: "free", LaunchClass: "claude-gateway", GatewayURL: u}
	}
	plan := func(u string) (*engine.LaunchPlan, error) {
		return c.LaunchPlan(context.Background(), route(u), "interactive", "", nil, "")
	}
	for u, want := range map[string]string{"https://work.example": "WORK_KEY", "http://home.local:4000/": "HOME_KEY"} {
		p, err := plan(u)
		if err != nil || p.EnvFrom["ANTHROPIC_AUTH_TOKEN"] != want || p.EnvSet["ANTHROPIC_BASE_URL"] != u {
			t.Fatalf("%s: %+v %v", u, p, err)
		}
	}
	// A route to a url no config.toml gateway declares (made before the
	// config changed) is refused, naming both, instead of getting a key.
	// The refusal lists your gateways without what an address may carry
	// as a credential.
	write("version = 1\n[gateway.work]\nurl = \"https://work.example/?api_key=sk-1#frag\"\nkey = \"env:WORK_KEY\"\ndefault = true\n")
	if _, err := plan("http://other.example"); err == nil || strings.Contains(err.Error(), "sk-1") || strings.Contains(err.Error(), "frag") || !strings.Contains(err.Error(), "work = https://work.example/") {
		t.Fatalf("refusal: %v", err)
	}
	write("version = 1\n[gateway.work]\nurl = \"https://work.example/\"\nkey = \"env:WORK_KEY\"\ndefault = true\n[gateway.home]\nurl = \"http://home.local:4000\"\nkey = \"env:HOME_KEY\"\n")
	_, err := plan("http://u:pw@stale.example")
	var pe *engine.PlanError
	if !errors.As(err, &pe) || !strings.Contains(pe.Reason, "http://stale.example") || !strings.Contains(pe.Reason, "work = https://work.example/") || strings.Contains(pe.Reason, "pw") {
		t.Fatalf("stale route: %v", err)
	}
	// The address from AFK_LITELLM_BASE_URL keeps AFK_GATEWAY_KEY.
	env["AFK_LITELLM_BASE_URL"] = "http://env.local"
	if p, err := plan("http://env.local"); err != nil || p.EnvFrom["ANTHROPIC_AUTH_TOKEN"] != "AFK_GATEWAY_KEY" {
		t.Fatalf("env gateway: %+v %v", p, err)
	}
	// AFK_GATEWAY_KEY_ENV is the explicit override.
	env["AFK_GATEWAY_KEY_ENV"] = "HOME_KEY"
	if p, err := plan("https://work.example"); err != nil || p.EnvFrom["ANTHROPIC_AUTH_TOKEN"] != "HOME_KEY" {
		t.Fatalf("override: %+v %v", p, err)
	}
	// The override chooses the variable, never the address: a url you
	// didn't configure gets no key from it either.
	if _, err := plan("https://evil.example"); !errors.As(err, &pe) || !strings.Contains(pe.Reason, "not one you configured") {
		t.Fatalf("override to an unknown url: %v", err)
	}
	delete(env, "AFK_GATEWAY_KEY_ENV")
	// With no gateway in config.toml, only the AFK_LITELLM_BASE_URL
	// address gets AFK_GATEWAY_KEY.
	write("version = 1\n")
	if _, err := plan("https://evil.example"); !errors.As(err, &pe) || !strings.Contains(pe.Reason, "not one you configured") {
		t.Fatalf("unknown url without gateways: %v", err)
	}
	if p, err := plan("http://env.local/"); err != nil || p.EnvFrom["ANTHROPIC_AUTH_TOKEN"] != "AFK_GATEWAY_KEY" {
		t.Fatalf("env gateway without gateways: %+v %v", p, err)
	}
	delete(env, "AFK_LITELLM_BASE_URL")
	if _, err := plan("https://evil.example"); !errors.As(err, &pe) || !strings.Contains(pe.Reason, "none is configured") {
		t.Fatalf("nothing configured: %v", err)
	}
	env["AFK_LITELLM_BASE_URL"] = "http://env.local"
	// A config.toml that doesn't validate refuses the launch, rather than
	// falling back to AFK_GATEWAY_KEY.
	write("version = 1\n[route]\nprefer = \"fastest\"\n")
	if _, err := plan("http://env.local"); err == nil || !strings.Contains(err.Error(), "route.prefer") {
		t.Fatalf("invalid config: %v", err)
	}
}

// dropRun removes the flags run from argv, failing when they aren't there
// in order.
func dropRun(t *testing.T, argv, run []string) []string {
	t.Helper()
	if len(run) == 0 {
		return argv
	}
	for i := 0; i+len(run) <= len(argv); i++ {
		if reflect.DeepEqual(argv[i:i+len(run)], run) {
			return append(append([]string{}, argv[:i]...), argv[i+len(run):]...)
		}
	}
	t.Errorf("argv %q lacks %q", argv, run)
	return argv
}

func hasRun(argv, run []string) bool {
	for i := 0; len(run) > 0 && i+len(run) <= len(argv); i++ {
		if reflect.DeepEqual(argv[i:i+len(run)], run) {
			return true
		}
	}
	return false
}

// Every yolo plan checks trust again, against the settings now.
func TestYoloPlanChecksTrust(t *testing.T) {
	c, _ := testCore(t)
	trustRepo(t, c)
	r := engine.Route{Harness: "claude", Model: "opus", LaunchClass: "claude", CostClass: "subscription", EntitlementPool: "anthropic-max"}
	if _, err := c.LaunchPlan(context.Background(), r, "interactive", "yolo", nil, "x"); err != nil {
		t.Fatalf("trusted: %v", err)
	}
	cfg := config.PathsFor(c.Home, c.Getenv).Config
	if err := os.WriteFile(cfg, []byte("version = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := c.LaunchPlan(context.Background(), r, "interactive", "yolo", nil, "x")
	var ue *UsageError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), "afk trust add") {
		t.Fatalf("untrusted: %v", err)
	}
}

// A skip-permissions flag given through --pass is yolo: trust is checked
// and the plan says so.
func TestPassedBypassIsYolo(t *testing.T) {
	c, _ := testCore(t)
	r := engine.Route{Harness: "claude", Model: "opus", LaunchClass: "claude", CostClass: "subscription", EntitlementPool: "anthropic-max"}
	_, err := c.LaunchPlan(context.Background(), r, "interactive", "ask", []string{"--dangerously-skip-permissions"}, "x")
	var ue *UsageError
	if !errors.As(err, &ue) {
		t.Fatalf("untrusted: %v", err)
	}
	trustRepo(t, c)
	p, err := c.LaunchPlan(context.Background(), r, "interactive", "ask", []string{"--dangerously-skip-permissions"}, "x")
	if err != nil || p.Mode != "yolo" || !strings.Contains(p.ModeNote, "--pass") {
		t.Fatalf("trusted: %+v %v", p, err)
	}
}

// Codex's --yolo alias in --pass is yolo too, and yolo refuses --cd.
func TestCodexPassAliasAndDir(t *testing.T) {
	c, _ := testCore(t)
	r := engine.Route{Harness: "codex", Model: "gpt", LaunchClass: "codex", CostClass: "subscription", EntitlementPool: "openai-plus"}
	_, err := c.LaunchPlan(context.Background(), r, "interactive", "ask", []string{"--yolo"}, "x")
	var ue *UsageError
	if !errors.As(err, &ue) {
		t.Fatalf("--yolo alias untrusted: %v", err)
	}
	trustRepo(t, c)
	if _, err := c.LaunchPlan(context.Background(), r, "interactive", "yolo", []string{"--cd", "/elsewhere"}, "x"); !errors.As(err, &ue) || !strings.Contains(err.Error(), "--cd") {
		t.Fatalf("--cd in yolo: %v", err)
	}
	if _, err := c.LaunchPlan(context.Background(), r, "interactive", "ask", []string{"--cd", "/elsewhere"}, "x"); err != nil {
		t.Fatalf("--cd without yolo: %v", err)
	}
}

// A one-shot run outside a trusted repository keeps the CLI to your own
// settings where it can, and says so; in a trusted one nothing changes.
func TestUntrustedDirectoryKeepsProjectConfigOut(t *testing.T) {
	c, _ := testCore(t)
	claude := engine.Route{Harness: "claude", Model: "opus", LaunchClass: "claude", CostClass: "subscription", EntitlementPool: "anthropic-max"}
	user := []string{"--setting-sources", "user"}

	p, err := c.LaunchPlan(context.Background(), claude, "print", "ask", nil, "x")
	if err != nil || !hasRun(p.Argv, user) || !strings.Contains(p.ConfigNote, "your own settings only") {
		t.Fatalf("untrusted print: %+v %v", p, err)
	}
	// The flags sit before the prompt, which follows "--".
	if n := len(p.Argv); p.Argv[n-2] != "--" || p.Argv[n-1] != "x" {
		t.Fatalf("prompt moved: %q", p.Argv)
	}
	// With a terminal the CLI asks for itself.
	p, err = c.LaunchPlan(context.Background(), claude, "interactive", "ask", nil, "x")
	if err != nil || hasRun(p.Argv, user) || p.ConfigNote != "" {
		t.Fatalf("interactive: %+v %v", p, err)
	}
	// Without one it doesn't.
	c.NoTerminal = true
	p, err = c.LaunchPlan(context.Background(), claude, "interactive", "ask", nil, "x")
	if err != nil || !hasRun(p.Argv, user) || p.ConfigNote == "" {
		t.Fatalf("no terminal: %+v %v", p, err)
	}
	c.NoTerminal = false

	// A CLI with no such flag gets the note alone; one that checks trust
	// itself gets nothing.
	freeOpenCode(t, c)
	oc := engine.Route{Harness: "opencode", Model: "opencode/big-pickle", LaunchClass: "opencode", CostClass: "free", EntitlementPool: "opencode-free"}
	p, err = c.LaunchPlan(context.Background(), oc, "print", "ask", nil, "x")
	if err != nil || !strings.Contains(p.ConfigNote, "afk can't keep opencode") {
		t.Fatalf("opencode: %+v %v", p, err)
	}
	cx := engine.Route{Harness: "codex", Model: "gpt", LaunchClass: "codex", CostClass: "subscription", EntitlementPool: "openai-plus"}
	p, err = c.LaunchPlan(context.Background(), cx, "print", "ask", nil, "x")
	if err != nil || p.ConfigNote != "" {
		t.Fatalf("codex: %+v %v", p, err)
	}

	trustRepo(t, c)
	p, err = c.LaunchPlan(context.Background(), claude, "print", "ask", nil, "x")
	if err != nil || hasRun(p.Argv, user) || p.ConfigNote != "" {
		t.Fatalf("trusted: %+v %v", p, err)
	}

	// Settings that can't be read are not trust.
	cfg := filepath.Join(c.Home, ".config", "afk", "config.toml")
	if err := os.WriteFile(cfg, []byte("version = 1\n[route\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if flags, note := c.projectConfig(harness.Manifest{Name: "claude", Modes: harness.Modes{UserConfig: user}}); !reflect.DeepEqual(flags, user) || !strings.Contains(note, "couldn't read your settings") {
		t.Fatalf("unreadable settings: %v %q", flags, note)
	}
}

// A flag in --pass that changes the CLI's permission mode would run after
// AFK's own and win, so only a yolo run takes one.
func TestPassCannotChangeTheMode(t *testing.T) {
	c, _ := testCore(t)
	claude := engine.Route{Harness: "claude", Model: "opus", LaunchClass: "claude", CostClass: "subscription", EntitlementPool: "anthropic-max"}
	codex := engine.Route{Harness: "codex", Model: "gpt", LaunchClass: "codex", CostClass: "subscription", EntitlementPool: "openai-plus"}
	var ue *UsageError
	for _, tc := range []struct {
		r    engine.Route
		mode string
		perm string
		pass []string
	}{
		{claude, "interactive", "ask", []string{"--permission-mode", "bypassPermissions"}},
		{claude, "interactive", "read-only", []string{"--permission-mode=bypassPermissions"}},
		{claude, "print", "ask", []string{"--settings", `{"permissions":{"defaultMode":"bypassPermissions"}}`}},
		{claude, "interactive", "auto", []string{"--allowedTools", "Bash"}},
		{codex, "interactive", "ask", []string{"--sandbox", "danger-full-access"}},
		{codex, "interactive", "ask", []string{"-c", `sandbox_mode="danger-full-access"`, "-c", `approval_policy="never"`}},
		{codex, "print", "auto", []string{"--full-auto"}},
	} {
		_, err := c.LaunchPlan(context.Background(), tc.r, tc.mode, tc.perm, tc.pass, "x")
		if !errors.As(err, &ue) || !strings.Contains(err.Error(), "--pass can't take") {
			t.Errorf("%s %s %v: %v", tc.r.Harness, tc.perm, tc.pass, err)
		}
	}
	// Flags that leave the mode alone still pass.
	p, err := c.LaunchPlan(context.Background(), codex, "interactive", "ask", []string{"-c", "model_provider=oss"}, "x")
	if err != nil || !hasRun(p.Argv, []string{"-c", "model_provider=oss"}) {
		t.Fatalf("harmless -c: %+v %v", p, err)
	}
	// In a trusted repository a yolo run takes the CLI's own.
	trustRepo(t, c)
	if _, err := c.LaunchPlan(context.Background(), claude, "interactive", "yolo", []string{"--permission-mode", "plan"}, "x"); err != nil {
		t.Fatalf("yolo: %v", err)
	}
}

// A gateway key kept in a file, 1Password, the keychain or a command
// launches too: the plan names only where it is (env_ref), the Anthropic
// token is not unset, and launch.ResolveRefs reads it at spawn. The
// gateway's model list is asked with the same key.
func TestGatewayKeyFromAReference(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes")
	}
	c, _ := testCore(t)
	c.Getenv = func(string) string { return "" }
	keyFile := filepath.Join(c.Home, "gw-key")
	if err := os.WriteFile(keyFile, []byte("sk-gw-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(c.Home, ".config", "afk", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("version = 1\n[gateway.litellm]\nurl = \"https://litellm.example\"\nkey = \"file:"+keyFile+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := engine.Route{Harness: "claude", Model: "q", EntitlementPool: "litellm-local", CostClass: "free", LaunchClass: "claude-gateway", GatewayURL: "https://litellm.example"}
	p, err := c.LaunchPlan(context.Background(), r, "interactive", "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.EnvRef["ANTHROPIC_AUTH_TOKEN"] != "file:"+keyFile || len(p.EnvFrom) != 0 || !slices.Contains(p.EnvUnset, "ANTHROPIC_AUTH_TOKEN") {
		t.Fatalf("plan: ref %v from %v unset %v", p.EnvRef, p.EnvFrom, p.EnvUnset)
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), "sk-gw-file") {
		t.Fatal("the key is in the plan")
	}
	env, err := launch.BuildEnv([]string{"PATH=/bin", "ANTHROPIC_AUTH_TOKEN=the-shells-own"}, p.EnvSet, p.EnvFrom, p.EnvUnset)
	if err == nil {
		env, err = launch.ResolveRefs(context.Background(), env, p.EnvRef, c.Home)
	}
	if err != nil || !slices.Contains(env, "ANTHROPIC_AUTH_TOKEN=sk-gw-file") || slices.Contains(env, "ANTHROPIC_AUTH_TOKEN=the-shells-own") {
		t.Fatalf("env %v %v", env, err)
	}
	s, err := c.LoadSettings("")
	if err != nil {
		t.Fatal(err)
	}
	probeKey, _ := c.probeGatewayKey(s)
	if k, err := probeKey(context.Background()); err != nil || k != "sk-gw-file" {
		t.Fatalf("probe key: %v", err)
	}
	// A key file others can read is refused at spawn, naming the file.
	if err := os.Chmod(keyFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := launch.ResolveRefs(context.Background(), env, p.EnvRef, c.Home); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("readable key file: %v", err)
	}
}

// A key in AFK's own store reaches the run and the gateway probe the same
// way, and the plan holds only its reference.
func TestGatewayKeyFromAFKStore(t *testing.T) {
	mem := &secrets.Memory{}
	t.Cleanup(secrets.UseForTest(mem))
	if err := mem.Set(context.Background(), "gateway.litellm", "sk-gw-stored"); err != nil {
		t.Fatal(err)
	}
	c, _ := testCore(t)
	c.Getenv = func(string) string { return "" }
	cfg := filepath.Join(c.Home, ".config", "afk", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("version = 1\n[gateway.litellm]\nurl = \"https://litellm.example\"\nkey = \"afk:gateway.litellm\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := engine.Route{Harness: "claude", Model: "q", EntitlementPool: "litellm-local", CostClass: "free", LaunchClass: "claude-gateway", GatewayURL: "https://litellm.example"}
	p, err := c.LaunchPlan(context.Background(), r, "interactive", "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.EnvRef["ANTHROPIC_AUTH_TOKEN"] != "afk:gateway.litellm" {
		t.Fatalf("plan refs %v", p.EnvRef)
	}
	if b, _ := json.Marshal(p); strings.Contains(string(b), "sk-gw-stored") {
		t.Fatal("the key is in the plan")
	}
	env, err := launch.BuildEnv([]string{"PATH=/bin"}, p.EnvSet, p.EnvFrom, p.EnvUnset)
	if err == nil {
		env, err = launch.ResolveRefs(context.Background(), env, p.EnvRef, c.Home)
	}
	if err != nil || !slices.Contains(env, "ANTHROPIC_AUTH_TOKEN=sk-gw-stored") {
		t.Fatalf("env %v %v", env, err)
	}
	s, err := c.LoadSettings("")
	if err != nil {
		t.Fatal(err)
	}
	probeKey, _ := c.probeGatewayKey(s)
	if k, err := probeKey(context.Background()); err != nil || k != "sk-gw-stored" {
		t.Fatalf("probe key: %q %v", k, err)
	}
}

// An MCP server whose token is in AFK's store gets it in the environment
// of the CLI AFK starts, under its own variable, and nowhere else.
func TestMCPTokenFromAFKStore(t *testing.T) {
	mem := &secrets.Memory{}
	t.Cleanup(secrets.UseForTest(mem))
	if err := mem.Set(context.Background(), "mcp.gh", "ghp-stored"); err != nil {
		t.Fatal(err)
	}
	c, _ := testCore(t)
	c.Getenv = func(string) string { return "" }
	dir := filepath.Join(c.Home, ".config", "afk")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	toml := "[[server]]\nname = \"gh\"\nurl = \"https://mcp.example/gh\"\nbearer = \"afk:mcp.gh\"\nharnesses = [\"claude\"]\n"
	toml += `
[[server]]
name="remote"
url="https://mcp.example/remote"
bearer="env:REMOTE_TOKEN"
[[server]]
name="tools"
command=["tool"]
env=["TOOL_SECRET","PATH","ANTHROPIC_AUTH_TOKEN"]
`
	if err := os.WriteFile(filepath.Join(dir, "mcp.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	r := engine.Route{Harness: "claude", Model: "sonnet", EntitlementPool: "claude-sub", CostClass: "subscription"}
	// Not synced into claude's config yet: no token.
	if got := c.mcpTokenRefs("claude"); len(got) != 0 {
		t.Fatalf("unsynced refs %v", got)
	}
	state := filepath.Join(statedir.Dir(c.Home, c.getenv), "mcp.json")
	if err := os.MkdirAll(filepath.Dir(state), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state, []byte(`{"managed":{"claude/gh":{"hash":"x"},"claude/remote":{"hash":"x"},"claude/tools":{"hash":"x"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := c.LaunchPlan(context.Background(), r, "interactive", "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.EnvRef["AFK_MCP_GH_TOKEN"] != "afk:mcp.gh" || !slices.Contains(p.EnvUnset, "AFK_MCP_GH_TOKEN") {
		t.Fatalf("plan refs %v", p.EnvRef)
	}
	if b, _ := json.Marshal(p); strings.Contains(string(b), "ghp-stored") {
		t.Fatal("the token is in the plan")
	}
	env, err := launch.ResolveRefs(context.Background(), []string{"PATH=/bin"}, p.EnvRef, c.Home)
	if err != nil || !slices.Contains(env, "AFK_MCP_GH_TOKEN=ghp-stored") {
		t.Fatalf("env %v %v", env, err)
	}
	// Answer-only runs must neither fetch nor inherit the synced token.
	answer, err := c.LaunchPlan(t.Context(), r, "print", "answer", nil, "hello")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := answer.EnvRef["AFK_MCP_GH_TOKEN"]; ok || !slices.Contains(answer.EnvUnset, "AFK_MCP_GH_TOKEN") {
		t.Fatal("MCP credential available in answer mode")
	}
	for _, name := range []string{"REMOTE_TOKEN", "TOOL_SECRET"} {
		if !slices.Contains(answer.EnvUnset, name) || slices.Contains(p.EnvUnset, name) {
			t.Error("wrong MCP environment handling for", name)
		}
	}
	for _, name := range []string{"PATH", "ANTHROPIC_AUTH_TOKEN"} {
		if slices.Contains(answer.EnvUnset, name) {
			t.Error("removed CLI input", name)
		}
	}
	// A CLI the server isn't for gets nothing.
	if got := c.mcpTokenRefs("codex"); len(got) != 0 {
		t.Errorf("codex refs %v", got)
	}
}

func TestChatModePreview(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, bin := testCore(t)
	current := c.ChatMode(t.Context(), "codex", "ask", nil)
	if current.Mode != "ask" || !strings.Contains(current.Note, "reviewer") || !strings.Contains(current.Note, "read-only") {
		t.Fatal(current)
	}
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\necho 'codex-cli 0.171.0'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	old := c.ChatMode(t.Context(), "codex", "ask", nil)
	if old.Mode != "read-only" || strings.Contains(old.Note, "reviewer") {
		t.Fatal(old)
	}
	if unknown := c.ChatMode(t.Context(), "unknown", "ask", nil); unknown.Mode != "" {
		t.Fatal(unknown)
	}
	if unsupported := c.ChatMode(t.Context(), "claude", "bad-mode", nil); unsupported.Mode != "" {
		t.Fatal(unsupported)
	}
	if unsafe := c.ChatMode(t.Context(), "claude", "ask", []string{"--dangerously-skip-permissions"}); unsafe.Mode != "" || !strings.Contains(unsafe.Note, "yolo") {
		t.Fatal(unsafe)
	}
}
