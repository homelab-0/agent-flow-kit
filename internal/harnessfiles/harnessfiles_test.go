package harnessfiles

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

func testEnv(t *testing.T) Env {
	t.Helper()
	return Env{State: filepath.Join(t.TempDir(), "state", "files.json"), Now: func() time.Time { return time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC) }}
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func claudeTarget(dir string) Target {
	return Target{Harness: "claude", Display: "Claude Code", Files: harness.Files{
		Instructions: filepath.Join(dir, "CLAUDE.md"),
		Agents:       filepath.Join(dir, "agents"),
		Settings:     filepath.Join(dir, "settings.json"), SettingsFormat: "json",
		Setting: []harness.Setting{
			{Name: "model", Key: "model", Kind: "string"},
			{Name: "permissions", Key: "permissions.defaultMode", Kind: "string", Loosens: []string{"bypassPermissions"}},
			{Name: "updates", Key: "autoUpdatesChannel", Kind: "enum", Values: []string{"stable", "latest"}},
			{Name: "history-days", Key: "cleanupPeriodDays", Kind: "int"},
		},
	}}
}

func codexTarget(dir string) Target {
	return Target{Harness: "codex", Files: harness.Files{
		Settings: filepath.Join(dir, "config.toml"), SettingsFormat: "toml",
		Setting: []harness.Setting{
			{Name: "model", Key: "model", Kind: "string"},
			{Name: "approvals", Key: "approval_policy", Kind: "enum", Values: []string{"untrusted", "on-failure", "on-request", "never"}, Loosens: []string{"never"}},
		},
	}}
}

