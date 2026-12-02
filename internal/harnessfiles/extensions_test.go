package harnessfiles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// extTarget is a CLI's real module, with its home in a temporary folder.
func extTarget(t *testing.T, cli, home string) ExtTarget {
	t.Helper()
	m, ok := harness.ManifestFor(cli)
	if !ok {
		t.Fatalf("no %s module", cli)
	}
	he := harness.Env{Home: home, Getenv: func(string) string { return "" }}
	return ExtTarget{Harness: cli, Display: m.Display, Kinds: m.ExtensionsIn(he)}
}

func list(t *testing.T, e Env, tg ExtTarget, repo string, run Runner) ExtHarness {
	t.Helper()
	r, err := e.Extensions(context.Background(), []ExtTarget{tg}, nil, repo, run)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Harnesses) != 1 {
		t.Fatalf("%+v", r)
	}
	return r.Harnesses[0]
}

func find(t *testing.T, h ExtHarness, kind, name, scope string) Ext {
	t.Helper()
	var hits []Ext
	for _, x := range h.Items {
		if x.Kind == kind && x.Name == name && (scope == "" || x.Scope == scope) {
			hits = append(hits, x)
		}
	}
	if len(hits) != 1 {
		t.Fatalf("%d %s %s in %+v", len(hits), kind, name, h.Items)
	}
	return hits[0]
}

const claudeSettings = `{
  "model": "opus",
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [
        {"type": "command", "command": "~/bin/guard.sh"},
        {"type": "command", "command": "~/bin/log.sh", "timeout": 5}
      ]}
    ],
    "Stop": [{"hooks": [{"type": "command", "command": "notify-send done"}]}]
  },
  "statusLine": {"type": "command", "command": "~/.claude/status.sh"},
  "zeta": 1
}
`

func TestClaudeHooksOffAndOnAgain(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	write(t, settings, claudeSettings)
	tg := extTarget(t, "claude", home)
	h := list(t, e, tg, "", nil)
	var hooks []Ext
	for _, x := range h.Items {
		if x.Kind == "hook" {
			hooks = append(hooks, x)
		}
	}
	if len(hooks) != 3 {
		t.Fatalf("%+v", h.Items)
	}
	var guard Ext
	for _, x := range hooks {
		if x.Run == "~/bin/guard.sh" {
			guard = x
		}
		if !x.On || x.Switch != SwitchMove || x.Scope != ScopeUser || x.Path != settings {
			t.Errorf("%+v", x)
		}
	}
	if !strings.HasPrefix(guard.Name, "PreToolUse[Bash]#") {
		t.Fatalf("guard: %+v", guard)
	}

	ch, err := e.SwitchExt(context.Background(), tg, guard, false, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if ch.Backup == "" {
		t.Error("no backup")
	}
	after := read(t, settings)
	if strings.Contains(after, "guard.sh") || !strings.Contains(after, "log.sh") || !strings.Contains(after, "notify-send") {
		t.Fatalf("after off:\n%s", after)
	}
	// The other keys stay, in their order.
	if strings.Index(after, `"model"`) > strings.Index(after, `"hooks"`) || strings.Index(after, `"statusLine"`) > strings.Index(after, `"zeta"`) {
		t.Errorf("order changed:\n%s", after)
	}
	h = list(t, e, tg, "", nil)
	off := find(t, h, "hook", guard.Name, "")
	if off.On || off.Off == "" || off.Run != "~/bin/guard.sh" {
		t.Errorf("listed off: %+v", off)
	}
	if _, err := e.SwitchExt(context.Background(), tg, off, true, nil, ""); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(read(t, settings)), &doc); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	json.Unmarshal([]byte(claudeSettings), &want)
	// Back in its group, after the hook that stayed.
	pre := doc["hooks"].(map[string]any)["PreToolUse"].([]any)
	if len(pre) != 1 || len(pre[0].(map[string]any)["hooks"].([]any)) != 2 {
		t.Errorf("not back in its group: %v", pre)
	}
	h = list(t, e, tg, "", nil)
	if x := find(t, h, "hook", guard.Name, ""); !x.On {
		t.Errorf("still off: %+v", x)
	}
}

func TestTheLastHookOffTakesTheHooksKeyOut(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	write(t, settings, `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "x"}]}]}, "model": "opus"}`)
	tg := extTarget(t, "claude", home)
	x := list(t, e, tg, "", nil).Items[0]
	if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err != nil {
		t.Fatal(err)
	}
	if s := read(t, settings); strings.Contains(s, "hooks") || !strings.Contains(s, "opus") {
		t.Errorf("%s", s)
	}
	x = list(t, e, tg, "", nil).Items[0]
	if _, err := e.SwitchExt(context.Background(), tg, x, true, nil, ""); err != nil {
		t.Fatal(err)
	}
	if s := read(t, settings); !strings.Contains(s, `"Stop"`) {
		t.Errorf("%s", s)
	}
}

