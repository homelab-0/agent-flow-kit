package harness

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestEveryManifestLoads(t *testing.T) {
	for _, n := range order {
		m, ok := ManifestFor(n)
		if !ok || m.Name != n || m.Display == "" || len(m.Bins) == 0 {
			t.Errorf("%s: %+v", n, m)
		}
	}
	if len(All()) != len(order) {
		t.Errorf("registry has %d, manifests %d", len(All()), len(order))
	}
}

// The flags for each mode, per CLI, as checked against each CLI's --help.
func TestModeFlags(t *testing.T) {
	type want struct {
		flags      []string
		mode, note string
	}
	cases := map[string]map[string]want{
		"claude": {
			"read-only": {[]string{"--permission-mode", "plan"}, "read-only", ""},
			"ask":       {[]string{"--permission-mode", "manual"}, "ask", ""},
			"edits":     {[]string{"--permission-mode", "acceptEdits"}, "edits", ""},
			"auto":      {[]string{"--permission-mode", "auto"}, "auto", ""},
			"yolo":      {[]string{"--dangerously-skip-permissions"}, "yolo", ""},
		},
		"codex": {
			"read-only": {[]string{"--sandbox", "read-only", "--ask-for-approval", "never"}, "read-only", ""},
			"ask":       {[]string{"--sandbox", "read-only", "--ask-for-approval", "on-request"}, "ask", ""},
			"edits":     {[]string{"--sandbox", "read-only", "--ask-for-approval", "on-request"}, "ask", "codex: can't run in edits, running in ask"},
			"auto":      {append([]string{"--sandbox", "workspace-write"}, codexReviewed...), "auto", ""},
			"yolo":      {[]string{"--dangerously-bypass-approvals-and-sandbox"}, "yolo", ""},
		},
		"grok": {
			"ask":   {[]string{"--permission-mode", "default"}, "ask", ""},
			"edits": {[]string{"--permission-mode", "acceptEdits"}, "edits", ""},
			"yolo":  {[]string{"--always-approve"}, "yolo", ""},
		},
		"agy": {
			"read-only": {[]string{"--mode", "plan"}, "read-only", ""},
			"auto":      {[]string{"--mode", "auto"}, "auto", ""},
		},
		"opencode": {
			"auto": {[]string{}, "ask", "opencode: can't run in auto, running in ask"},
			"yolo": {[]string{}, "ask", "opencode: can't run in yolo, running in ask"},
		},
		"pi": {
			"ask":  {[]string{"--tools", "read,grep,find,ls"}, "read-only", "pi: can't run in ask, running in read-only"},
			"auto": {[]string{"--tools", "read,grep,find,ls,edit,write"}, "edits", "pi: can't run in auto, running in edits"},
			"yolo": {[]string{}, "yolo", ""},
		},
	}
	for h, modes := range cases {
		m, _ := ManifestFor(h)
		for mode, w := range modes {
			flags, ran, note, ok := m.ModeFlags(mode, false)
			if !ok || !reflect.DeepEqual(flags, w.flags) || ran != w.mode || note != w.note {
				t.Errorf("%s %s: %q %s %q %v, want %q %s %q", h, mode, flags, ran, note, ok, w.flags, w.mode, w.note)
			}
		}
	}
	// One-shot tables.
	codex, _ := ManifestFor("codex")
	if f, ran, _, _ := codex.ModeFlags("auto", true); !reflect.DeepEqual(f, append([]string{"--sandbox", "workspace-write"}, codexReviewed...)) || ran != "auto" {
		t.Errorf("codex exec auto: %q", f)
	}
	oc, _ := ManifestFor("opencode")
	if f, ran, _, _ := oc.ModeFlags("yolo", true); !reflect.DeepEqual(f, []string{"--auto"}) || ran != "yolo" {
		t.Errorf("opencode run yolo: %q", f)
	}
}

