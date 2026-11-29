package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestHooksCommandWords(t *testing.T) {
	for argv, want := range map[string]bool{
		"hooks":                       true,
		"hooks --json":                true,
		"hooks test run.end":          true,
		"hooks remove 2":              true,
		"hooks add run.end -- echo x": true,
		"hooks are broken in my app":  false,
		"hooks test everything":       false,
		"hooks add run.end echo x":    false,
	} {
		if got := isHooksCommand(strings.Fields(argv)); got != want {
			t.Errorf("%q: %v", argv, got)
		}
	}
}

func TestHooksAddListRemove(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	var out, errb bytes.Buffer
	if code := hooksCmd([]string{"add", "run.end", "--", "notify-send", "AFK", "{cli} done"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	out.Reset()
	if code := hooksCmd(nil, &out, &errb); code != 0 || !strings.Contains(out.String(), `1  on run.end             run notify-send AFK "{cli} done"`) {
		t.Fatalf("%d %q", code, out.String())
	}
	out.Reset()
	if code := hooksCmd([]string{"test", "run.start"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "no hook is for run.start") {
		t.Fatalf("%d %q", code, out.String())
	}
	if code := hooksCmd([]string{"remove", "1"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	out.Reset()
	hooksCmd(nil, &out, &errb)
	if !strings.Contains(out.String(), "No hooks") {
		t.Fatalf("%q", out.String())
	}
}