func TestStatusLineAndCommandFiles(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	e := testEnv(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	write(t, settings, claudeSettings)
	write(t, filepath.Join(home, ".claude", "commands", "review.md"), "Review it.")
	write(t, filepath.Join(home, ".claude", "commands", "git", "pr.md"), "Open a PR.")
	write(t, filepath.Join(home, ".claude", "commands", "notes.txt"), "not a command")
	write(t, filepath.Join(repo, ".claude", "commands", "review.md"), "The project's own.")
	write(t, filepath.Join(home, ".claude", "output-styles", "terse.md"), "Be terse.")
	tg := extTarget(t, "claude", home)
	h := list(t, e, tg, repo, nil)
	sl := find(t, h, "status-line", "statusLine", "")
	if sl.Run != "~/.claude/status.sh" {
		t.Errorf("%+v", sl)
	}
	find(t, h, "command", "git/pr", "")
	find(t, h, "output-style", "terse", "")
	if _, err := FindExt(h, "command", "notes", "", "", false); err == nil {
		t.Error("a .txt file was taken for a command")
	}
	if _, err := FindExt(h, "command", "review", "", "", false); err == nil || !strings.Contains(err.Error(), "--scope") {
		t.Errorf("both scopes: %v", err)
	}
	proj := find(t, h, "command", "review", ScopeProject)

	// Off moves the file into AFK's state, on puts it back.
	if _, err := e.SwitchExt(context.Background(), tg, proj, false, nil, repo); err != nil {
		t.Fatal(err)
	}
	if exists(proj.Path) {
		t.Error("still there")
	}
	h = list(t, e, tg, repo, nil)
	off := find(t, h, "command", "review", ScopeProject)
	if off.On {
		t.Errorf("%+v", off)
	}
	// Another repository doesn't see it.
	if _, err := FindExt(list(t, e, tg, t.TempDir(), nil), "command", "review", ScopeProject, "", true); err == nil {
		t.Error("a parked project command showed in another repository")
	}
	if _, err := e.SwitchExt(context.Background(), tg, off, true, nil, repo); err != nil {
		t.Fatal(err)
	}
	if read(t, proj.Path) != "The project's own." {
		t.Error("not put back as it was")
	}

	if _, err := e.SwitchExt(context.Background(), tg, sl, false, nil, ""); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(t, settings), "statusLine") {
		t.Error("status line still there")
	}
	// Set again in Claude Code meanwhile: on refuses rather than overwrite.
	write(t, settings, `{"statusLine": {"type": "command", "command": "other"}}`)
	h = list(t, e, tg, "", nil)
	var parked Ext
	for _, x := range h.Items {
		if x.Kind == "status-line" && !x.On {
			parked = x
		}
	}
	if _, err := e.SwitchExt(context.Background(), tg, parked, true, nil, ""); err == nil || !strings.Contains(err.Error(), "again") {
		t.Errorf("%v", err)
	}
	if !strings.Contains(read(t, settings), "other") {
		t.Error("overwritten")
	}
}

func TestCommentedSettingsAreLeftAlone(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	cfg := filepath.Join(home, ".config", "opencode", "opencode.json")
	body := "{\n  // mine\n  \"plugin\": [\"a-plugin\", \"b-plugin\"]\n}\n"
	write(t, cfg, body)
	tg := extTarget(t, "opencode", home)
	h := list(t, e, tg, "", nil)
	x := find(t, h, "plugin", "a-plugin", "")
	if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err == nil || !strings.Contains(err.Error(), "comments") {
		t.Errorf("%v", err)
	}
	if read(t, cfg) != body {
		t.Error("changed")
	}
}

func TestOpenCodePluginArray(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	cfg := filepath.Join(home, ".config", "opencode", "opencode.json")
	write(t, cfg, `{"model": "x/y", "plugin": ["a-plugin", "b-plugin", ["c-plugin", {"enabled": true}]]}`)
	write(t, filepath.Join(home, ".config", "opencode", "plugin", "local.ts"), "export default {}")
	tg := extTarget(t, "opencode", home)
	h := list(t, e, tg, "", nil)
	find(t, h, "plugin", "local", "")
	a := find(t, h, "plugin", "a-plugin", "")
	if _, err := e.SwitchExt(context.Background(), tg, a, false, nil, ""); err != nil {
		t.Fatal(err)
	}
	if s := read(t, cfg); strings.Contains(s, "a-plugin") || !strings.Contains(s, "b-plugin") {
		t.Fatal(s)
	}
	a = find(t, list(t, e, tg, "", nil), "plugin", "a-plugin", "")
	if _, err := e.SwitchExt(context.Background(), tg, a, true, nil, ""); err != nil {
		t.Fatal(err)
	}
	var doc struct{ Plugin []any }
	json.Unmarshal([]byte(read(t, cfg)), &doc)
	if len(doc.Plugin) != 3 || doc.Plugin[0] != "a-plugin" || doc.Plugin[1] != "b-plugin" {
		t.Errorf("not in its place: %v", doc.Plugin)
	}
	// A plugin with options is listed by its name and parked whole.
	c := find(t, list(t, e, tg, "", nil), "plugin", "c-plugin", "")
	if _, err := e.SwitchExt(context.Background(), tg, c, false, nil, ""); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(t, cfg), "c-plugin") {
		t.Fatal(read(t, cfg))
	}
	c = find(t, list(t, e, tg, "", nil), "plugin", "c-plugin", "")
	if _, err := e.SwitchExt(context.Background(), tg, c, true, nil, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, cfg), `["c-plugin",{"enabled":true}]`) && !strings.Contains(read(t, cfg), `"enabled": true`) {
		t.Errorf("options lost: %s", read(t, cfg))
	}
}

