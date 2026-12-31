//go:build unix

package hotkey

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var oddNames = []string{"afk", "a fk", `a'f"k`, "a#k", "a,f;k", "$mod$HOME", "é日", "{{1+1}}", `a\\101k`, "`id`", "%s[x]==]", "-n&|<>*?~!"}

// The link on PATH is used only if it leads to this program.
func TestLasting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "afk-1.2")
	link := filepath.Join(dir, "bin", "afk-1.2")
	_ = os.Mkdir(filepath.Dir(link), 0o700)
	_ = os.WriteFile(path, nil, 0o700)
	t.Setenv("PATH", filepath.Dir(link))
	if got := lasting(path); got != path {
		t.Error("without a link:", got)
	}
	_ = os.Symlink(path, link)
	if got := lasting(path); got != link {
		t.Error("with a link:", got)
	}
	_ = os.Remove(link)
	_ = os.WriteFile(link, nil, 0o700)
	if got := lasting(path); got != path {
		t.Error("another program:", got)
	}
}

// Whatever AFK's path has in it, the shell starts that program with these arguments.
func TestCommand(t *testing.T) {
	for _, name := range oddNames {
		dir := filepath.Join(t.TempDir(), name)
		_ = os.Mkdir(dir, 0o700)
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s|' \"$0\" \"$@\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		line, err := command(path, []string{"pilot", "it's $1", ""})
		if err != nil || strings.ContainsAny(line, "#$,;{}[]") {
			t.Errorf("%q becomes %s, %v", name, line, err)
		}
		for _, shell := range []string{"sh", "bash"} {
			if _, err := exec.LookPath(shell); err != nil {
				continue
			}
			out, err := exec.Command(shell, "-c", line).CombinedOutput()
			if want := path + "|pilot|it's $1||"; string(out) != want || err != nil {
				t.Errorf("%s ran %q for %q: %v", shell, out, want, err)
			}
		}
	}
	for _, path := range []string{"/a\nb", "/a\x7f"} {
		if _, err := command(path, []string{"x"}); err == nil {
			t.Errorf("%q is taken", path)
		}
	}
	if _, err := command("/afk", nil); err == nil {
		t.Error("nothing to run is taken")
	}
}
