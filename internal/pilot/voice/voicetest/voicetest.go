// Package voicetest keeps the voice tests away from this computer's sound.
package voicetest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const log = ".denied"

// The programs that reach a microphone, a speaker or the sound server.
var programs = []string{
	"pipewire", "wireplumber", "wpctl", "pw-cat", "pw-cli", "pw-dump", "pw-link", "pw-loopback", "pw-metadata",
	"pw-mon", "pw-play", "pw-record", "pw-top", "pactl", "pacat", "paplay", "parec", "parecord", "aplay", "arecord",
	"espeak", "espeak-ng", "spd-say",
}

// Deny fills dir with programs that refuse to run, under the names of the
// ones that reach a microphone, a speaker or the sound server. Put dir on
// PATH after a test's own stand-ins and before the system's folders, then
// call Check. A stand-in someone forgot is then a failure, not a call to the
// real program.
func Deny(dir string) error {
	// The shell must treat the whole log path as a single literal.
	quoted := strings.ReplaceAll(filepath.Join(dir, log), "'", "'\\''")
	for _, name := range programs {
		body := fmt.Sprintf("#!/bin/sh\necho %s >> '%s'\necho 'a test tried to run %s' >&2\nexit 97\n", name, quoted, name)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// Check fails unless PATH leads to exactly these stand-ins, given by path,
// and to dir's refusing program for every other name that Deny covers. PATH
// skips a folder with a colon in its name or on a noexec mount without a
// word, and the search goes on to the real programs. Check only looks names
// up, so call it before anything can run.
func Check(dir string, standIns ...string) error {
	want := map[string]string{}
	for _, name := range programs {
		want[name] = dir + "/" + name
	}
	for _, path := range standIns {
		want[filepath.Base(path)] = path
	}
	for name, path := range want {
		found, err := exec.LookPath(name)
		if err != nil {
			return fmt.Errorf("no usable stand-in for %s: %w", name, err)
		}
		expected, err := os.Stat(path)
		if err != nil {
			return err
		}
		if got, err := os.Stat(found); err != nil || !os.SameFile(got, expected) {
			return fmt.Errorf("%s is %s, not the stand-in %s", name, found, path)
		}
	}
	return nil
}

// Denied names the programs that were called in dir. Any is a failure, also
// when the test itself passed.
func Denied(dir string) []string {
	calls, _ := os.ReadFile(filepath.Join(dir, log))
	return strings.Fields(string(calls))
}
