package tui

import (
	"bytes"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// A command run from a tab the composer opened starts on a clear screen,
// so its output isn't drawn over the composer's last frame. One run from
// afk status, and an editor, start where the cursor is.
func TestPausedCmdClears(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the screen isn't cleared on Windows")
	}
	for _, tc := range []struct {
		clear, noWait, want bool
	}{{true, false, true}, {false, false, false}, {true, true, false}} {
		var out bytes.Buffer
		p := &pausedCmd{c: exec.Command(os.Args[0], "-test.run=^$"), noWait: tc.noWait, clear: tc.clear}
		p.SetStdin(strings.NewReader("\n"))
		p.SetStdout(&out)
		if err := p.Run(); err != nil {
			t.Fatal(err)
		}
		if got := strings.HasPrefix(out.String(), "\x1b[H\x1b[2J"); got != tc.want {
			t.Errorf("clear=%v noWait=%v: cleared %v, want %v", tc.clear, tc.noWait, got, tc.want)
		}
	}
}

// A tab the composer opened runs its commands on a clear screen; the same
// tab under afk status doesn't.
func TestPanelRunClearsOnlyInTheComposer(t *testing.T) {
	for _, standalone := range []bool{false, true} {
		p := NewPanel(t.Context(), &fakePanel{}, NewTheme(true), TabHarnesses, "", nil)
		if standalone {
			p = p.Standalone()
		}
		if p.run("harness", "doctor", "claude") == nil {
			t.Fatal("no command")
		}
		if pc := p.paused([]string{"afk", "harness", "doctor", "claude"}, false); pc.clear == standalone {
			t.Errorf("standalone=%v: clear=%v", standalone, pc.clear)
		}
	}
}
