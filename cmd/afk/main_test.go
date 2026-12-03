package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// A cancelled card from the composer goes back to the composer; afk ends
// only when asked to, or when it was started with a prompt and that
// prompt's card is cancelled.
func TestAfterCard(t *testing.T) {
	for _, c := range []struct {
		name     string
		dec      tui.Decision
		composer bool
		sessions int
		done     bool
		code     int
	}{
		{"launch", tui.Decision{Launch: true}, true, 0, false, 0},
		{"run here", tui.Decision{RunHere: true}, true, 0, false, 0},
		{"second opinion", tui.Decision{Cancelled: true, Second: true}, true, 0, false, 0},
		{"card cancelled from the composer", tui.Decision{Cancelled: true}, true, 0, false, 0},
		{"card cancelled for afk \"prompt\"", tui.Decision{Cancelled: true}, false, 0, true, 130},
		{"exit before any session", tui.Decision{Cancelled: true, Exit: true}, true, 0, true, 130},
		{"exit after a session", tui.Decision{Cancelled: true, Exit: true}, true, 2, true, 0},
		{"engine failure", tui.Decision{Err: errors.New("x")}, true, 1, true, 4},
	} {
		_, done, code := afterCard(c.dec, c.composer, c.sessions, 0)
		if done != c.done || code != c.code {
			t.Errorf("%s: done %v code %d, want %v %d", c.name, done, code, c.done, c.code)
		}
	}
	if n := resumeNote(engine.Route{Harness: "claude"}, 130); n != "back in AFK · claude session ended (exit 130)" {
		t.Error(n)
	}
}

// afk help <command> and a --help after a subcommand show the command's
// help; they are never a prompt or an unknown option.
func TestHelpArgs(t *testing.T) {
	for in, want := range map[string]string{
		"help keys":                         "keys --help",
		"keys add --help":                   "keys --help",
		"secret vault init -h":              "secret --help",
		"queue add --help":                  "queue --help",
		"help me write a parser":            "help me write a parser",
		"mcp add x npx tool --help":         "mcp add x npx tool --help",
		"mcp add --help":                    "mcp --help",
		"hooks add run.end -- tool --help":  "hooks add run.end -- tool --help",
		"race --check go test -- --help me": "race --check go test -- --help me",
		"fix the --help flag":               "fix the --help flag",
		"help keys add":                     "keys --help",
		"secrets vault init --help":         "secrets --help",
		"bench mine --help":                 "bench mine --help",
		"harness adopt --help":              "harness adopt --help",
		"mcp serve --help":                  "mcp serve --help",
	} {
		if got := strings.Join(helpArgs(strings.Fields(in)), " "); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
