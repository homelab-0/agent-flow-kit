// Package voicetest keeps the voice tests away from this computer's sound.
package voicetest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const log = ".denied"

// Deny fills dir with programs that refuse to run, under the names of the
// ones that reach a microphone, a speaker or the sound server. Put dir on
// PATH after a test's own stand-ins and before the system's folders. A
// stand-in someone forgot is then a failure, not a call to the real program.
func Deny(dir string) error {
	// The shell must treat the whole log path as a single literal.
	quoted := strings.ReplaceAll(filepath.Join(dir, log), "'", "'\\''")
	for _, name := range []string{
		"pipewire", "wireplumber", "wpctl", "pw-cat", "pw-cli", "pw-dump", "pw-link", "pw-loopback", "pw-metadata",
		"pw-mon", "pw-play", "pw-record", "pw-top", "pactl", "pacat", "paplay", "parec", "parecord", "aplay", "arecord",
		"espeak", "espeak-ng", "spd-say",
	} {
		body := fmt.Sprintf("#!/bin/sh\necho %s >> '%s'\necho 'a test tried to run %s' >&2\nexit 97\n", name, quoted, name)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			return err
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
