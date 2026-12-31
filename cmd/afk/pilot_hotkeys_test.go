package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/hotkey"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

func TestPilotHotkeySettings(t *testing.T) {
	c := panelCore(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c.Getenv = os.Getenv
	path := config.PathsFor(c.Home, c.Getenv).Config
	file := "version = 1\n\n# mine\n[pilot]\nstop_key = \"\" # stop\ntalk_key = \"\"\n\n[route]\nprefer = \"cheap\"\n"
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(file), 0o600)); err != nil {
		t.Fatal(err)
	}
	want := func(what, old, new string) {
		t.Helper()
		file = strings.Replace(file, old, new, 1)
		if b, err := os.ReadFile(path); err != nil || string(b) != file {
			t.Fatalf("%s: %v, got\n%s", what, err, b)
		}
	}
	s, ctx := newPanelSource(c, ""), context.Background()
	msg, _ := s.ConfigSet(ctx, tui.PilotStopHotkey, "shift+Super+Escape")
	want(msg, `stop_key = ""`, `stop_key = "super+shift+escape"`)
	for _, bad := range []string{"nonsense", "a", "shift+a", "super+!", "ctrl+c", "alt+f4", "super+l", "super+super+a", "super+\x1b", "shift+super+escape"} {
		if configCmd([]string{"set", tui.PilotTalkHotkey, bad}, io.Discard, io.Discard) != 1 {
			t.Errorf("%q was saved", bad)
		}
	}
	want("a bad key", "", "")
	configCmd([]string{"set", tui.PilotTalkHotkey, "F9"}, io.Discard, io.Discard)
	want("f9", `talk_key = ""`, `talk_key = "f9"`)
	v, err := s.Config(ctx)
	if e := v.Edit[tui.PilotStopHotkey]; err != nil || e.Record.Other != "f9" || e.Remove != tui.PilotStopHotkey {
		t.Fatal("the row can't record or clear a key", err)
	}
	msg, _ = s.ConfigRemove(ctx, tui.PilotStopHotkey)
	want(msg, `"super+shift+escape"`, `""`)
	pilotRows("linux", config.Pilot{StopKey: "banana"}, func(k, val string) {
		if k == tui.PilotStopHotkey && val != `"banana" is not a key AFK can use` {
			t.Error("a bad key is shown as", val)
		}
	}, v.Edit)
	if e := v.Edit[tui.PilotStopHotkey]; e.Remove == "" || e.Record.Key != "" {
		t.Error("a bad key can't be cleared, or counts as set")
	}
	for system, n := range map[string]int{"linux": 4, "windows": 0, "darwin": 0} {
		edit := map[string]tui.ConfigEdit{}
		pilotRows(system, config.Pilot{}, func(string, string) {}, edit)
		for key := range edit {
			if webLock(key, "Routing", tui.ConfigEdit{}) == "" || len(edit) != n {
				t.Errorf("%s: %d rows, or a browser can change %s", system, len(edit), key)
			}
		}
	}
}

// Only a person without a Stop key is asked, and only where the desktop can have keys.
func TestPilotFirstKey(t *testing.T) {
	free := func(context.Context, hotkey.Key) (string, error) { return "", nil }
	none := func(context.Context, hotkey.Key) (string, error) { return "", hotkey.ErrUnknown }
	for name, c := range map[string]struct {
		file, pressed string
		taken         func(context.Context, hotkey.Key) (string, error)
		err           error
		asks          bool
		want, saved   string
	}{
		"chosen":        {"# mine\n", "super+shift+escape", free, nil, true, "super+shift+escape", "# mine\n[pilot]\nstop_key = \"super+shift+escape\"\n"},
		"esc":           {"# mine\n", "", free, nil, true, "", "# mine\n"},
		"ctrl+c":        {"# mine\n", "", free, tea.ErrInterrupted, true, "", "# mine\n"},
		"there is one":  {"[pilot]\nstop_key = \"f9\"\n", "f8", nil, nil, false, "f9", "[pilot]\nstop_key = \"f9\"\n"},
		"a bad one":     {"[pilot]\nstop_key = \"banana\"\n", "f8", free, nil, true, "f8", "[pilot]\nstop_key = \"f8\"\n"},
		"bad, then esc": {"[pilot]\nstop_key = \"banana\"\n", "", free, nil, true, "banana", "[pilot]\nstop_key = \"banana\"\n"},
		"no such thing": {"# mine\n", "f8", none, nil, false, "", "# mine\n"},
	} {
		dir, asked := t.TempDir(), false
		paths := config.PathsFor(dir, func(k string) string { return map[string]string{"XDG_CONFIG_HOME": dir}[k] })
		if err := errors.Join(os.MkdirAll(filepath.Dir(paths.Config), 0o700), os.WriteFile(paths.Config, []byte(c.file), 0o600)); err != nil {
			t.Fatal(err)
		}
		var said string
		if c.pressed == "" {
			said = "nothing was changed. This terminal didn't report them: type it"
		}
		set, note, err := pilotFirstKey(t.Context(), paths, c.taken, func(_ context.Context, r tui.KeyRecord, _ tui.Theme, _ ...tea.ProgramOption) (string, string, error) {
			asked = strings.Contains(r.Intro, "choose the key that stops it") && r.Title == "Stop Pilot" && r.Key == "" &&
				strings.Contains(r.Intro, "banana") == strings.Contains(c.file, "banana")
			return c.pressed, said, c.err
		})
		b, _ := os.ReadFile(paths.Config)
		if esc := c.asks && c.pressed == "" && err == nil; esc != (note == "This terminal didn't report them: type it.") || !esc && note != "" {
			t.Errorf("%s: note %q", name, note)
		}
		if err != c.err || asked != c.asks || set.StopKey != c.want || strings.ReplaceAll(string(b), "\n\n", "\n") != c.saved {
			t.Errorf("%s: %v, asked %v, %q, saved %q", name, err, asked, set.StopKey, b)
		}
	}
	// A key that is set costs no question to the desktop, and one that can't be saved still counts.
	dir := t.TempDir()
	paths := config.PathsFor(dir, func(k string) string { return map[string]string{"XDG_CONFIG_HOME": dir}[k] })
	record := func(context.Context, tui.KeyRecord, tui.Theme, ...tea.ProgramOption) (string, string, error) {
		// A file where the folder of the settings should be fails for root too.
		return "f8", "", errors.Join(os.RemoveAll(filepath.Dir(paths.Config)), os.WriteFile(filepath.Dir(paths.Config), nil, 0o600))
	}
	if set, note, err := pilotFirstKey(t.Context(), paths, free, record); err != nil || set.StopKey != "f8" || !strings.HasPrefix(note, "AFK couldn't save F8, so it will ask again next time: ") {
		t.Error(set.StopKey, note, err)
	}
	for _, system := range []string{"linux", "windows"} {
		stop, talk := pilotSuggestions(system)
		for _, s := range slices.Concat(stop, talk) {
			if k, err := hotkey.Parse(s); err != nil || k.String() != s || slices.Contains(talk, stop[0]) {
				t.Error(system, s, err)
			}
		}
	}
}
