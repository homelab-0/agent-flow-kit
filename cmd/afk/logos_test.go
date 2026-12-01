package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestLogosCmd(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "WarpTerminal")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AFK_LOGOS", "")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TMUX", "")
	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("GHOSTTY_RESOURCES_DIR", "")
	var out, errb bytes.Buffer
	if code := logosCmd(nil, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	s := out.String()
	for _, want := range []string{"TERM_PROGRAM WarpTerminal", "iTerm2 inline images", "]1337;File=inline=1;", " kimi\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s[:min(len(s), 400)])
		}
	}
	if code := logosCmd([]string{"--bogus"}, &out, &errb); code != 2 {
		t.Errorf("bad flag exit %d", code)
	}
}
