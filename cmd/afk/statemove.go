package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

// migrateState moves the state folders an older AFK kept into the one
// state folder, and says what it moved. It runs before any command, so
// nothing reads state from the old places. A move that fails part way
// leaves the rest where it was, says so, and is tried again next time.
//
// With AFK_STATE_DIR set nothing moves on its own: the first time the
// folder it names is used, AFK says where your state still is and how to
// move it in (afk state move).
func migrateState(home string, getenv func(string) string, stderr io.Writer) {
	if statedir.Custom(home, getenv) {
		// Said once per state folder: a mark in it remembers.
		dst := statedir.Dir(home, getenv)
		mark := filepath.Join(dst, hintMark)
		if _, err := os.Stat(mark); err == nil {
			return
		}
		if w := statedir.Waiting(home, getenv); len(w) > 0 {
			fmt.Fprintf(stderr, "afk: AFK_STATE_DIR is %s; your state stays in %s (afk state shows it, afk state move brings it here)\n", dst, strings.Join(w, ", "))
			if os.MkdirAll(dst, 0o700) == nil {
				_ = os.WriteFile(mark, nil, 0o600)
			}
		}
		return
	}
	reportMoved(statedir.Migrate(home, getenv), statedir.Dir(home, getenv), false, stderr)
}

// reportMoved says what a move did; asked is afk state move, which isn't
// tried again on its own.
func reportMoved(moved []statedir.Moved, dst string, asked bool, stderr io.Writer) {
	later, again := "moves on a later start", "AFK tries again next time"
	if asked {
		later, again = "run afk state move again in a few minutes", "run afk state move again"
	}
	for _, m := range moved {
		if m.Entries > 0 {
			fmt.Fprintf(stderr, "afk: moved AFK's state from %s into %s (one state folder from now on)\n", m.From, dst)
		}
		if len(m.Kept) > 0 {
			fmt.Fprintf(stderr, "afk: %s already had %s, so the older copies are kept beside them: %s\n", dst, plural1(len(m.Kept), "that file", "those files"), strings.Join(m.Kept, ", "))
		}
		if m.Postponed {
			fmt.Fprintf(stderr, "afk: some of %s was written moments ago (an older afk may still be running), so it stays there for now (%s)\n", m.From, later)
		}
		if m.Err != nil {
			fmt.Fprintf(stderr, "afk: warning: some of %s couldn't be moved and is still there (%s): %v\n", m.From, again, m.Err)
		}
	}
}

const stateUsage = `afk state: where AFK keeps its state

  afk state            the state folder, and any older one that still holds state
  afk state move       move that state into the state folder

AFK keeps run records, background runs, sign-in answers and the like in
one folder: AFK_STATE_DIR when set, else $XDG_STATE_HOME/afk, else
~/.local/state/afk. It moves an older AFK's folders there on its own,
except while AFK_STATE_DIR is set: a folder of your choosing starts
empty, so a scratch one never takes your state with it. afk state move
moves it in when you mean to.
`

// hintMark marks a state folder whose waiting state AFK has told you of.
const hintMark = ".state-hint-shown"

// isStateCommand is "afk state" alone or with one of its commands and
// nothing after it. A prompt that starts with "state" and goes on stays
// a prompt.
func isStateCommand(argv []string) bool {
	if len(argv) == 0 || argv[0] != "state" {
		return false
	}
	return len(argv) == 1 || (len(argv) == 2 && slices.Contains([]string{"move", "help", "-h", "--help"}, argv[1]))
}

func stateCmd(home string, getenv func(string) string, argv []string, stdout, stderr io.Writer) int {
	dst := statedir.Dir(home, getenv)
	switch {
	case len(argv) == 0:
		fmt.Fprintf(stdout, "state folder: %s\n", dst)
		if w := statedir.Waiting(home, getenv); len(w) > 0 {
			fmt.Fprintf(stdout, "still holding state: %s\nafk state move moves it into the state folder.\n", strings.Join(w, ", "))
		}
		return 0
	case argv[0] == "-h" || argv[0] == "--help" || argv[0] == "help":
		fmt.Fprint(stdout, stateUsage)
		return 0
	case argv[0] == "move" && len(argv) == 1:
		w := statedir.Waiting(home, getenv)
		if len(w) == 0 {
			fmt.Fprintf(stdout, "Nothing to move: all of AFK's state is in %s.\n", dst)
			return 0
		}
		moved := statedir.MoveHere(home, getenv)
		reportMoved(moved, dst, true, stdout)
		for _, m := range moved {
			if m.Err != nil || m.Postponed {
				return 1
			}
		}
		return 0
	}
	fmt.Fprintf(stderr, "afk state: unknown command %q\n%s", strings.Join(argv, " "), stateUsage)
	return 2
}
