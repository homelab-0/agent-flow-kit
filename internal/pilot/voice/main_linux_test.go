package voice

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	// Otherwise use the same place as t.TempDir.
	deniedDir, err = os.MkdirTemp(cmp.Or(parent, os.Getenv("GOTMPDIR")), "afk-test-denied-")
	if err == nil {
		err = voicetest.Deny(deniedDir)
	}
	if err == nil {
		err = os.Setenv("PATH", deniedDir+":"+os.Getenv("PATH"))
	}
	if err == nil {
		err = voicetest.Check(deniedDir)
	}
	code := 97
	if err != nil {
		fmt.Fprintln(os.Stderr, "FAIL isolation:", err)
	} else {
		code = m.Run()
	}
	if calls := voicetest.Denied(deniedDir); len(calls) > 0 {
		fmt.Fprintln(os.Stderr, "FAIL: tests without a stand-in ran", calls)
		code = 1
	}
	os.RemoveAll(deniedDir)
	os.Exit(code)
}

// deniedDir is first on PATH in every run outside the lab.
var deniedDir string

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

// inLab checks a claim to be in the private lab against what that lab looks
// like: a bubblewrap root with its own PipeWire and no sound devices. It
// notices a claim made by accident. It is not a security boundary, does not
// look at every mount and does not replace the checks that the lab makes
// first. The lab's launcher and its guard.py are a separate change, so
// nothing in this repository sets AFK_VOICE_ISOLATED yet.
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

// Spelled out here so that a name cannot silently leave voicetest's list.
var soundPrograms = strings.Fields(`pipewire wireplumber wpctl pw-cat pw-cli pw-dump pw-link pw-loopback pw-metadata
	pw-mon pw-play pw-record pw-top pactl pacat paplay parec parecord aplay arecord espeak espeak-ng spd-say`)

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
	for _, name := range soundPrograms {
		// What a test gets that brings no stand-in of its own.
		path, f, err := pinCommand(name)
		if err != nil {
			t.Fatal(name, err)
		}
		f.Close()
		if path != deniedDir+"/"+name {
			t.Fatal("not a stand-in", path)
		}
		if body, err := os.ReadFile(path); err != nil || !bytes.HasPrefix(body, []byte("#!/bin/sh\necho "+name+" >> ")) {
			t.Fatal("not a stand-in", path, err)
		}
		var exit *exec.ExitError
		if err := exec.Command(dir + "/" + name).Run(); !errors.As(err, &exit) || exit.ExitCode() != 97 {
			t.Error(name, "was not refused:", err)
		}
	}
	if calls := voicetest.Denied(dir); !slices.Equal(calls, soundPrograms) {
		t.Error(calls)
	}
}

// TestUnusableDenials looks names up and runs only this test program. The
// folder that plays the computer's own programs holds refusing ones too.
func TestUnusableDenials(t *testing.T) {
	if lab, _, _ := self.role(); lab {
		t.Skip("the lab uses the real ones")
	}
	base, host := t.TempDir(), t.TempDir()
	if err := voicetest.Deny(host); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", host+":"+os.Getenv("PATH"))
	folder := func(name string) string {
		t.Helper()
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	// The whole test program, which must stop before the first test or pass.
	for _, tc := range []struct {
		folder, run string
		refuse      bool
	}{
		{"a:b", "TestSoundProgramsAreDenied", true},
		{"it's a folder", "TestSoundProgramsAreDenied", false},
		{"x[y]", "TestRecorderDiesWithParent", false},
	} {
		cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^"+tc.run+"$")
		// TMPDIR is unusable, so passing also needs GOTMPDIR.
		cmd.Env = append(os.Environ(), "GOTMPDIR="+folder(tc.folder), "TMPDIR="+folder("a:b"))
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		refused := errors.As(err, &exit) && exit.ExitCode() == 97 && bytes.HasPrefix(out, []byte("FAIL isolation:")) && !bytes.Contains(out, []byte("=== RUN"))
		if refused != tc.refuse || !tc.refuse && (err != nil || !bytes.Contains(out, []byte("--- PASS: "+tc.run))) {
			t.Errorf("%s in %q: %v\n%s", tc.run, tc.folder, err, out)
		}
		if left, err := os.ReadDir(folder(tc.folder)); err != nil || len(left) > 0 {
			t.Error("left behind", left, err)
		}
	}

	// Losing the execute bits is how a noexec mount looks to a search.
	dir := folder("it's private")
	if err := voicetest.Deny(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if err := voicetest.Check(dir); err != nil {
		t.Error("refused usable denials:", err)
	}
	for _, name := range soundPrograms {
		if err := os.Chmod(dir+"/"+name, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := voicetest.Check(dir); err == nil || !strings.HasPrefix(err.Error(), name+" is "+host+"/") {
			t.Error("fell through for", name, err)
		}
		if err := os.Chmod(dir+"/"+name, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if calls := voicetest.Denied(host); len(calls) > 0 {
		t.Error("ran", calls)
	}
}