// A CLI never runs looser than asked: with nothing as strict, it can't run.
func TestNeverLooser(t *testing.T) {
	oc, _ := ManifestFor("opencode")
	if _, _, note, ok := oc.ModeFlags("read-only", false); ok || !strings.Contains(note, "can't run in read-only") {
		t.Fatalf("opencode read-only: %q %v", note, ok)
	}
	for _, n := range order {
		m, _ := ManifestFor(n)
		for _, mode := range PermissionModes {
			if _, ran, _, ok := m.ModeFlags(mode, false); ok && ModeRank(ran) > ModeRank(mode) {
				t.Errorf("%s: %s ran as the looser %s", n, mode, ran)
			}
		}
	}
	m, _ := ManifestFor("claude")
	if _, _, _, ok := m.ModeFlags("reckless", false); ok {
		t.Error("an unknown mode was accepted")
	}
}

func TestOverrides(t *testing.T) {
	defer func() { manifests = loadEmbedded(); rebuild() }()
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("claude.toml", "name = \"claude\"\n[modes]\nverified = \"9.9\"\nauto = [\"--permission-mode\", \"acceptEdits\"]\n")
	write("notes.txt", "ignored")
	write("zed.toml", "name = \"zed\"\n")
	warns, err := LoadOverrides(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "zed") {
		t.Errorf("warnings %v", warns)
	}
	m, _ := ManifestFor("claude")
	if f, _, _, _ := m.ModeFlags("auto", false); !reflect.DeepEqual(f, []string{"--permission-mode", "acceptEdits"}) || m.Modes.Verified != "9.9" {
		t.Fatalf("override not applied: %+v", m.Modes)
	}
	// The rest of the default stays.
	if f, _, _, _ := m.ModeFlags("yolo", false); !reflect.DeepEqual(f, []string{"--dangerously-skip-permissions"}) || m.Display != "Claude Code" {
		t.Fatalf("defaults lost: %+v", m)
	}
	if a, _ := Lookup("claude"); a.Manifest.Modes.Verified != "9.9" {
		t.Fatal("the registry was not rebuilt")
	}
	// Bad files are errors naming the file.
	for name, body := range map[string]string{
		"codex.toml": "name = \"codex\"\nflavour = 1\n",
		"grok.toml":  "name = \"agy\"\n",
		"agy.toml":   "name = \"agy\"\nbins = \"agy\"\n",
	} {
		bad := t.TempDir()
		if err := os.WriteFile(filepath.Join(bad, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOverrides(bad); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := LoadOverrides(filepath.Join(dir, "missing")); err != nil {
		t.Errorf("a missing directory: %v", err)
	}
}

// A [modes.print] override changes only the entries it sets.
func TestPrintOverrideMerges(t *testing.T) {
	defer func() { manifests = loadEmbedded(); rebuild() }()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "codex.toml"), []byte("name = \"codex\"\n[modes.print]\nauto = [\"--sandbox\", \"read-only\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOverrides(dir); err != nil {
		t.Fatal(err)
	}
	m, _ := ManifestFor("codex")
	if f, _, _, _ := m.ModeFlags("auto", true); !reflect.DeepEqual(f, []string{"--sandbox", "read-only"}) {
		t.Errorf("auto: %q", f)
	}
	if f, ran, _, ok := m.ModeFlags("read-only", true); !ok || ran != "read-only" || !reflect.DeepEqual(f, []string{"--sandbox", "read-only"}) {
		t.Errorf("read-only lost: %q %s %v", f, ran, ok)
	}
	if f, _, _, _ := m.ModeFlags("yolo", true); !reflect.DeepEqual(f, []string{"--dangerously-bypass-approvals-and-sandbox"}) {
		t.Errorf("yolo lost: %q", f)
	}
}

func TestYoloIn(t *testing.T) {
	claude, _ := ManifestFor("claude")
	grok, _ := ManifestFor("grok")
	codex, _ := ManifestFor("codex")
	pi, _ := ManifestFor("pi")
	for _, c := range []struct {
		m    Manifest
		pass []string
		want bool
	}{
		{claude, []string{"--dangerously-skip-permissions"}, true},
		{claude, []string{"--verbose"}, false},
		{grok, []string{"--always-approve"}, true},
		{codex, []string{"--dangerously-bypass-approvals-and-sandbox"}, true},
		{codex, []string{"--yolo"}, true},
		{pi, []string{"--tools", "x"}, false},
	} {
		if got := c.m.YoloIn(c.pass); got != c.want {
			t.Errorf("%s %q: %v", c.m.Name, c.pass, got)
		}
	}
}

func TestStripYoloAndDirIn(t *testing.T) {
	codex, _ := ManifestFor("codex")
	if got := codex.StripYolo([]string{"--yolo", "-c", "x=1", "--dangerously-bypass-approvals-and-sandbox"}); !reflect.DeepEqual(got, []string{"-c", "x=1"}) {
		t.Errorf("strip: %q", got)
	}
	for _, pass := range [][]string{{"--cd", "/x"}, {"--cd=/x"}, {"-C", "/x"}, {"-C/x"}} {
		if codex.DirIn(pass) == "" {
			t.Errorf("%q: no directory flag found", pass)
		}
	}
	if d := codex.DirIn([]string{"-c", "x=1"}); d != "" {
		t.Errorf("-c taken for -C: %q", d)
	}
	// codex exec can't ask the user: one-shot ask keeps the read-only
	// sandbox and puts MCP tool calls to Codex's reviewer, so MCP works.
	if f, ran, note, _ := codex.ModeFlags("ask", true); ran != "ask" || !reflect.DeepEqual(f, append([]string{"--sandbox", "read-only"}, codexReviewed...)) || !strings.Contains(note, "reviewer") {
		t.Errorf("codex exec ask: %q %s %q", f, ran, note)
	}
	if f, _, _, _ := codex.ModeFlags("read-only", true); !reflect.DeepEqual(f, []string{"--sandbox", "read-only"}) {
		t.Errorf("codex exec read-only: %q", f)
	}
}

// codexReviewed is the granular approval policy that refuses everything
// outside the sandbox and sends MCP tool calls to Codex's reviewer.
var codexReviewed = []string{"-c", "approval_policy={granular={sandbox_approval=false,rules=false,skill_approval=false,request_permissions=false,mcp_elicitations=true}}", "-c", `approvals_reviewer="auto_review"`}

func TestModeIn(t *testing.T) {
	claude, _ := ManifestFor("claude")
	codex, _ := ManifestFor("codex")
	pi, _ := ManifestFor("pi")
	for _, c := range []struct {
		m    Manifest
		pass []string
		want string
	}{
		{claude, []string{"--permission-mode", "bypassPermissions"}, "--permission-mode"},
		{claude, []string{"--permission-mode=bypassPermissions"}, "--permission-mode"},
		{claude, []string{"--settings", `{"permissions":{"defaultMode":"bypassPermissions"}}`}, "--settings"},
		{claude, []string{"--allowedTools", "Bash"}, "--allowedTools"},
		{claude, []string{"--allow-dangerously-skip-permissions"}, "--allow-dangerously-skip-permissions"},
		{claude, []string{"--setting-sources", "user,project"}, "--setting-sources"},
		{claude, []string{"--verbose", "--append-system-prompt", "be brief"}, ""},
		{codex, []string{"--sandbox", "danger-full-access"}, "--sandbox"},
		{codex, []string{"-s", "danger-full-access"}, "-s"},
		{codex, []string{"-sdanger-full-access"}, "-s"},
		{codex, []string{"--ask-for-approval=never"}, "--ask-for-approval"},
		{codex, []string{"--full-auto"}, "--full-auto"},
		{codex, []string{"--profile", "loose"}, "--profile"},
		{codex, []string{"-c", `sandbox_mode="danger-full-access"`}, "-c sandbox_mode"},
		{codex, []string{"-c", "approval_policy=never"}, "-c approval_policy"},
		{codex, []string{"-c", `approvals_reviewer="user"`}, "-c approvals_reviewer"},
		{codex, []string{"--config=sandbox_workspace_write.network_access=true"}, "--config sandbox_workspace_write.network_access"},
		{codex, []string{"-c", "model_provider=oss", "--search"}, ""},
		{codex, []string{"-c"}, ""},
		{pi, []string{"--tools", "read,bash"}, "--tools"},
	} {
		if got := c.m.ModeIn(c.pass); got != c.want {
			t.Errorf("%s ModeIn(%v) = %q, want %q", c.m.Name, c.pass, got, c.want)
		}
	}
}

// An override's [instructions] table replaces what the built-in says a CLI
// reads, and an empty reads list means "unknown".
func TestInstructionsOverride(t *testing.T) {
	defer func() { manifests = loadEmbedded(); rebuild() }()
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("gemini.toml", "name = \"gemini\"\n[instructions]\nreads = [[\"AGENTS.md\"], [\"GEMINI.md\"]]\npick = \"first\"\nchecked = \"0.40.0\"\n")
	write("codex.toml", "name = \"codex\"\n[instructions]\nreads = []\n")
	if _, err := LoadOverrides(dir); err != nil {
		t.Fatal(err)
	}
	g, _ := ManifestFor("gemini")
	want := [][]string{{"AGENTS.md"}, {"GEMINI.md"}}
	if !reflect.DeepEqual(g.Instructions.Reads, want) || g.Instructions.Pick != "first" || g.Instructions.Checked != "0.40.0" {
		t.Fatalf("override not applied: %+v", g.Instructions)
	}
	// What the override leaves out stays as the built-in has it.
	if g.Instructions.Include != "@{path}" || g.Instructions.Writes != "GEMINI.md" {
		t.Fatalf("defaults lost: %+v", g.Instructions)
	}
	c, _ := ManifestFor("codex")
	if c.Instructions.Known() {
		t.Fatalf("an empty reads list should mean unknown: %+v", c.Instructions)
	}
	// An override that sets something else leaves the table alone.
	cl, _ := ManifestFor("claude")
	if !cl.Instructions.Known() || cl.Instructions.Since["AGENTS.md"] == "" {
		t.Fatalf("claude's table changed: %+v", cl.Instructions)
	}

	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, "pi.toml"), []byte("name = \"pi\"\n[instructions]\nreads = [[\"../AGENTS.md\"]]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOverrides(bad); err == nil || !strings.Contains(err.Error(), "pi.toml") {
		t.Errorf("a path outside the repository: %v", err)
	}
}

// A Codex older than modes.older_before gets the flags it knows: the
// granular policy and approvals_reviewer would stop it from starting.
func TestCodexOlderVersionKeepsOldFlags(t *testing.T) {
	codex, _ := ManifestFor("codex")
	for _, v := range []string{"codex-cli 0.171.3", "0.99.0"} {
		old := codex.ForVersion(v)
		if f, _, _, _ := old.ModeFlags("auto", false); !reflect.DeepEqual(f, []string{"--sandbox", "workspace-write", "--ask-for-approval", "never"}) {
			t.Errorf("%s auto: %q", v, f)
		}
		if f, ran, note, _ := old.ModeFlags("ask", true); ran != "read-only" || !reflect.DeepEqual(f, []string{"--sandbox", "read-only"}) || note == "" {
			t.Errorf("%s exec ask: %q %s %q", v, f, ran, note)
		}
	}
	for _, v := range []string{"codex-cli 0.172.0", "0.180.1", "", "unknown"} {
		if f, _, _, _ := codex.ForVersion(v).ModeFlags("auto", true); !reflect.DeepEqual(f, append([]string{"--sandbox", "workspace-write"}, codexReviewed...)) {
			t.Errorf("%q exec auto: %q", v, f)
		}
	}
	if !VersionLess("0.171.9", "0.172.0") || VersionLess("0.172.0", "0.172.0") || !VersionLess("0.172.0-rc.1", "0.172.0") {
		t.Error("VersionLess")
	}
}

// An override that sets Codex's mode flags keeps them on an older Codex,
// and a built-in note goes with the flags it described.
func TestOverrideOverOlderTablesAndNotes(t *testing.T) {
	codex, _ := ManifestFor("codex")
	ro := []string{"--sandbox", "read-only"}
	over := Manifest{Modes: Modes{Print: &ModeFlags{Ask: &ro, Notes: map[string]string{"yolo": "mine"}}}}
	m := merge(codex, over)
	if f, _, note, _ := m.ForVersion("0.100.0").ModeFlags("ask", true); !reflect.DeepEqual(f, ro) || note != "" {
		t.Errorf("override on an older codex: %q %q", f, note)
	}
	if _, _, note, _ := m.ModeFlags("auto", true); !strings.Contains(note, "reviewer") {
		t.Errorf("built-in auto note lost: %q", note)
	}
	if _, _, note, _ := m.ModeFlags("yolo", true); note != "codex: mine" {
		t.Errorf("override note: %q", note)
	}
}

func TestEditsStepUp(t *testing.T) {
	for _, tc := range []struct {
		name  string
		print bool
		want  string
		ok    bool
	}{
		{"codex", true, "auto", true},
		{"codex", false, "auto", true},
		{"claude", true, "", false},
		{"pi", true, "", false},
		// OpenCode has no auto, and yolo is never a step up.
		{"opencode", true, "", false},
	} {
		m, ok := ManifestFor(tc.name)
		if !ok {
			t.Fatalf("no manifest for %s", tc.name)
		}
		if got, ok := m.EditsStepUp(tc.print); got != tc.want || ok != tc.ok {
			t.Errorf("%s print=%v: %q %v", tc.name, tc.print, got, ok)
		}
	}
}

func TestAnOverrideMayAddOnlyASetting(t *testing.T) {
	defer func() { manifests = loadEmbedded(); rebuild() }()
	dir := t.TempDir()
	body := "name = \"claude\"\n[[files.setting]]\nname = \"theme\"\nkey = \"theme\"\nkind = \"string\"\n"
	if err := os.WriteFile(filepath.Join(dir, "claude.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOverrides(dir); err != nil {
		t.Fatal(err)
	}
	if m, _ := ManifestFor("claude"); m.Files.Settings == "" || len(m.Files.Setting) != 1 || m.Files.Setting[0].Name != "theme" {
		t.Errorf("%+v", m.Files)
	}
}

func TestFilesTakeTheAlternativeThatExists(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	m, _ := ManifestFor("opencode")
	if f := m.FilesIn(env); f.Settings != filepath.Join(home, ".config/opencode/opencode.json") || f.Agents != filepath.Join(home, ".config/opencode/agents") {
		t.Errorf("none there: %+v", f)
	}
	for _, p := range []string{".config/opencode/opencode.jsonc", ".config/opencode/agent"} {
		if err := os.MkdirAll(filepath.Join(home, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if f := m.FilesIn(env); f.Settings != filepath.Join(home, ".config/opencode/opencode.jsonc") || f.Agents != filepath.Join(home, ".config/opencode/agent") {
		t.Errorf("the old names there: %+v", f)
	}
	if err := os.MkdirAll(filepath.Join(home, ".config/opencode/agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if f := m.FilesIn(env); f.Agents != filepath.Join(home, ".config/opencode/agents") || len(f.AgentsAlso) != 1 || f.AgentsAlso[0] != filepath.Join(home, ".config/opencode/agent") {
		t.Errorf("both agent folders: %+v", f)
	}
	// A variable the CLI was given wins over a file in the default place.
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(home, ".codex", "config.toml"), nil, 0o644)
	other := filepath.Join(home, "elsewhere")
	env.Getenv = func(k string) string { return map[string]string{"CODEX_HOME": other}[k] }
	c, _ := ManifestFor("codex")
	if f := c.FilesIn(env); f.Settings != filepath.Join(other, "config.toml") {
		t.Errorf("CODEX_HOME: %q", f.Settings)
	}
}

func TestABuiltInFilesSectionIsChecked(t *testing.T) {
	for n, m := range manifests {
		if err := m.Files.validate(n); err != nil {
			t.Error(err)
		}
	}
	m, err := parseManifest("x.toml", []byte("name = \"x\"\n[files]\nsettings = \"~/x\"\nsettings_format = \"yaml\"\n"), true)
	if err != nil || m.Files.validate("x.toml") == nil {
		t.Errorf("a bad format got through: %v", err)
	}
}

// A session id that could read as an option is never handed to a CLI.
func TestResumeArgvRefusesBadIDs(t *testing.T) {
	m, ok := ManifestFor("claude")
	if !ok {
		t.Fatal("no claude manifest")
	}
	if a := m.ResumeArgv("3f6c1a52-9d0e-4b7a-8c11-5e2f7a9b0c44"); len(a) != 2 || a[0] != "--resume" {
		t.Errorf("a good id: %q", a)
	}
	for _, bad := range []string{"", "--dangerously-skip-permissions", "-x", "../../etc", "a b"} {
		if a := m.ResumeArgv(bad); a != nil {
			t.Errorf("%q gave %q", bad, a)
		}
	}
}

// A claude that AFK starts from inside a Claude Code session doesn't take
// that session for its own; outside one, the environment is left alone.
func TestScrubNestedDropsAParentSession(t *testing.T) {
	m, ok := ManifestFor("claude")
	if !ok {
		t.Fatal("no claude manifest")
	}
	env := []string{"PATH=/bin", "CLAUDECODE=1", "CLAUDE_CODE_SESSION_ID=abc", "CLAUDE_CODE_MESSAGING_TOKEN=t", "CLAUDE_PID=7",
		"CLAUDE_CONFIG_DIR=/x", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_SKIP_BEDROCK_AUTH=1", "ANTHROPIC_BASE_URL=http://gw"}
	got := strings.Join(m.ScrubNested(env), " ")
	if got != "PATH=/bin CLAUDE_CONFIG_DIR=/x CLAUDE_CODE_USE_BEDROCK=1 CLAUDE_CODE_SKIP_BEDROCK_AUTH=1 ANTHROPIC_BASE_URL=http://gw" {
		t.Errorf("inside a session: %s", got)
	}
	plain := []string{"PATH=/bin", "CLAUDE_CODE_SESSION_ID=abc"}
	if got := m.ScrubNested(plain); len(got) != 2 {
		t.Errorf("outside a session: %v", got)
	}
	if cx, _ := ManifestFor("codex"); len(cx.ScrubNested(env)) != len(env) {
		t.Error("codex has no nested section and changed the environment")
	}
}

func TestLeaveParentSessions(t *testing.T) {
	// Whatever the test's own environment holds comes back afterwards.
	for _, kv := range os.Environ() {
		if k, v, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "CLAUDE") {
			t.Setenv(k, v)
		}
	}
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "abc")
	t.Setenv("CLAUDE_CONFIG_DIR", "/x")
	t.Setenv("AFK_UNRELATED", "y")
	LeaveParentSessions()
	if os.Getenv("CLAUDECODE") != "" || os.Getenv("CLAUDE_CODE_SESSION_ID") != "" {
		t.Error("a parent session's variables are still set")
	}
	if os.Getenv("CLAUDE_CONFIG_DIR") != "/x" || os.Getenv("AFK_UNRELATED") != "y" {
		t.Error("dropped a variable it should keep")
	}
}
