package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/harnessfiles"
)

func testExtDeps(t *testing.T) (extDeps, string) {
	t.Helper()
	home := t.TempDir()
	m, _ := harness.ManifestFor("claude")
	he := harness.Env{Home: home, Getenv: func(string) string { return "" }}
	d := extDeps{
		env:         harnessfiles.Env{State: filepath.Join(t.TempDir(), "state", "files.json")},
		targets:     []harnessfiles.ExtTarget{{Harness: "claude", Display: "Claude Code", Kinds: m.ExtensionsIn(he)}},
		unsupported: []string{"grok"},
		home:        home,
		cwd:         home,
		run: func(_ context.Context, _ string, argv []string) ([]byte, error) {
			if argv[2] == "list" {
				return []byte(`[{"id":"tidy@m","version":"1.0.0","scope":"user","enabled":true}]`), nil
			}
			return nil, nil
		},
	}
	return d, home
}

func TestHarnessExtensionsListAndSwitch(t *testing.T) {
	d, home := testExtDeps(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	os.MkdirAll(filepath.Dir(settings), 0o755)
	os.WriteFile(settings, []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"notify-send done"}]}]}}`), 0o644)
	os.MkdirAll(filepath.Join(home, ".claude", "commands"), 0o755)
	os.WriteFile(filepath.Join(home, ".claude", "commands", "review.md"), []byte("review"), 0o644)

	var out, errb strings.Builder
	if code := runHarnessExtensions(d, nil, &out, &errb); code != 0 {
		t.Fatal(code, errb.String())
	}
	for _, want := range []string{"Claude Code", "tidy@m", "1.0.0", "notify-send done", "review", "doesn't know the extensions of: grok"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
	// The home folder is no repository: its .claude is listed once, as user.
	if strings.Contains(out.String(), "project") {
		t.Errorf("home taken for a repository:\n%s", out.String())
	}

	out.Reset()
	if code := runHarnessExtensions(d, []string{"off", "claude", "command", "review"}, &out, &errb); code != 0 {
		t.Fatal(code, errb.String())
	}
	if !strings.Contains(out.String(), "kept in") {
		t.Errorf("%s", out.String())
	}
	out.Reset()
	runHarnessExtensions(d, []string{"claude", "--json"}, &out, &errb)
	if !strings.Contains(out.String(), `"schema": "afk-harness-extensions/1"`) || !strings.Contains(out.String(), `"off_since"`) {
		t.Errorf("%s", out.String())
	}
	out.Reset()
	if code := runHarnessExtensions(d, []string{"on", "claude", "command", "review"}, &out, &errb); code != 0 {
		t.Fatal(code, errb.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "commands", "review.md")); err != nil {
		t.Error("not put back")
	}
	out.Reset()
	if code := runHarnessExtensions(d, []string{"off", "claude", "plugin", "tidy@m"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "claude plugin disable tidy@m --scope user") {
		t.Errorf("%d %s %s", code, out.String(), errb.String())
	}
}

func TestHarnessExtensionsRefusals(t *testing.T) {
	d, _ := testExtDeps(t)
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"grok"}, 1, "doesn't know its extensions"},
		{[]string{"nosuch"}, 1, "isn't an installed CLI"},
		{[]string{"off", "claude", "hook"}, 2, "needs <cli> <kind> <name>"},
		{[]string{"off", "claude", "hook", "nope"}, 1, "no hook called nope"},
		{[]string{"--scope", "everywhere"}, 2, "user, project or local"},
		{[]string{"--repo", "/does/not/exist"}, 1, "not a folder"},
		{[]string{"--bogus"}, 2, "unknown option"},
	} {
		var out, errb strings.Builder
		if code := runHarnessExtensions(d, c.args, &out, &errb); code != c.code || !strings.Contains(errb.String(), c.want) {
			t.Errorf("%v: %d %q", c.args, code, errb.String())
		}
	}
}

func TestClipCommand(t *testing.T) {
	if got := clipCommand("a\n  b", 80); got != "a b" {
		t.Errorf("%q", got)
	}
	if got := clipCommand(strings.Repeat("x", 100), 10); got != strings.Repeat("x", 9)+"…" {
		t.Errorf("%q", got)
	}
}
