package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/harnessfiles"
)

func testFilesDeps(t *testing.T) (harnessFilesDeps, harnessfiles.Target) {
	t.Helper()
	dir := t.TempDir()
	tg := harnessfiles.Target{Harness: "claude", Display: "Claude Code", Files: harness.Files{
		Instructions: filepath.Join(dir, "CLAUDE.md"),
		Agents:       filepath.Join(dir, "agents"),
		Settings:     filepath.Join(dir, "settings.json"), SettingsFormat: "json",
		Setting: []harness.Setting{
			{Name: "model", Key: "model", Kind: "string"},
			{Name: "permissions", Key: "permissions.defaultMode", Kind: "string", Loosens: []string{"bypassPermissions"}},
		},
	}}
	return harnessFilesDeps{
		env:         harnessfiles.Env{State: filepath.Join(dir, "state", "files.json")},
		targets:     []harnessfiles.Target{tg},
		unsupported: []string{"grok"},
		edit:        func(string) error { return nil },
	}, tg
}

func TestHarnessFilesListAndShow(t *testing.T) {
	d, tg := testFilesDeps(t)
	_ = os.WriteFile(tg.Files.Instructions, []byte("be terse\n"), 0o644)
	var out, errb strings.Builder
	if code := runHarnessFiles(d, nil, &out, &errb); code != 0 {
		t.Fatal(code, errb.String())
	}
	for _, want := range []string{"Claude Code (claude)", "9 bytes, 1 lines", "settings", "not there yet", "doesn't know the files of: grok"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
	out.Reset()
	if code := runHarnessFiles(d, []string{"show", "claude", "instructions"}, &out, &errb); code != 0 || out.String() != "be terse\n" {
		t.Errorf("show: %d %q %q", code, out.String(), errb.String())
	}
	out.Reset()
	if code := runHarnessFiles(d, []string{"--json"}, &out, &errb); code != 0 || !strings.Contains(out.String(), `"schema":"afk-harness-files/1"`) {
		t.Errorf("json: %d %s", code, out.String())
	}
	errb.Reset()
	if code := runHarnessFiles(d, []string{"show", "grok", "instructions"}, &out, &errb); code == 0 || !strings.Contains(errb.String(), "doesn't name its files") {
		t.Errorf("grok: %d %q", code, errb.String())
	}
}

func TestHarnessFilesEditNewAgentStartsFromATemplate(t *testing.T) {
	d, tg := testFilesDeps(t)
	var seen string
	d.edit = func(p string) error {
		b, _ := os.ReadFile(p)
		seen = string(b)
		return os.WriteFile(p, append(b, []byte("Review diffs.\n")...), 0o600)
	}
	var out, errb strings.Builder
	if code := runHarnessFiles(d, []string{"edit", "claude", "agent", "reviewer"}, &out, &errb); code != 0 {
		t.Fatal(code, errb.String())
	}
	if !strings.Contains(seen, "name: reviewer") {
		t.Errorf("template: %q", seen)
	}
	b, err := os.ReadFile(filepath.Join(tg.Files.Agents, "reviewer.md"))
	if err != nil || !strings.HasSuffix(string(b), "Review diffs.\n") {
		t.Errorf("%q %v", b, err)
	}
	// It is noted, so an edit made in the CLI later shows.
	r, _ := d.env.Scan(d.targets, nil)
	for _, it := range r.Harnesses[0].Items {
		if it.Kind == harnessfiles.KindAgent && (!it.Managed || it.Changed) {
			t.Errorf("%+v", it)
		}
	}
}

func TestHarnessFilesEditRefusesABrokenSettingsFile(t *testing.T) {
	d, tg := testFilesDeps(t)
	_ = os.WriteFile(tg.Files.Settings, []byte(`{"model":"opus"}`), 0o644)
	d.edit = func(p string) error { return os.WriteFile(p, []byte(`{"model":`), 0o600) }
	var out, errb strings.Builder
	if code := runHarnessFiles(d, []string{"edit", "claude", "settings"}, &out, &errb); code == 0 || !strings.Contains(errb.String(), "wouldn't parse") {
		t.Errorf("%d %q", code, errb.String())
	}
	if b, _ := os.ReadFile(tg.Files.Settings); string(b) != `{"model":"opus"}` {
		t.Errorf("changed: %s", b)
	}
}

func TestHarnessFilesEditWithNoChangeWritesNothing(t *testing.T) {
	d, tg := testFilesDeps(t)
	var out, errb strings.Builder
	if code := runHarnessFiles(d, []string{"edit", "claude", "instructions"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "No change") {
		t.Errorf("%d %q %q", code, out.String(), errb.String())
	}
	if _, err := os.Stat(tg.Files.Instructions); err == nil {
		t.Error("an empty new file was made")
	}
}

func TestHarnessFilesAdoptAndForget(t *testing.T) {
	d, tg := testFilesDeps(t)
	_ = os.WriteFile(tg.Files.Instructions, []byte("x\n"), 0o644)
	var out, errb strings.Builder
	if code := runHarnessFiles(d, []string{"adopt"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "adopted "+tg.Files.Instructions) {
		t.Fatalf("%d %q %q", code, out.String(), errb.String())
	}
	out.Reset()
	runHarnessFiles(d, []string{"adopt"}, &out, &errb)
	if !strings.Contains(out.String(), "Nothing new") {
		t.Errorf("second adopt: %q", out.String())
	}
	_ = os.WriteFile(tg.Files.Instructions, []byte("y\n"), 0o644)
	out.Reset()
	runHarnessFiles(d, nil, &out, &errb)
	if !strings.Contains(out.String(), "changed outside AFK") {
		t.Errorf("list: %s", out.String())
	}
	out.Reset()
	if code := runHarnessFiles(d, []string{"forget", "claude", "instructions"}, &out, &errb); code != 0 {
		t.Fatal(errb.String())
	}
	if b, _ := os.ReadFile(tg.Files.Instructions); string(b) != "y\n" {
		t.Error("forget changed the file")
	}
}

func TestHarnessSettingsSetWarnsAndUnsets(t *testing.T) {
	d, tg := testFilesDeps(t)
	var out, errb strings.Builder
	if code := runHarnessSettings(d, []string{"claude", "permissions", "bypassPermissions"}, &out, &errb); code != 0 {
		t.Fatal(errb.String())
	}
	if !strings.Contains(errb.String(), "warning") {
		t.Errorf("no warning: %q", errb.String())
	}
	if !strings.Contains(out.String(), "Set permissions to bypassPermissions") {
		t.Errorf("%q", out.String())
	}
	out.Reset()
	runHarnessSettings(d, []string{"claude"}, &out, &errb)
	if !strings.Contains(out.String(), "bypassPermissions") {
		t.Errorf("list: %q", out.String())
	}
	out.Reset()
	if code := runHarnessSettings(d, []string{"claude", "unset", "permissions"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "Removed permissions") {
		t.Errorf("unset: %d %q", code, out.String())
	}
	if b, _ := os.ReadFile(tg.Files.Settings); strings.Contains(string(b), "bypass") {
		t.Errorf("still there: %s", b)
	}
	errb.Reset()
	if code := runHarnessSettings(d, []string{"claude", "theme", "dark"}, &out, &errb); code == 0 || !strings.Contains(errb.String(), "model, permissions") {
		t.Errorf("unknown: %d %q", code, errb.String())
	}
	if code := runHarnessSettings(d, nil, &out, &errb); code != 2 {
		t.Errorf("no cli: %d", code)
	}
}

// The shipped modules' file declarations load and validate.
func TestShippedModulesNameTheirFiles(t *testing.T) {
	for _, n := range []string{"claude", "codex", "gemini", "opencode", "qwen"} {
		m, ok := harness.ManifestFor(n)
		if !ok || !m.Files.Known() || m.Files.Instructions == "" {
			t.Errorf("%s: %+v", n, m.Files)
		}
	}
	m, _ := harness.ManifestFor("codex")
	for _, s := range m.Files.Setting {
		if strings.Contains(s.Key, ".") {
			t.Errorf("codex %s isn't top level", s.Name)
		}
	}
}

func TestHarnessFilesEditKeepsAChangeMadeMeanwhile(t *testing.T) {
	d, tg := testFilesDeps(t)
	_ = os.WriteFile(tg.Files.Instructions, []byte("one\n"), 0o644)
	d.edit = func(p string) error {
		// The CLI rewrites the file while the editor is open.
		_ = os.WriteFile(tg.Files.Instructions, []byte("the CLI's\n"), 0o644)
		return os.WriteFile(p, []byte("mine\n"), 0o600)
	}
	var out, errb strings.Builder
	code := runHarnessFiles(d, []string{"edit", "claude", "instructions"}, &out, &errb)
	if code == 0 || !strings.Contains(errb.String(), "changed while it was open") || !strings.Contains(errb.String(), "your edit is in ") {
		t.Fatalf("%d %q", code, errb.String())
	}
	if b, _ := os.ReadFile(tg.Files.Instructions); string(b) != "the CLI's\n" {
		t.Errorf("overwritten: %q", b)
	}
	kept := strings.TrimSpace(errb.String()[strings.LastIndex(errb.String(), "your edit is in ")+len("your edit is in "):])
	if b, err := os.ReadFile(kept); err != nil || string(b) != "mine\n" {
		t.Errorf("the edit wasn't kept: %q %v", b, err)
	}
	os.Remove(kept)
}

func TestHarnessFilesEditLeavingTheTemplateMakesNothing(t *testing.T) {
	d, tg := testFilesDeps(t)
	var out, errb strings.Builder
	if code := runHarnessFiles(d, []string{"edit", "claude", "agent", "later"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "No change") {
		t.Errorf("%d %q %q", code, out.String(), errb.String())
	}
	if _, err := os.Stat(filepath.Join(tg.Files.Agents, "later.md")); err == nil {
		t.Error("an untouched template was written")
	}
}

func TestAnAgentMayBeCalledHelp(t *testing.T) {
	d, tg := testFilesDeps(t)
	p := filepath.Join(tg.Files.Agents, "help.md")
	if err := os.MkdirAll(tg.Files.Agents, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(p, []byte("helps\n"), 0o644)
	var out, errb strings.Builder
	if code := runHarnessFiles(d, []string{"show", "claude", "agent", "help"}, &out, &errb); code != 0 || out.String() != "helps\n" {
		t.Errorf("%d %q %q", code, out.String(), errb.String())
	}
	out.Reset()
	if code := runHarnessFiles(d, []string{"help"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "afk harness files") {
		t.Errorf("help: %d %q", code, out.String())
	}
}

func TestAnEditThatCantBeNotedStillSaysItWasWritten(t *testing.T) {
	d, tg := testFilesDeps(t)
	_ = os.WriteFile(tg.Files.Instructions, []byte("old\n"), 0o644)
	if err := os.MkdirAll(filepath.Dir(d.env.State), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(d.env.State, []byte("{not json"), 0o644)
	d.edit = func(p string) error { return os.WriteFile(p, []byte("new\n"), 0o600) }
	var out, errb strings.Builder
	code := runHarnessFiles(d, []string{"edit", "claude", "instructions"}, &out, &errb)
	if code == 0 || !strings.Contains(out.String(), "Wrote") || !strings.Contains(out.String(), "The old one is in") {
		t.Errorf("%d %q %q", code, out.String(), errb.String())
	}
	if b, _ := os.ReadFile(tg.Files.Instructions); string(b) != "new\n" {
		t.Errorf("file: %q", b)
	}
}
