package main

import (
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"testing"
)

// Every command pays for what the packages of Pilot do when afk starts, so they must do
// next to nothing. A pattern belongs in internal/pilot/later. The runtime counts the
// bytes, which are the same on a busy computer.
func TestPilotStartsWithoutWork(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.CommandContext(t.Context(), self, "-test.run=^$")
	c.Env = append(os.Environ(), "GODEBUG=inittrace=1")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^init \S+/internal/pilot/(\S+) .* (\d+) bytes`).FindAllStringSubmatch(string(out), -1) {
		seen[m[1]] = true
		if n, err := strconv.Atoi(m[2]); err != nil || n > 300_000 {
			t.Errorf("%s allocates %s bytes at start, more than 300000", m[1], m[2])
		}
	}
	if !seen["live"] || !seen["drive"] {
		t.Error("not measured:", string(out))
	}
}
