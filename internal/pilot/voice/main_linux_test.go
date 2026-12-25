package voice

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice/voicetest"
)

// Only the private lab may run the real sound programs. Everything else gets
// ones that refuse, and a variable that claims more than is true ends the run.
func TestMain(m *testing.M) {
	lab, parent, err := self.role()
	if err != nil {
		fmt.Fprintln(os.Stderr, "FAIL isolation:", err)
		os.Exit(97)
	}
	if lab {
		os.Exit(m.Run())
	}
	// A helper is killed and cannot clean up, so it uses its parent's folder.
	dir, err := os.MkdirTemp(parent, "afk-test-denied-")
	if err == nil {
		err = voicetest.Deny(dir)
	}
	if err != nil {
		panic(err)
	}
	os.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	code := m.Run()
	if calls := voicetest.Denied(dir); len(calls) > 0 {
		fmt.Fprintln(os.Stderr, "FAIL: tests without a stand-in ran", calls)
		code = 1
	}
	os.RemoveAll(dir)
	os.Exit(code)
}

// process is what a test process can find out about itself.
type process struct {
	parent int
	env    func(string) (string, bool)
	read   func(string) ([]byte, error)
	link   func(string) (string, error)
	lstat  func(string) (fs.FileInfo, error)
}

var self = process{os.Getppid(), os.LookupEnv, os.ReadFile, os.Readlink, os.Lstat}

// role says whether this process is in the private lab, or else which folder
// it got as the helper of TestRecorderDiesWithParent. Neither variable is
// believed by itself.
func (p process) role() (lab bool, parent string, err error) {
	mark, lab := p.env("AFK_VOICE_ISOLATED")
	parent, helper := p.env("AFK_TEST_VOICE_PARENT")
	switch {
	case lab && helper:
		err = errors.New("both a lab and a helper")
	case lab && mark != "1":
		err = fmt.Errorf("AFK_VOICE_ISOLATED is %q", mark)
	case lab:
		err = p.inLab()
	case helper && !filepath.IsAbs(parent):
		err = fmt.Errorf("AFK_TEST_VOICE_PARENT is %q", parent)
	case helper:
		// Only this program starts helpers.
		var own, starter string
		if own, err = p.link("/proc/self/exe"); err == nil {
			starter, err = p.link(fmt.Sprintf("/proc/%d/exe", p.parent))
		}
		if err == nil && (own == "" || own != starter) {
			err = errors.New("a helper that these tests did not start")
		}
	}
	if err != nil {
		return false, "", err
	}
	return lab, parent, nil
}

// inLab looks for the sandbox of the private lab, a bubblewrap root with its
// own PipeWire and no sound devices. It does not replace the checks that the lab
// itself makes first, in guard.py. It only notices that these tests were
// started without the lab.
func (p process) inLab() error {
	if first, err := p.read("/proc/1/comm"); err != nil || string(first) != "bwrap\n" {
		return fmt.Errorf("not started by the private lab: process 1 is %q, %v", first, err)
	}
	table, err := p.read("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	mounts := map[string]string{} // type, folder shown, and ro or rw
	for line := range strings.Lines(string(table)) {
		left, right, _ := strings.Cut(line, " - ")
		f, kind := strings.Fields(left), strings.Fields(right)
		if len(f) < 6 || len(kind) == 0 {
			return fmt.Errorf("unreadable mount %q", line)
		}
		mode, _, _ := strings.Cut(f[5], ",")
		// The runtime folder with PipeWire's socket is below /tmp.
		if mounts[f[4]] != "" || strings.HasPrefix(f[4], "/tmp/") {
			return fmt.Errorf("unexpected mount %s", f[4])
		}
		mounts[f[4]] = kind[0] + " " + f[3] + " " + mode
	}
	for point, want := range map[string]string{"/": "tmpfs /newroot ro", "/proc": "proc / rw", "/dev": "tmpfs / rw", "/tmp": "tmpfs / rw"} {
		if mounts[point] != want {
			return fmt.Errorf("%s is %q", point, mounts[point])
		}
	}
	if !strings.HasSuffix(mounts["/guard.py"], " ro") {
		return errors.New("guard.py is not mounted")
	}
	if _, err := p.lstat("/dev/snd"); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("sound devices may be visible: %v", err)
	}
	for name, want := range map[string]string{"PATH": "/usr/bin", "HOME": "/tmp/home", "XDG_RUNTIME_DIR": "/tmp/rt"} {
		if got, _ := p.env(name); got != want {
			return fmt.Errorf("%s is %q", name, got)
		}
	}
	for _, name := range []string{"PIPEWIRE_REMOTE", "PIPEWIRE_RUNTIME_DIR", "PULSE_SERVER", "PULSE_RUNTIME_PATH"} {
		if _, set := p.env(name); set {
			return fmt.Errorf("%s is set", name)
		}
	}
	return nil
}

func TestSoundProgramsAreDenied(t *testing.T) {
	if lab, _, _ := self.role(); lab {
		t.Skip("the lab uses the real ones")
	}
	dir := filepath.Join(t.TempDir(), "test's own denials")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := voicetest.Deny(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pw-dump", "pw-record"} {
		// What a test gets that brings no stand-in of its own.
		path, f, err := pinCommand(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		if body, err := os.ReadFile(path); err != nil || string(body[:9]) != "#!/bin/sh" {
			t.Fatal("not a stand-in", path, err)
		}
		if err := exec.Command(dir + "/" + name).Run(); err == nil {
			t.Error(name, "succeeded")
		}
	}
	if calls := voicetest.Denied(dir); len(calls) != 2 || calls[0] != "pw-dump" {
		t.Error(calls)
	}
}