func TestOpenCodeReadsEverySettingsFileAndBothFolderNames(t *testing.T) {
	home := t.TempDir()
	xdg := t.TempDir()
	e := testEnv(t)
	write(t, filepath.Join(xdg, "opencode", "opencode.json"), `{"model": "x/y"}`)
	write(t, filepath.Join(xdg, "opencode", "opencode.jsonc"), `{"plugin": ["j-plugin"]}`)
	write(t, filepath.Join(xdg, "opencode", "command", "old.md"), "x")
	write(t, filepath.Join(xdg, "opencode", "commands", "new.md"), "x")
	write(t, filepath.Join(home, ".config", "opencode", "commands", "home.md"), "x")
	m, _ := harness.ManifestFor("opencode")
	he := harness.Env{Home: home, Getenv: func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return xdg
		}
		return ""
	}}
	tg := ExtTarget{Harness: "opencode", Display: m.Display, Kinds: m.ExtensionsIn(he)}
	h := list(t, e, tg, "", nil)
	find(t, h, "plugin", "j-plugin", "")
	find(t, h, "command", "old", "")
	find(t, h, "command", "new", "")
	for _, x := range h.Items {
		if x.Name == "home" {
			t.Errorf("read the home folder although XDG_CONFIG_HOME is set: %+v", x)
		}
	}
}

func TestSameNamedFilesInTwoFoldersAreBothListed(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	write(t, filepath.Join(home, ".config", "opencode", "command", "review.md"), "a")
	write(t, filepath.Join(home, ".config", "opencode", "commands", "review.md"), "b")
	tg := extTarget(t, "opencode", home)
	h := list(t, e, tg, "", nil)
	n := 0
	for _, x := range h.Items {
		if x.Kind == "command" && x.Name == "review" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("%d in %+v", n, h.Items)
	}
	if _, err := FindExt(h, "command", "review", "", "", false); err == nil || !strings.Contains(err.Error(), "--path") {
		t.Errorf("%v", err)
	}
	p := filepath.Join(home, ".config", "opencode", "command", "review.md")
	if x, err := FindExt(h, "command", "review", "", p, false); err != nil || x.Path != p {
		t.Errorf("%v %+v", err, x)
	}
}

func TestAHookComesBackToItsOwnGroup(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	cfg := filepath.Join(home, ".claude", "settings.json")
	body := `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"one"}]},{"matcher":"Bash","hooks":[{"type":"command","command":"two"},{"type":"command","command":"three"}]}]}}`
	write(t, cfg, body)
	tg := extTarget(t, "claude", home)
	for _, cmd := range []string{"one", "three"} {
		var x Ext
		for _, it := range list(t, e, tg, "", nil).Items {
			if it.Run == cmd {
				x = it
			}
		}
		if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err != nil {
			t.Fatal(err)
		}
		off, err := FindExt(list(t, e, tg, "", nil), "hook", x.Name, "", "", true)
		if err != nil || off.On {
			t.Fatal(err, off)
		}
		if _, err := e.SwitchExt(context.Background(), tg, off, true, nil, ""); err != nil {
			t.Fatal(err)
		}
		var got, want any
		json.Unmarshal([]byte(read(t, cfg)), &got)
		json.Unmarshal([]byte(body), &want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: groups changed:\n%s", cmd, read(t, cfg))
		}
	}
}

