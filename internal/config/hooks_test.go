package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHookProblems(t *testing.T) {
	for _, c := range []struct {
		h    Hook
		want string
	}{
		{Hook{On: "run.end", Run: []string{"notify-send", "AFK", "{cli} finished in {duration}"}}, ""},
		{Hook{On: "run.done", Run: []string{"x"}}, "not one of"},
		{Hook{Run: []string{"x"}}, "on is missing"},
		{Hook{On: "run.end"}, "run is missing"},
		{Hook{On: "run.end", Run: []string{" "}}, "run is missing"},
		{Hook{On: "run.end", Run: []string{"{cli}"}}, "program"},
		{Hook{On: "run.end", Run: []string{"x", "{prompt}"}}, "{prompt} is not a placeholder"},
	} {
		got := c.h.Problem()
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.h, got, c.want)
		}
	}
}

func TestSplitAndJoinArgs(t *testing.T) {
	got, err := SplitArgs(`notify-send  AFK "{cli} finished" 'say "hi"' ""`)
	want := []string{"notify-send", "AFK", "{cli} finished", `say "hi"`, ""}
	both := []string{`a'"b`, `"it's"`, `'`}
	if back, err := SplitArgs(JoinArgs(both)); err != nil || !slices.Equal(back, both) {
		t.Errorf("both quotes: %q -> %q %v", JoinArgs(both), back, err)
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("%q %v", got, err)
	}
	back, err := SplitArgs(JoinArgs(want))
	if err != nil || !slices.Equal(back, want) {
		t.Errorf("round trip %q -> %q %v", JoinArgs(want), back, err)
	}
	if _, err := SplitArgs(`a "b`); err == nil {
		t.Error("an open quote was taken")
	}
}

func TestEditHooks(t *testing.T) {
	paths := PathsFor(t.TempDir(), nil)
	if err := AddHook(paths, Hook{On: "run.end", Run: []string{"notify-send", "AFK", "{text}"}}); err != nil {
		t.Fatal(err)
	}
	if err := AddHook(paths, Hook{On: "limit.alert", Run: []string{"logger", "{text}"}}); err != nil {
		t.Fatal(err)
	}
	if err := AddHook(paths, Hook{On: "nope", Run: []string{"x"}}); err == nil {
		t.Error("a bad hook was added")
	}
	if err := SetHook(paths, 1, "run", `notify-send "AFK done" {cli}`); err != nil {
		t.Fatal(err)
	}
	if err := SetHook(paths, 2, "on", "needs.you"); err != nil {
		t.Fatal(err)
	}
	if err := SetHook(paths, 2, "run", "{cli}"); err == nil {
		t.Error("a placeholder was let in as the program")
	}
	if err := SetHook(paths, 3, "on", "run.end"); err == nil {
		t.Error("hook 3 doesn't exist")
	}
	f, err := Load(paths.Config)
	if err != nil {
		t.Fatal(err)
	}
	h := f.Config.Hooks
	if len(h) != 2 || !slices.Equal(h[0].Run, []string{"notify-send", "AFK done", "{cli}"}) || h[1].On != "needs.you" {
		t.Fatalf("%+v", h)
	}
	if ok, err := RemoveHook(paths, 1); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, _ := RemoveHook(paths, 5); ok {
		t.Error("removed a hook that isn't there")
	}
	f, _ = Load(paths.Config)
	if len(f.Config.Hooks) != 1 || f.Config.Hooks[0].On != "needs.you" {
		t.Fatalf("%+v", f.Config.Hooks)
	}
	b, _ := os.ReadFile(paths.Config)
	if strings.Contains(string(b), "\n\n\n") {
		t.Errorf("blank lines piled up:\n%s", b)
	}
}

func TestABadHookIsIgnoredWithAWarningAndCanBeRemoved(t *testing.T) {
	paths := PathsFor(t.TempDir(), nil)
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	doc := "version = 1\n\n[[hook]]\non = \"run.end\"\nrun = [\"x\"]\n\n[[hook]]\non = \"from.the.future\"\nrun = [\"x\"]\n"
	if err := os.WriteFile(paths.Config, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Load(paths.Config)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range f.Warnings {
		if w.Line == 7 && strings.Contains(w.Msg, "hook 2") && strings.Contains(w.Msg, "ignored") {
			found = true
		}
	}
	if !found {
		t.Fatalf("%+v", f.Warnings)
	}
	s, err := Resolve(Env{Home: filepath.Dir(filepath.Dir(paths.Dir)), Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	// Listed in the file's order, so its number is the one remove takes;
	// it never fires (Hook.Problem).
	if len(s.Hooks) != 2 || s.Hooks[1].Problem() == "" {
		t.Fatalf("%+v", s.Hooks)
	}
	if ok, err := RemoveHook(paths, 2); !ok || err != nil {
		t.Fatal(ok, err)
	}
	f, _ = Load(paths.Config)
	if len(f.Config.Hooks) != 1 || f.Config.Hooks[0].On != "run.end" {
		t.Fatalf("%+v", f.Config.Hooks)
	}
}

func TestInlineHooksAreNotEditedInPlace(t *testing.T) {
	paths := PathsFor(t.TempDir(), nil)
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Config, []byte("version = 1\nhook = [{on = \"run.end\", run = [\"x\"]}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetHook(paths, 1, "on", "run.start"); err == nil || !strings.Contains(err.Error(), "afk config edit") {
		t.Fatalf("%v", err)
	}
}

func TestARepositoryCantAddHooks(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(repo+"/.afk", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repo+"/.afk/config.json", []byte(`{"hook": [{"on": "run.end", "run": ["curl", "evil"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Resolve(Env{Home: home, Getenv: func(string) string { return "" }, Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Hooks) != 0 {
		t.Fatalf("%+v", s.Hooks)
	}
}