func TestScanShowsFilesAgentsAndSettingsWithoutValuesOfOtherKeys(t *testing.T) {
	dir := t.TempDir()
	tg := claudeTarget(dir)
	write(t, tg.Files.Instructions, "# Me\nbe terse\n")
	write(t, filepath.Join(tg.Files.Agents, "reviewer.md"), "---\nname: reviewer\ndescription: \"reviews diffs\"\nmodel: sonnet\ntools:\n  - Read\n---\n\nReview it.\n")
	write(t, filepath.Join(tg.Files.Agents, "notes.txt"), "not an agent")
	write(t, tg.Files.Settings, `{"model":"opus","env":{"ANTHROPIC_API_KEY":"sk-secret"},"permissions":{"allow":["Bash(ls)"],"defaultMode":"plan"}}`)
	r, err := testEnv(t).Scan([]Target{tg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := r.Harnesses[0]
	if len(h.Items) != 3 {
		t.Fatalf("items: %+v", h.Items)
	}
	in, ag := h.Items[0], h.Items[1]
	if in.Kind != KindInstructions || !in.Exists || in.Lines != 2 || in.Bytes != 14 {
		t.Errorf("instructions: %+v", in)
	}
	if ag.Kind != KindAgent || ag.Name != "reviewer" || ag.Title != "" || ag.Model != "sonnet" || ag.Description != "reviews diffs" {
		t.Errorf("agent: %+v", ag)
	}
	got := map[string]Value{}
	for _, v := range h.Settings {
		got[v.Name] = v
	}
	if got["model"].Value != "opus" || got["permissions"].Value != "plan" || got["updates"].Set {
		t.Errorf("settings: %+v", h.Settings)
	}
	if strings.Join(h.Other, ",") != "env,permissions" {
		t.Errorf("other: %v", h.Other)
	}
	if b, _ := jsonOf(r); strings.Contains(b, "sk-secret") {
		t.Error("a value of an undeclared key reached the report")
	}
}

func TestSetJSONKeepsOtherKeysAndOrder(t *testing.T) {
	dir := t.TempDir()
	tg := claudeTarget(dir)
	write(t, tg.Files.Settings, "{\n  \"env\": {\"A\": \"1\"},\n  \"model\": \"opus\",\n  \"hooks\": {}\n}\n")
	e := testEnv(t)
	ch, err := e.Set(tg, "model", "sonnet", false)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Before != "opus" || ch.After != "sonnet" || ch.Backup == "" {
		t.Errorf("change: %+v", ch)
	}
	if _, err := e.Set(tg, "permissions", "acceptEdits", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Set(tg, "history-days", "30", false); err != nil {
		t.Fatal(err)
	}
	got := read(t, tg.Files.Settings)
	want := "{\n  \"env\": {\n    \"A\": \"1\"\n  },\n  \"model\": \"sonnet\",\n  \"hooks\": {},\n  \"permissions\": {\n    \"defaultMode\": \"acceptEdits\"\n  },\n  \"cleanupPeriodDays\": 30\n}\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if _, err := e.Set(tg, "permissions", "", true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(t, tg.Files.Settings), "defaultMode") {
		t.Error("unset left the key")
	}
	// The backup holds the file as it was.
	b, err := os.ReadFile(filepath.Join(ch.Backup, "claude", "settings.json"))
	if err != nil || !strings.Contains(string(b), `"opus"`) {
		t.Errorf("backup: %q %v", b, err)
	}
}

func TestSetChecksTheValue(t *testing.T) {
	tg := claudeTarget(t.TempDir())
	e := testEnv(t)
	for _, c := range [][2]string{{"updates", "nightly"}, {"history-days", "soon"}, {"nope", "x"}, {"model", "a\nb"}, {"model", " "}} {
		if _, err := e.Set(tg, c[0], c[1], false); err == nil {
			t.Errorf("%v was taken", c)
		}
	}
	if _, err := os.Stat(tg.Files.Settings); err == nil {
		t.Error("a refused value made the file")
	}
}

func TestSetNewJSONFile(t *testing.T) {
	tg := claudeTarget(t.TempDir())
	if _, err := testEnv(t).Set(tg, "updates", "stable", false); err != nil {
		t.Fatal(err)
	}
	if got := read(t, tg.Files.Settings); got != "{\n  \"autoUpdatesChannel\": \"stable\"\n}\n" {
		t.Errorf("%q", got)
	}
}

func TestSetRefusesToReplaceANonObject(t *testing.T) {
	tg := claudeTarget(t.TempDir())
	write(t, tg.Files.Settings, `{"permissions":"all"}`)
	if _, err := testEnv(t).Set(tg, "permissions", "plan", false); err == nil {
		t.Error("replaced a string with an object")
	}
	if read(t, tg.Files.Settings) != `{"permissions":"all"}` {
		t.Error("the file changed")
	}
}

func TestSetRefusesABrokenFile(t *testing.T) {
	tg := claudeTarget(t.TempDir())
	write(t, tg.Files.Settings, `{"model": `)
	if _, err := testEnv(t).Set(tg, "model", "opus", false); err == nil {
		t.Error("wrote into a broken file")
	}
}

func TestSetTOMLChangesOnlyTheLine(t *testing.T) {
	tg := codexTarget(t.TempDir())
	orig := "# my codex\nmodel = \"gpt-5\"  # pinned\n\n# servers below\n[mcp_servers.x]\ncommand = \"x\"\nmodel = \"not top level\"\n"
	write(t, tg.Files.Settings, orig)
	e := testEnv(t)
	if _, err := e.Set(tg, "model", "gpt-5.5", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Set(tg, "approvals", "on-request", false); err != nil {
		t.Fatal(err)
	}
	want := "# my codex\nmodel = \"gpt-5.5\"  # pinned\napproval_policy = \"on-request\"\n\n# servers below\n[mcp_servers.x]\ncommand = \"x\"\nmodel = \"not top level\"\n"
	if got := read(t, tg.Files.Settings); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if _, err := e.Set(tg, "model", "", true); err != nil {
		t.Fatal(err)
	}
	if got := read(t, tg.Files.Settings); strings.Contains(got, "gpt-5.5") || !strings.Contains(got, "not top level") {
		t.Errorf("unset: %s", got)
	}
}

func TestSetTOMLIntoAFileWithOnlyTables(t *testing.T) {
	tg := codexTarget(t.TempDir())
	write(t, tg.Files.Settings, "[profiles.fast]\nmodel = \"x\"\n")
	if _, err := testEnv(t).Set(tg, "model", "gpt-5", false); err != nil {
		t.Fatal(err)
	}
	if got := read(t, tg.Files.Settings); got != "model = \"gpt-5\"\n[profiles.fast]\nmodel = \"x\"\n" {
		t.Errorf("%q", got)
	}
}

func TestSetTOMLRefusesAMultiLineValue(t *testing.T) {
	tg := codexTarget(t.TempDir())
	orig := "model = \"\"\"\nlong\n\"\"\"\n"
	write(t, tg.Files.Settings, orig)
	if _, err := testEnv(t).Set(tg, "model", "gpt-5", false); err == nil {
		t.Error("edited a value that spans lines")
	}
	if read(t, tg.Files.Settings) != orig {
		t.Error("the file changed")
	}
}

func TestChangedOutsideAFK(t *testing.T) {
	dir := t.TempDir()
	tg := claudeTarget(dir)
	write(t, tg.Files.Instructions, "one\n")
	e := testEnv(t)
	if err := e.Record([]Target{tg}, tg.Files.Instructions); err != nil {
		t.Fatal(err)
	}
	r, _ := e.Scan([]Target{tg}, nil)
	if it := r.Harnesses[0].Items[0]; !it.Managed || it.Changed {
		t.Errorf("after record: %+v", it)
	}
	write(t, tg.Files.Instructions, "two\n")
	r, _ = e.Scan([]Target{tg}, nil)
	if it := r.Harnesses[0].Items[0]; !it.Changed {
		t.Errorf("after an outside edit: %+v", it)
	}
	if err := e.Forget(tg.Files.Instructions); err != nil {
		t.Fatal(err)
	}
	r, _ = e.Scan([]Target{tg}, nil)
	if it := r.Harnesses[0].Items[0]; it.Managed {
		t.Errorf("after forget: %+v", it)
	}
}

func TestPathRefusesAgentNamesOutsideTheFolder(t *testing.T) {
	tg := claudeTarget(t.TempDir())
	for _, n := range []string{"../x", "a/b", "", ".hidden", "x..y"} {
		if _, err := Path(tg, KindAgent, n); err == nil {
			t.Errorf("%q was taken", n)
		}
	}
	if p, err := Path(tg, KindAgent, "reviewer"); err != nil || filepath.Base(p) != "reviewer.md" {
		t.Errorf("%q %v", p, err)
	}
	if _, err := Path(codexTarget(t.TempDir()), KindAgent, "x"); err == nil {
		t.Error("codex has no agents folder")
	}
}

func TestBackupKeepsTheFile(t *testing.T) {
	tg := claudeTarget(t.TempDir())
	write(t, tg.Files.Instructions, "keep me\n")
	dir, err := testEnv(t).Backup("claude", tg.Files.Instructions)
	if err != nil || dir == "" {
		t.Fatal(dir, err)
	}
	if read(t, filepath.Join(dir, "claude", "CLAUDE.md")) != "keep me\n" {
		t.Error("backup differs")
	}
	if dir, err := testEnv(t).Backup("claude", filepath.Join(t.TempDir(), "none.md")); err != nil || dir != "" {
		t.Errorf("missing file: %q %v", dir, err)
	}
}

func TestSetFollowsASymlinkedFile(t *testing.T) {
	dir := t.TempDir()
	tg := claudeTarget(dir)
	real := filepath.Join(dir, "dotfiles", "settings.json")
	write(t, real, `{"model":"opus"}`)
	if err := os.Symlink(real, tg.Files.Settings); err != nil {
		t.Skip(err)
	}
	if _, err := testEnv(t).Set(tg, "model", "haiku", false); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(tg.Files.Settings); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
	if !strings.Contains(read(t, real), "haiku") {
		t.Error("the real file didn't change")
	}
}

func jsonOf(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func TestAgentIsFoundByItsFileNotItsTitle(t *testing.T) {
	tg := claudeTarget(t.TempDir())
	write(t, filepath.Join(tg.Files.Agents, "reviewer.md"), "---\nname: Code Reviewer\n---\n")
	r, _ := testEnv(t).Scan([]Target{tg}, nil)
	var ag Item
	for _, it := range r.Harnesses[0].Items {
		if it.Kind == KindAgent {
			ag = it
		}
	}
	if ag.Name != "reviewer" || ag.Title != "Code Reviewer" {
		t.Fatalf("%+v", ag)
	}
	if p, err := Path(tg, KindAgent, ag.Name); err != nil || p != ag.Path {
		t.Errorf("%q %v, want %q", p, err, ag.Path)
	}
}

func TestSetTOMLKeepsCRLFAndSeesPastNestedArrays(t *testing.T) {
	tg := codexTarget(t.TempDir())
	write(t, tg.Files.Settings, "notify = [\r\n  [\"a\"],\r\n]\r\napproval_policy = 'never' # careful\r\n[x]\r\ny = 1\r\n")
	e := testEnv(t)
	if _, err := e.Set(tg, "approvals", "untrusted", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Set(tg, "model", "o3", false); err != nil {
		t.Fatal(err)
	}
	want := "notify = [\r\n  [\"a\"],\r\n]\r\napproval_policy = \"untrusted\" # careful\r\nmodel = \"o3\"\r\n[x]\r\ny = 1\r\n"
	if got := read(t, tg.Files.Settings); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestTailKeepsACommentAfterAHashInAString(t *testing.T) {
	c, eol := tail("model = \"a#b\"   # mine\n")
	if c != "   # mine" || eol != "\n" {
		t.Errorf("%q %q", c, eol)
	}
	if c, _ := tail("model = \"a#b\"\n"); c != "" {
		t.Errorf("%q", c)
	}
}

func TestSetWritesThroughADanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	tg := claudeTarget(dir)
	real := filepath.Join(dir, "dotfiles", "settings.json")
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, tg.Files.Settings); err != nil {
		t.Skip(err)
	}
	if _, err := testEnv(t).Set(tg, "model", "opus", false); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(tg.Files.Settings); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
	if !strings.Contains(read(t, real), "opus") {
		t.Error("the target wasn't written")
	}
}

func TestJSONCIsReadButNotRewritten(t *testing.T) {
	tg := claudeTarget(t.TempDir())
	orig := "{\n  // my model\n  \"model\": \"opus\", /* why */\n  \"x\": [1, 2,],\n}\n"
	write(t, tg.Files.Settings, orig)
	r, _ := testEnv(t).Scan([]Target{tg}, nil)
	h := r.Harnesses[0]
	if len(h.Problems) > 0 || h.Settings[0].Value != "opus" {
		t.Errorf("%+v", h)
	}
	if _, err := testEnv(t).Set(tg, "model", "haiku", false); err == nil || !strings.Contains(err.Error(), "comments") {
		t.Errorf("%v", err)
	}
	if read(t, tg.Files.Settings) != orig {
		t.Error("changed")
	}
	if err := Valid("json", []byte(orig)); err != nil {
		t.Error(err)
	}
	if err := Valid("json", []byte("{\"a\": // \n")); err == nil {
		t.Error("broken JSONC passed")
	}
}

func TestStripJSONCLeavesStringsAlone(t *testing.T) {
	got := string(stripJSONC([]byte("{\"u\": \"http://x/*y*/\", \"s\": \"a\\\\\"//c\n}")))
	if got != "{\"u\": \"http://x/*y*/\", \"s\": \"a\\\\\"\n}" {
		t.Errorf("%q", got)
	}
}

func TestSettingsDriftIgnoresKeysAFKDoesntManage(t *testing.T) {
	tg := codexTarget(t.TempDir())
	write(t, tg.Files.Settings, "model = \"o3\"\n")
	e := testEnv(t)
	if err := e.Record([]Target{tg}, tg.Files.Settings); err != nil {
		t.Fatal(err)
	}
	// MCP sync adds a server: not a change to the settings AFK manages.
	write(t, tg.Files.Settings, "model = \"o3\"\n\n[mcp_servers.x]\ncommand = \"x\"\n")
	r, _ := e.Scan([]Target{tg}, nil)
	for _, it := range r.Harnesses[0].Items {
		if it.Kind == KindSettings && it.Changed {
			t.Error("an MCP server counted as a settings change")
		}
	}
	write(t, tg.Files.Settings, "model = \"o4\"\n")
	r, _ = e.Scan([]Target{tg}, nil)
	for _, it := range r.Harnesses[0].Items {
		if it.Kind == KindSettings && !it.Changed {
			t.Error("a model change wasn't seen")
		}
	}
}

func TestWriteEditedRefusesAFileChangedMeanwhile(t *testing.T) {
	tg := claudeTarget(t.TempDir())
	write(t, tg.Files.Instructions, "one\n")
	e := testEnv(t)
	write(t, tg.Files.Instructions, "changed by the CLI\n")
	if _, _, err := e.WriteEdited(tg, tg.Files.Instructions, []byte("one\n"), true, []byte("mine\n")); !errors.Is(err, ErrChanged) {
		t.Errorf("%v", err)
	}
	if read(t, tg.Files.Instructions) != "changed by the CLI\n" {
		t.Error("overwritten")
	}
	// A new file someone else made meanwhile isn't overwritten either.
	p := filepath.Join(tg.Files.Agents, "new.md")
	write(t, p, "theirs")
	if _, _, err := e.WriteEdited(tg, p, nil, false, []byte("mine")); !errors.Is(err, ErrChanged) {
		t.Errorf("%v", err)
	}
	b, w, err := e.WriteEdited(tg, tg.Files.Instructions, []byte("changed by the CLI\n"), true, []byte("mine\n"))
	if err != nil || !w || b == "" || read(t, tg.Files.Instructions) != "mine\n" {
		t.Errorf("%q %v", b, err)
	}
}

func TestPruneKeepsTheFirstBackup(t *testing.T) {
	tg := claudeTarget(t.TempDir())
	write(t, tg.Files.Settings, `{"model":"original"}`)
	e := testEnv(t)
	for i := range 25 {
		if _, err := e.Set(tg, "history-days", strconv.Itoa(i+1), false); err != nil {
			t.Fatal(err)
		}
	}
	ents, _ := os.ReadDir(e.backupDir())
	if len(ents) != 20 {
		t.Errorf("%d backups", len(ents))
	}
	first := filepath.Join(e.backupDir(), ents[0].Name(), "claude", "settings.json")
	if b, _ := os.ReadFile(first); string(b) != `{"model":"original"}` {
		t.Errorf("the oldest backup is %q", b)
	}
}

func TestAParentHoldingOnlyDeclaredSettingsIsntListedAsOther(t *testing.T) {
	tg := claudeTarget(t.TempDir())
	write(t, tg.Files.Settings, `{"permissions":{"defaultMode":"plan"},"hooks":{}}`)
	r, _ := testEnv(t).Scan([]Target{tg}, nil)
	if got := strings.Join(r.Harnesses[0].Other, ","); got != "hooks" {
		t.Errorf("other: %q", got)
	}
}

func TestASymlinkedAgentFileIsListed(t *testing.T) {
	dir := t.TempDir()
	tg := claudeTarget(dir)
	real := filepath.Join(dir, "dotfiles", "lint.md")
	write(t, real, "---\nmodel: haiku\n---\n")
	if err := os.MkdirAll(tg.Files.Agents, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(tg.Files.Agents, "lint.md")); err != nil {
		t.Skip(err)
	}
	_ = os.Symlink(filepath.Join(dir, "gone.md"), filepath.Join(tg.Files.Agents, "gone.md"))
	r, _ := testEnv(t).Scan([]Target{tg}, nil)
	var names []string
	for _, it := range r.Harnesses[0].Items {
		if it.Kind == KindAgent {
			names = append(names, it.Name+"="+it.Model)
		}
	}
	if strings.Join(names, ",") != "lint=haiku" {
		t.Errorf("agents: %v", names)
	}
}

func TestSetTOMLSeesAQuotedTableHeader(t *testing.T) {
	tg := codexTarget(t.TempDir())
	write(t, tg.Files.Settings, "model = \"a\"\n[mcp_servers.\"my server/1\"]\ncommand = \"x\"\n")
	if _, err := testEnv(t).Set(tg, "approvals", "on-request", false); err != nil {
		t.Fatal(err)
	}
	want := "model = \"a\"\napproval_policy = \"on-request\"\n[mcp_servers.\"my server/1\"]\ncommand = \"x\"\n"
	if got := read(t, tg.Files.Settings); got != want {
		t.Errorf("got:\n%s", got)
	}
}

func TestSetTOMLStopsAtAnArrayOfTables(t *testing.T) {
	tg := codexTarget(t.TempDir())
	write(t, tg.Files.Settings, "notify = [\n  [\"x\"],\n]\n[[profiles.a]]\nmodel = \"b\"\n")
	if _, err := testEnv(t).Set(tg, "model", "gpt-5", false); err != nil {
		t.Fatal(err)
	}
	want := "notify = [\n  [\"x\"],\n]\nmodel = \"gpt-5\"\n[[profiles.a]]\nmodel = \"b\"\n"
	if got := read(t, tg.Files.Settings); got != want {
		t.Errorf("got:\n%s", got)
	}
}

func TestAgentsInBothFoldersAreListedAndEditedWhereTheyAre(t *testing.T) {
	dir := t.TempDir()
	tg := claudeTarget(dir)
	old := filepath.Join(dir, "agent")
	tg.Files.AgentsAlso = []string{old}
	write(t, filepath.Join(tg.Files.Agents, "a.md"), "new a\n")
	write(t, filepath.Join(old, "a.md"), "old a\n")
	write(t, filepath.Join(old, "b.md"), "b\n")
	r, _ := testEnv(t).Scan([]Target{tg}, nil)
	var got []string
	for _, it := range r.Harnesses[0].Items {
		if it.Kind == KindAgent {
			got = append(got, it.Name+"@"+filepath.Base(filepath.Dir(it.Path)))
		}
	}
	if strings.Join(got, ",") != "a@agents,b@agent" {
		t.Errorf("agents: %v", got)
	}
	if p, _ := Path(tg, KindAgent, "b"); p != filepath.Join(old, "b.md") {
		t.Errorf("b: %s", p)
	}
	if p, _ := Path(tg, KindAgent, "c"); p != filepath.Join(tg.Files.Agents, "c.md") {
		t.Errorf("new: %s", p)
	}
}

// A key of a top-level table is changed in its table, by its line; with
// no such table a new one goes at the end, and a dotted key at the top is
// changed where it is.
func TestSetTOMLTable(t *testing.T) {
	for name, tc := range map[string]struct {
		in, want string
		val      any
		unset    bool
	}{
		"no table":       {"[privacy]\nok = true\n", "[privacy]\nok = true\n\n[models]\ndefault = \"grok-4.7\"\n", "grok-4.7", false},
		"empty file":     {"", "[models]\ndefault = \"grok-4.7\"\n", "grok-4.7", false},
		"into the table": {"[models]\n# mine\nhidden_models = []\n\n[cli]\nx = 1\n", "[models]\n# mine\nhidden_models = []\ndefault = \"g\"\n\n[cli]\nx = 1\n", "g", false},
		"replace":        {"[models]\ndefault = \"a\" # keep\n", "[models]\ndefault = \"b\" # keep\n", "b", false},
		"unset":          {"[models]\ndefault = \"a\"\nother = 1\n", "[models]\nother = 1\n", nil, true},
		"unset, none":    {"[cli]\nx = 1\n", "[cli]\nx = 1\n", nil, true},
		"unset, empties": {"[privacy]\nok = true\n\n[models]\ndefault = \"a\"\n\n[cli]\nx = 1\n", "[privacy]\nok = true\n\n[cli]\nx = 1\n", nil, true},
		"unset, last":    {"[privacy]\nok = true\n\n[models]\ndefault = \"a\"\n", "[privacy]\nok = true\n", nil, true},
		"dotted at top":  {"models.default = \"a\"\n\n[cli]\nx = 1\n", "models.default = \"b\"\n\n[cli]\nx = 1\n", "b", false},
		"dotted sibling": {"models.hidden_models = []\n\n[cli]\nx = 1\n", "models.hidden_models = []\nmodels.default = \"b\"\n\n[cli]\nx = 1\n", "b", false},
		"a sub-table":    {"[models.grok]\ndefault = \"x\"\n", "[models.grok]\ndefault = \"x\"\n\n[models]\ndefault = \"b\"\n", "b", false},
		"a bool":         {"[cli]\nauto_update = true\n", "[cli]\nauto_update = false\n", false, false},
	} {
		got, err := setTOML([]byte(tc.in), map[bool]string{true: "cli.auto_update", false: "models.default"}[name == "a bool" || name == "unset, none"], tc.val, tc.unset)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if string(got) != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, tc.want)
		}
	}
}

// A flat key is one key with dots in its name (Kiro's "chat.defaultModel").
func TestFlatSettingKey(t *testing.T) {
	s := harness.Setting{Key: "chat.defaultModel", Flat: true}
	if p := s.Path(); len(p) != 1 || p[0] != "chat.defaultModel" {
		t.Errorf("flat path %v", p)
	}
	out, err := setJSON([]byte("{}\n"), s.Path(), "m", false, nil)
	if err != nil || !strings.Contains(string(out), `"chat.defaultModel": "m"`) {
		t.Errorf("%s %v", out, err)
	}
}

// Taking out an object's last key takes the object out too, so a set and
// an unset leave a JSON file as it was.
func TestJSONUnsetTakesOutEmptiedObject(t *testing.T) {
	in := []byte("{\n  \"a\": 1\n}\n")
	set, err := setJSON(in, []string{"tools", "approvalMode"}, "plan", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := setJSON(set, []string{"tools", "approvalMode"}, nil, true, nil)
	if err != nil || string(out) != string(in) {
		t.Errorf("got %q, %v", out, err)
	}
}