func TestADottedKeyIsntPutBackOverAValue(t *testing.T) {
	dir := t.TempDir()
	e := testEnv(t)
	cfg := filepath.Join(dir, "settings.json")
	write(t, cfg, `{"ui":{"statusLine":"x"}}`)
	tg := ExtTarget{Harness: "x", Display: "X", Kinds: []harness.Extension{{Kind: "status-line", Format: "json-key", File: cfg, Key: "ui.statusLine"}}}
	x := find(t, list(t, e, tg, "", nil), "status-line", "statusLine", "")
	if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"ui":"compact"}`, `{"ui":null}`} {
		write(t, cfg, body)
		x = find(t, list(t, e, tg, "", nil), "status-line", "statusLine", "")
		if _, err := e.SwitchExt(context.Background(), tg, x, true, nil, ""); err == nil || !strings.Contains(err.Error(), "isn't an object") {
			t.Errorf("%s: %v", body, err)
		}
		if read(t, cfg) != body {
			t.Errorf("overwritten: %s", read(t, cfg))
		}
	}
	if find(t, list(t, e, tg, "", nil), "status-line", "statusLine", "").On {
		t.Error("parked record dropped")
	}
}

func TestCodexNotify(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	cfg := filepath.Join(home, ".codex", "config.toml")
	body := "# mine\nmodel = \"gpt-5.5\"\nnotify = [\"python3\", \"/home/me/notify.py\"]\n\n[mcp_servers.x]\ncommand = \"x\"\n"
	write(t, cfg, body)
	tg := extTarget(t, "codex", home)
	x := find(t, list(t, e, tg, "", nil), "hook", "notify", "")
	if x.Run != "python3 /home/me/notify.py" {
		t.Errorf("%+v", x)
	}
	if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err != nil {
		t.Fatal(err)
	}
	if s := read(t, cfg); strings.Contains(s, "notify") || !strings.Contains(s, "# mine") || !strings.Contains(s, "[mcp_servers.x]") {
		t.Fatal(s)
	}
	x = find(t, list(t, e, tg, "", nil), "hook", "notify", "")
	if _, err := e.SwitchExt(context.Background(), tg, x, true, nil, ""); err != nil {
		t.Fatal(err)
	}
	if s := read(t, cfg); !strings.Contains(s, `notify = ["python3", "/home/me/notify.py"]`) {
		t.Fatal(s)
	}
}

func TestClaudePluginsUseItsOwnCommands(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	tg := extTarget(t, "claude", home)
	var ran [][]string
	run := func(_ context.Context, dir string, argv []string) ([]byte, error) {
		ran = append(ran, argv)
		if argv[1] == "plugin" && argv[2] == "list" {
			return []byte(`[{"id":"tidy@market","version":"1.2.0","scope":"user","enabled":true},{"id":"old@market","version":"unknown","scope":"project","enabled":false}]`), nil
		}
		return nil, nil
	}
	h := list(t, e, tg, "", run)
	tidy := find(t, h, "plugin", "tidy@market", "")
	if !tidy.On || tidy.Version != "1.2.0" || tidy.Switch != SwitchCommand {
		t.Errorf("%+v", tidy)
	}
	if old := find(t, h, "plugin", "old@market", ""); old.On || old.Version != "" || old.Scope != "project" {
		t.Errorf("%+v", old)
	}
	ch, err := e.SwitchExt(context.Background(), tg, tidy, false, run, "")
	if err != nil {
		t.Fatal(err)
	}
	if ch.Ran != "claude plugin disable tidy@market --scope user" {
		t.Errorf("%q", ch.Ran)
	}
	// Nothing in AFK's state: the CLI keeps the switch.
	if _, err := os.Stat(e.parkedFile()); !errors.Is(err, os.ErrNotExist) {
		t.Error("a plugin was parked")
	}
	// A list that fails is a problem shown, not an error.
	bad := func(context.Context, string, []string) ([]byte, error) { return nil, errors.New("not signed in") }
	if h := list(t, e, tg, "", bad); len(h.Problems) != 1 || !strings.Contains(h.Problems[0], "not signed in") {
		t.Errorf("%+v", h.Problems)
	}
}

func TestGeminiExtensionsAreListedOnly(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	write(t, filepath.Join(home, ".gemini", "extensions", "tools", "gemini-extension.json"), `{"name":"tools"}`)
	os.MkdirAll(filepath.Join(home, ".gemini", "extensions", "empty"), 0o755)
	tg := extTarget(t, "gemini", home)
	h := list(t, e, tg, "", nil)
	x := find(t, h, "extension", "tools", "")
	if x.Switch != "" {
		t.Errorf("%+v", x)
	}
	if _, err := FindExt(h, "extension", "empty", "", "", false); err == nil {
		t.Error("a folder without the marker was listed")
	}
	if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err == nil || !strings.Contains(err.Error(), "gemini extensions") {
		t.Errorf("%v", err)
	}
}

func TestSwitchingToWhereItIsChangesNothing(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	write(t, filepath.Join(home, ".claude", "commands", "a.md"), "a")
	tg := extTarget(t, "claude", home)
	x := find(t, list(t, e, tg, "", nil), "command", "a", "")
	ch, err := e.SwitchExt(context.Background(), tg, x, true, nil, "")
	if err != nil || !ch.Already {
		t.Errorf("%+v %v", ch, err)
	}
}

func TestExtensionManifestsValidate(t *testing.T) {
	for _, cli := range []string{"claude", "codex", "opencode", "gemini"} {
		m, _ := harness.ManifestFor(cli)
		if len(m.Extensions) == 0 {
			t.Errorf("%s declares no extensions", cli)
		}
	}
}

func TestAParkedOneAndOneMadeSinceAreToldApart(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	cmd := filepath.Join(home, ".claude", "commands", "a.md")
	write(t, cmd, "old")
	tg := extTarget(t, "claude", home)
	x, err := FindExt(list(t, e, tg, "", nil), "command", "a", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err != nil {
		t.Fatal(err)
	}
	write(t, cmd, "new")
	h := list(t, e, tg, "", nil)
	// off finds the new one, on the parked one.
	if x, err := FindExt(h, "command", "a", "", "", false); err != nil || !x.On {
		t.Fatalf("off: %+v %v", x, err)
	}
	parked, err := FindExt(h, "command", "a", "", "", true)
	if err != nil || parked.On {
		t.Fatalf("on: %+v %v", parked, err)
	}
	if _, err := e.SwitchExt(context.Background(), tg, parked, true, nil, ""); err == nil || !strings.Contains(err.Error(), "there again") {
		t.Errorf("%v", err)
	}
	if read(t, cmd) != "new" {
		t.Error("the new one was overwritten")
	}
}

func TestTheSameKeyInBothProjectFilesIsPickedByPath(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	e := testEnv(t)
	shared := filepath.Join(repo, ".claude", "settings.json")
	local := filepath.Join(repo, ".claude", "settings.local.json")
	write(t, shared, `{"statusLine": {"type": "command", "command": "a"}}`)
	write(t, local, `{"statusLine": {"type": "command", "command": "b"}}`)
	tg := extTarget(t, "claude", home)
	h := list(t, e, tg, repo, nil)
	if _, err := FindExt(h, "status-line", "statusLine", ScopeProject, "", false); err == nil || !strings.Contains(err.Error(), "--path") {
		t.Errorf("%v", err)
	}
	x, err := FindExt(h, "status-line", "statusLine", ScopeProject, local, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, repo); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(t, local), "statusLine") || !strings.Contains(read(t, shared), "statusLine") {
		t.Error("the wrong file changed")
	}
}

func TestTwoIdenticalHooksSwitchOneAtATime(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	write(t, settings, `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "x"}, {"type": "command", "command": "x"}]}]}}`)
	tg := extTarget(t, "claude", home)
	h := list(t, e, tg, "", nil)
	x, err := FindExt(h, "hook", h.Items[0].Name, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(read(t, settings), `"x"`); n != 1 {
		t.Errorf("%d left", n)
	}
}

func TestAParkedFileWhoseCopyIsGoneIsDropped(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	write(t, filepath.Join(home, ".claude", "commands", "a.md"), "a")
	tg := extTarget(t, "claude", home)
	x := find(t, list(t, e, tg, "", nil), "command", "a", "")
	ch, err := e.SwitchExt(context.Background(), tg, x, false, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(ch.Stored)
	x = find(t, list(t, e, tg, "", nil), "command", "a", "")
	if _, err := e.SwitchExt(context.Background(), tg, x, true, nil, ""); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Errorf("%v", err)
	}
	if h := list(t, e, tg, "", nil); len(h.Items) != 0 {
		t.Errorf("still listed: %+v", h.Items)
	}
}

func TestASymlinkedCommandComesBackAsALink(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	target := filepath.Join(t.TempDir(), "dotfiles", "review.md")
	write(t, target, "review")
	link := filepath.Join(home, ".claude", "commands", "review.md")
	os.MkdirAll(filepath.Dir(link), 0o755)
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symlinks here")
	}
	tg := extTarget(t, "claude", home)
	x := find(t, list(t, e, tg, "", nil), "command", "review", "")
	if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err != nil {
		t.Fatal(err)
	}
	x = find(t, list(t, e, tg, "", nil), "command", "review", "")
	if _, err := e.SwitchExt(context.Background(), tg, x, true, nil, ""); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("not a link any more: %v", err)
	}
	if read(t, target) != "review" {
		t.Error("the dotfile changed")
	}
}

func TestATOMLNumberComesBackAsANumber(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	cfg := filepath.Join(home, "c.toml")
	write(t, cfg, "n = 5\nf = 1.5\n")
	for _, key := range []string{"n", "f"} {
		tg := ExtTarget{Harness: "x", Display: "X", Kinds: []harness.Extension{{Kind: "hook", Format: "toml-key", File: cfg, Key: key}}}
		x := find(t, list(t, e, tg, "", nil), "hook", key, "")
		if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err != nil {
			t.Fatal(err)
		}
		x = find(t, list(t, e, tg, "", nil), "hook", key, "")
		if _, err := e.SwitchExt(context.Background(), tg, x, true, nil, ""); err != nil {
			t.Fatal(key, err)
		}
	}
	if s := read(t, cfg); !strings.Contains(s, "n = 5\n") || !strings.Contains(s, "f = 1.5\n") {
		t.Errorf("%q", s)
	}
}

func TestParkedProjectOnesStayWithTheirRepository(t *testing.T) {
	home, parent := t.TempDir(), t.TempDir()
	repo := filepath.Join(parent, "repo")
	e := testEnv(t)
	write(t, filepath.Join(repo, ".claude", "commands", "a.md"), "a")
	tg := extTarget(t, "claude", home)
	x := find(t, list(t, e, tg, repo, nil), "command", "a", ScopeProject)
	if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, repo); err != nil {
		t.Fatal(err)
	}
	if h := list(t, e, tg, parent, nil); len(h.Items) != 0 {
		t.Errorf("listed from the parent folder: %+v", h.Items)
	}
}

func TestAHookFindsItsGroupWhenGroupsMove(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	cfg := filepath.Join(home, ".claude", "settings.json")
	g := func(cmds ...string) string {
		var hs []string
		for _, c := range cmds {
			hs = append(hs, `{"type":"command","command":"`+c+`"}`)
		}
		return `{"matcher":"Bash","hooks":[` + strings.Join(hs, ",") + `]}`
	}
	body := `{"hooks":{"PreToolUse":[` + g("one") + `,` + g("two", "three") + `,` + g("four", "five") + `]}}`
	write(t, cfg, body)
	tg := extTarget(t, "claude", home)
	byRun := func(run string, on bool) Ext {
		for _, it := range list(t, e, tg, "", nil).Items {
			if it.Run == run && it.On == on {
				return it
			}
		}
		t.Fatalf("no %s", run)
		return Ext{}
	}
	// Park three (second group), then one (alone in the first group):
	// the groups move up, and three must still go back to two's group.
	for _, r := range []string{"three", "one"} {
		if _, err := e.SwitchExt(context.Background(), tg, byRun(r, true), false, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []string{"three", "one"} {
		if _, err := e.SwitchExt(context.Background(), tg, byRun(r, false), true, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	var got, want any
	json.Unmarshal([]byte(read(t, cfg)), &got)
	json.Unmarshal([]byte(body), &want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("groups changed:\n%s", read(t, cfg))
	}
}

func TestANullParentIsntReplacedForAnArray(t *testing.T) {
	dir := t.TempDir()
	e := testEnv(t)
	cfg := filepath.Join(dir, "opencode.json")
	write(t, cfg, `{"x":{"plugin":["a"]}}`)
	tg := ExtTarget{Harness: "x", Display: "X", Kinds: []harness.Extension{{Kind: "plugin", Format: "json-array", File: cfg, Key: "x.plugin"}}}
	if _, err := e.SwitchExt(context.Background(), tg, find(t, list(t, e, tg, "", nil), "plugin", "a", ""), false, nil, ""); err != nil {
		t.Fatal(err)
	}
	write(t, cfg, `{"x":null}`)
	if _, err := e.SwitchExt(context.Background(), tg, find(t, list(t, e, tg, "", nil), "plugin", "a", ""), true, nil, ""); err == nil || !strings.Contains(err.Error(), "isn't an object") {
		t.Errorf("%v", err)
	}
	if read(t, cfg) != `{"x":null}` {
		t.Error(read(t, cfg))
	}
}

func TestAHookDoesntGuessBetweenAlikeGroups(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	cfg := filepath.Join(home, ".claude", "settings.json")
	g := func(cmds ...string) string {
		var hs []string
		for _, c := range cmds {
			hs = append(hs, `{"type":"command","command":"`+c+`"}`)
		}
		return `{"matcher":"Bash","hooks":[` + strings.Join(hs, ",") + `]}`
	}
	write(t, cfg, `{"hooks":{"PreToolUse":[`+g("one")+`,`+g("two", "three")+`,`+g("two")+`]}}`)
	tg := extTarget(t, "claude", home)
	byRun := func(run string, on bool) Ext {
		for _, it := range list(t, e, tg, "", nil).Items {
			if it.Run == run && it.On == on {
				return it
			}
		}
		t.Fatalf("no %s", run)
		return Ext{}
	}
	// With one gone, the two [two] groups look the same; AFK follows its
	// own changes, so three still goes back to its own group.
	for _, r := range []string{"three", "one"} {
		if _, err := e.SwitchExt(context.Background(), tg, byRun(r, true), false, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []string{"three", "one"} {
		if _, err := e.SwitchExt(context.Background(), tg, byRun(r, false), true, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	var doc struct {
		Hooks struct {
			PreToolUse []struct {
				Matcher string
				Hooks   []struct{ Command string }
			}
		}
	}
	if err := json.Unmarshal([]byte(read(t, cfg)), &doc); err != nil {
		t.Fatal(err)
	}
	var shape []string
	for _, gr := range doc.Hooks.PreToolUse {
		var cs []string
		for _, h := range gr.Hooks {
			cs = append(cs, h.Command)
		}
		if gr.Matcher != "Bash" {
			t.Errorf("matcher %q", gr.Matcher)
		}
		shape = append(shape, strings.Join(cs, "+"))
	}
	if got := strings.Join(shape, " | "); got != "one | two+three | two" {
		t.Errorf("groups: %s", got)
	}
}

func TestAWholeTOMLFloatComesBackAFloat(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	cfg := filepath.Join(home, "c.toml")
	write(t, cfg, "f = 1.0\nl = [2.0, 3]\n")
	for _, key := range []string{"f", "l"} {
		tg := ExtTarget{Harness: "x", Display: "X", Kinds: []harness.Extension{{Kind: "hook", Format: "toml-key", File: cfg, Key: key}}}
		x := find(t, list(t, e, tg, "", nil), "hook", key, "")
		if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err != nil {
			t.Fatal(err)
		}
		x = find(t, list(t, e, tg, "", nil), "hook", key, "")
		if _, err := e.SwitchExt(context.Background(), tg, x, true, nil, ""); err != nil {
			t.Fatal(key, err)
		}
	}
	if s := read(t, cfg); !strings.Contains(s, "f = 1.0\n") || !strings.Contains(s, "l = [2.0, 3]\n") {
		t.Errorf("%q", s)
	}
}

func TestAHookWhoseGroupIsGoneGetsOneOfItsOwn(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	cfg := filepath.Join(home, ".claude", "settings.json")
	write(t, cfg, `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"two"},{"type":"command","command":"three"}]},{"matcher":"Bash","hooks":[{"type":"command","command":"two"}]}]}}`)
	tg := extTarget(t, "claude", home)
	byRun := func(run string, on bool) Ext {
		for _, it := range list(t, e, tg, "", nil).Items {
			if it.Run == run && it.On == on {
				return it
			}
		}
		t.Fatalf("no %s", run)
		return Ext{}
	}
	// Park three, then the two left with it: its group is gone, and the
	// [two] still there isn't it, so three comes back on its own.
	for _, r := range []string{"three", "two"} {
		if _, err := e.SwitchExt(context.Background(), tg, byRun(r, true), false, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.SwitchExt(context.Background(), tg, byRun("three", false), true, nil, ""); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Hooks struct {
			PreToolUse []struct {
				Hooks []struct{ Command string }
			}
		}
	}
	if err := json.Unmarshal([]byte(read(t, cfg)), &doc); err != nil {
		t.Fatal(err)
	}
	for _, gr := range doc.Hooks.PreToolUse {
		for _, h := range gr.Hooks {
			if h.Command == "three" && len(gr.Hooks) != 1 {
				t.Errorf("three went into another group: %s", read(t, cfg))
			}
		}
	}
}

func TestHooksTakenFromOneGroupAllGoBack(t *testing.T) {
	g := func(cmds ...string) string {
		var hs []string
		for _, c := range cmds {
			hs = append(hs, `{"type":"command","command":"`+c+`"}`)
		}
		return `{"matcher":"Bash","hooks":[` + strings.Join(hs, ",") + `]}`
	}
	body := `{"hooks":{"PreToolUse":[` + g("x") + `,` + g("a", "b", "c") + `]}}`
	for _, order := range [][2][]string{
		{{"a", "b"}, {"a", "b"}},
		{{"a", "b"}, {"b", "a"}},
		{{"a", "b", "c"}, {"a", "b", "c"}},
		{{"c", "a", "b"}, {"b", "c", "a"}},
	} {
		home := t.TempDir()
		e := testEnv(t)
		cfg := filepath.Join(home, ".claude", "settings.json")
		write(t, cfg, body)
		tg := extTarget(t, "claude", home)
		byRun := func(run string, on bool) Ext {
			for _, it := range list(t, e, tg, "", nil).Items {
				if it.Run == run && it.On == on {
					return it
				}
			}
			t.Fatalf("no %s", run)
			return Ext{}
		}
		for _, r := range order[0] {
			if _, err := e.SwitchExt(context.Background(), tg, byRun(r, true), false, nil, ""); err != nil {
				t.Fatal(err)
			}
		}
		for _, r := range order[1] {
			if _, err := e.SwitchExt(context.Background(), tg, byRun(r, false), true, nil, ""); err != nil {
				t.Fatal(err)
			}
		}
		var got, want any
		json.Unmarshal([]byte(read(t, cfg)), &got)
		json.Unmarshal([]byte(body), &want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%v: %s", order, read(t, cfg))
		}
	}
}

// Switching hooks off and on in any order, then all back on, gives the
// file it started as.
func TestHooksSwitchedInAnyOrderComeBackAsTheyWere(t *testing.T) {
	g := func(m string, cmds ...string) string {
		var hs []string
		for _, c := range cmds {
			hs = append(hs, `{"type":"command","command":"`+c+`"}`)
		}
		return `{"matcher":"` + m + `","hooks":[` + strings.Join(hs, ",") + `]}`
	}
	body := `{"hooks":{"PreToolUse":[` + g("Bash", "x") + `,` + g("Bash", "a", "b", "c") + `,` + g("Bash", "y") + `,` + g("Edit", "d", "e") + `]}}`
	all := []string{"x", "a", "b", "c", "y", "d", "e"}
	seed := uint64(12345)
	rnd := func(n int) int {
		seed = seed*6364136223846793005 + 1442695040888963407
		return int((seed >> 33) % uint64(n))
	}
	fails := 0
	for run := 0; run < 60; run++ {
		home := t.TempDir()
		e := testEnv(t)
		cfg := filepath.Join(home, ".claude", "settings.json")
		write(t, cfg, body)
		tg := extTarget(t, "claude", home)
		off := map[string]bool{}
		byRun := func(run string, on bool) Ext {
			for _, it := range list(t, e, tg, "", nil).Items {
				if it.Run == run && it.On == on {
					return it
				}
			}
			t.Fatalf("no %s", run)
			return Ext{}
		}
		var log []string
		for step := 0; step < 14; step++ {
			r := all[rnd(len(all))]
			if _, err := e.SwitchExt(context.Background(), tg, byRun(r, !off[r]), off[r], nil, ""); err != nil {
				t.Fatal(err)
			}
			off[r] = !off[r]
			log = append(log, r)
		}
		for _, r := range all {
			if off[r] {
				if _, err := e.SwitchExt(context.Background(), tg, byRun(r, false), true, nil, ""); err != nil {
					t.Fatal(err)
				}
				log = append(log, "+"+r)
			}
		}
		var got, want any
		json.Unmarshal([]byte(read(t, cfg)), &got)
		json.Unmarshal([]byte(body), &want)
		if !reflect.DeepEqual(got, want) {
			fails++
			if fails < 4 {
				b, _ := json.Marshal(got)
				t.Errorf("%v: %s", log, b)
			}
		}
	}
}

func TestAHookSwitchedOffAndOnLeavesTheFileAsItWas(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	cfg := filepath.Join(home, ".claude", "settings.json")
	// Events not in alphabetical order, and each hook's type before its
	// command, as Claude Code writes them.
	body := `{
  "model": "sonnet",
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "stop.sh",
            "timeout": 5
          }
        ]
      }
    ],
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "a.sh"
          },
          {
            "type": "command",
            "command": "b.sh"
          }
        ]
      }
    ]
  },
  "env": {}
}
`
	write(t, cfg, body)
	tg := extTarget(t, "claude", home)
	// b.sh has a sibling to copy the key order from; stop.sh is alone,
	// so its event goes away and only AFK's copy knows the order.
	for _, run := range []string{"b.sh", "stop.sh"} {
		var x Ext
		for _, it := range list(t, e, tg, "", nil).Items {
			if it.Run == run && it.On {
				x = it
			}
		}
		if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err != nil {
			t.Fatal(err)
		}
		for _, it := range list(t, e, tg, "", nil).Items {
			if it.Run == run && !it.On {
				x = it
			}
		}
		if _, err := e.SwitchExt(context.Background(), tg, x, true, nil, ""); err != nil {
			t.Fatal(err)
		}
		if got := read(t, cfg); got != body {
			t.Errorf("%s: not as it was:\n%s", run, got)
		}
	}
}

func TestCodexHooksAndPluginsAreListedWithTheirState(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	hooks := filepath.Join(home, ".codex", "hooks.json")
	write(t, hooks, `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"guard.sh","timeout":5}]}],"SessionStart":[{"hooks":[{"type":"command","command":"hello.sh"}]}]}}`)
	write(t, filepath.Join(home, ".codex", "config.toml"), `model = "gpt-5"

