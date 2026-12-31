//go:build lab

// The real checks. ../computer/testdata/lab.sh runs them inside a private headless Sway.
package hotkey

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/computer"
)

// These tests press keys. So nothing in this package runs with the lab tag unless it is
// in the lab's sandbox, which has none of this computer's desktop.
func init() {
	for _, path := range []string{"/run", "/dev/snd"} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) || !strings.HasPrefix(os.Getenv("SWAYSOCK"), "/tmp/rt/sway-ipc.") {
			fmt.Fprintln(os.Stderr, "FAIL: this is not the lab's sandbox. lab.sh starts these tests in it.")
			os.Exit(1)
		}
	}
}

const labConfig = `xwayland disable
output HEADLESS-1 resolution 640x480 position 0 0
exec sh -c 'echo "$WAYLAND_DISPLAY" >/tmp/own/display'
set $mod Mod4
bindsym $mod+Shift+q exec echo THEIRS >>/tmp/own/log
bindsym $mod+r mode "re size"
mode "re size" {
	bindsym $mod+r mode default
}
include more
`

// A Sway of its own, whose configuration this test changes and loads again.
func TestLabSway(t *testing.T) {
	const dir, log = "/tmp/own", "/tmp/own/log"
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Mkdir(dir, 0o700)
	write("config", labConfig)
	write("more", "bindsym Mod4+F5 nop\n")
	write("a f'k#$mod", "#!/bin/sh\necho \"$@\" >>"+log+"\n")
	program = func() (string, error) { return filepath.Join(dir, "a f'k#$mod"), nil }

	server := exec.Command("sway", "-c", dir+"/config")
	server.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "SWAYSOCK=") || strings.HasPrefix(v, "WAYLAND_DISPLAY=")
	})
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Process.Kill(); _ = server.Wait() }()
	var display []byte
	for i := 0; len(display) == 0; i++ {
		if display, _ = os.ReadFile(dir + "/display"); i > 100 {
			t.Fatal("the second Sway doesn't start")
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Setenv("WAYLAND_DISPLAY", strings.TrimSpace(string(display)))
	t.Setenv("SWAYSOCK", fmt.Sprintf("/tmp/rt/sway-ipc.%d.%d.sock", os.Getuid(), server.Process.Pid))
	c, err := computer.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	const stop, mute = "super+shift+escape", "super+f9"
	press := func(what, k string, want ...string) {
		t.Helper()
		_ = os.Remove(log)
		if err := c.Press(t.Context(), k); err != nil {
			t.Fatal(what, err)
		}
		time.Sleep(400 * time.Millisecond)
		got, _ := os.ReadFile(log)
		if lines := strings.Fields(strings.ReplaceAll(string(got), "pilot ", "")); !slices.Equal(lines, want) {
			t.Errorf("%s: %s ran %q, want %q", what, k, lines, want)
		}
	}
	sway := func(command string) {
		t.Helper()
		if out, err := exec.Command("swaymsg", command).CombinedOutput(); err != nil {
			t.Fatalf("swaymsg %s: %s", command, out)
		}
		time.Sleep(500 * time.Millisecond)
	}
	// The virtual keyboard has no F13, whose binding goes by place. Sway only has to take it.
	keys := append(actions(t), Action{Key: key(t, mute), Args: []string{"pilot", "mute"}}, Action{Key: key(t, "super+shift+1"), Args: []string{"pilot", "one"}})
	claimed := claim(t, keys...)
	press("claimed", stop, "stop")
	press("claimed", mute, "mute")
	press("by place", "super+shift+1", "one")
	press("theirs", "super+shift+q", "THEIRS")
	press("into their mode", "super+r")
	press("in their mode", stop, "stop")
	press("out of their mode", "super+r")
	for k, by := range map[string]string{"super+shift+q": "exec echo THEIRS >>/tmp/own/log", "super+f5": "nop", stop: ""} {
		if got, err := Taken(t.Context(), key(t, k)); got != by || err != nil {
			t.Errorf("%s is taken by %q, %v", k, got, err)
		}
		if by != "" {
			if _, err := Claim(t.Context(), Action{Key: key(t, "super+z"), Args: []string{"z"}}, Action{Key: key(t, k), Args: []string{"z"}}); err == nil {
				t.Errorf("%s was claimed", k)
			}
			press("refused with another key", "super+z")
		}
	}
	sway("reload")
	press("loaded again", stop, "stop")
	press("loaded again", mute, "mute")
	press("loaded again", "super+shift+q", "THEIRS")

	// As after an AFK that died: the next one has the key once, not twice.
	next := claim(t, keys[:1]...)
	press("claimed twice", stop, "stop")
	if err := next.Close(); err != nil {
		t.Error(err)
	}
	press("closed", stop)
	if err := claimed.Close(); err != nil {
		t.Error(err)
	}
	press("closed", mute)
	sway("reload")
	press("loaded after closing", stop)
	press("closed", "super+shift+q", "THEIRS")

	// The person gives the key something else to do, with the very flags that AFK uses.
	claimed = claim(t, keys...)
	write("more", "bindsym --inhibited Mod4+Shift+Escape exec echo THEIRS >>/tmp/own/log\n")
	sway("reload")
	select {
	case err := <-claimed.Lost():
		if !strings.Contains(err.Error(), "already uses Super+Shift+Escape") {
			t.Error(err)
		}
	default:
		t.Error("not told that the key is lost")
	}
	press("lost", stop, "THEIRS")
	if err := claimed.Close(); err != nil {
		t.Error(err)
	}
	press("lost and closed", stop, "THEIRS")
	press("lost and closed", mute)

	_ = server.Process.Signal(syscall.SIGSTOP)
	began := time.Now()
	_, err = Claim(t.Context(), keys[1:]...)
	if took := time.Since(began); err == nil || took > 2*time.Second {
		t.Errorf("Sway stands still: %v after %v", err, took)
	}
	_ = server.Process.Signal(syscall.SIGCONT)
}
