package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

// migrateState moves the state folders an older AFK kept into the one
// state folder, and says what it moved. It runs before any command, so
// nothing reads state from the old places. A move that fails part way
// leaves the rest where it was, says so, and is tried again next time.
func migrateState(home string, getenv func(string) string, stderr io.Writer) {
	moved := statedir.Migrate(home, getenv)
	if len(moved) == 0 {
		return
	}
	dst := statedir.Dir(home, getenv)
	for _, m := range moved {
		if m.Entries > 0 {
			fmt.Fprintf(stderr, "afk: moved AFK's state from %s into %s (one state folder from now on)\n", m.From, dst)
		}
		if len(m.Kept) > 0 {
			fmt.Fprintf(stderr, "afk: %s already had %s, so the older copies are kept beside them: %s\n", dst, plural1(len(m.Kept), "that file", "those files"), strings.Join(m.Kept, ", "))
		}
		if m.Postponed {
			fmt.Fprintf(stderr, "afk: some of %s was written moments ago (an older afk may still be running), so it stays there for now and moves on a later start\n", m.From)
		}
		if m.Err != nil {
			fmt.Fprintf(stderr, "afk: warning: some of %s couldn't be moved and is still there (AFK tries again next time): %v\n", m.From, m.Err)
		}
	}
}