[hooks.state.`+strconv.Quote(hooks+":pre_tool_use:0:0")+`]
enabled = false
trusted_hash = "x"

[hooks.state.`+strconv.Quote(hooks+":session_start:0:0")+`]
enabled = true

[plugins."app-tools@openai-bundled"]
enabled = true

[plugins."other@openai-bundled"]
enabled = false
`)
	tg := extTarget(t, "codex", home)
	h := list(t, e, tg, "", nil)
	on := map[string]bool{}
	for _, x := range h.Items {
		if x.Switch != "" && (x.Kind == "plugin" || x.Format == "claude-hooks") {
			t.Errorf("%s %s is switchable", x.Kind, x.Name)
		}
		key := x.Run
		if x.Kind == "plugin" {
			key = x.Name
		}
		on[key] = x.On
	}
	want := map[string]bool{"guard.sh": false, "hello.sh": true, "app-tools@openai-bundled": true, "other@openai-bundled": false}
	for k, v := range want {
		if got, ok := on[k]; !ok || got != v {
			t.Errorf("%s: %v %v (%v)", k, got, ok, on)
		}
	}
	if len(h.Problems) > 0 {
		t.Errorf("%v", h.Problems)
	}
}

func TestAnOpenCodePluginLoadedByTuiJSONIsListedOnce(t *testing.T) {
	home := t.TempDir()
	e := testEnv(t)
	js := filepath.Join(home, ".config", "opencode", "plugins", "status-tui", "tui.js")
	write(t, js, "export default {}")
	write(t, filepath.Join(home, ".config", "opencode", "plugins", "status.js"), "export default {}")
	write(t, filepath.Join(home, ".config", "opencode", "tui.json"), `{"plugin":["file://`+filepath.ToSlash(js)+`"]}`)
	tg := extTarget(t, "opencode", home)
	h := list(t, e, tg, "", nil)
	var names []string
	for _, x := range h.Items {
		names = append(names, x.Format+":"+x.Name)
	}
	got := strings.Join(names, " ")
	if strings.Contains(got, "files:status-tui/tui") || !strings.Contains(got, "json-array:file://") || !strings.Contains(got, "files:status") {
		t.Errorf("%s", got)
	}
	// Switched off, the entry is parked; the file it loads stays hidden.
	for _, x := range h.Items {
		if x.Format == "json-array" {
			if _, err := e.SwitchExt(context.Background(), tg, x, false, nil, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	names = nil
	for _, x := range list(t, e, tg, "", nil).Items {
		names = append(names, fmt.Sprintf("%s:%s:%v", x.Format, x.Name, x.On))
	}
	got = strings.Join(names, " ")
	if strings.Contains(got, "files:status-tui/tui") || !strings.Contains(got, "json-array:file://") {
		t.Errorf("off: %s", got)
	}
}

func TestMergeOrder(t *testing.T) {
	for _, c := range []struct{ have, hint, want []string }{
		{[]string{"PreToolUse"}, []string{"Stop", "PreToolUse"}, []string{"Stop", "PreToolUse"}},
		{[]string{"a", "c"}, []string{"a", "b", "c"}, []string{"a", "b", "c"}},
		{nil, []string{"type", "command"}, []string{"type", "command"}},
		{[]string{"x", "y"}, nil, []string{"x", "y"}},
	} {
		if got := mergeOrder(c.have, c.hint); !slices.Equal(got, c.want) {
			t.Errorf("mergeOrder(%q, %q) = %q, want %q", c.have, c.hint, got, c.want)
		}
	}
}

func TestFileURLPath(t *testing.T) {
	for _, c := range []struct{ raw, goos, want string }{
		{"file:///home/me/p.js", "linux", "/home/me/p.js"},
		{"file:///C:/x/p.js", "linux", "/C:/x/p.js"},
		{"file:///C:/x/p.js", "windows", "C:/x/p.js"},
		{"file://localhost/home/me/p.js", "linux", "/home/me/p.js"},
		{"file://server/share/p.js", "windows", "//server/share/p.js"},
		{"file://server/share/p.js", "linux", ""},
		{"file:./p.js", "linux", ""},
	} {
		if got := fileURLPath(c.raw, c.goos); got != c.want {
			t.Errorf("fileURLPath(%q, %s) = %q, want %q", c.raw, c.goos, got, c.want)
		}
	}
}

// json-tables lists only the objects: a "$schema" beside them isn't a hook,
// and enabled false is off. A file it can't read is a problem, not nothing.
func TestJSONTables(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "hooks.json")
	if err := os.WriteFile(f, []byte(`{"$schema":"x","h1":{"enabled":false},"h2":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	k := harness.Extension{Kind: "hook", Format: "json-tables", File: f, Key: ".", ListOnly: true}
	got, err := listKind(context.Background(), "agy", k, "", nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	for _, x := range got {
		if (x.Name == "h1") == x.On {
			t.Errorf("%s on=%v", x.Name, x.On)
		}
	}
	bad := filepath.Join(dir, "dir.json")
	if err := os.Mkdir(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	k.File = bad
	if _, err := listKind(context.Background(), "agy", k, "", nil); err == nil {
		t.Error("a file it can't read gave no problem")
	}
}
