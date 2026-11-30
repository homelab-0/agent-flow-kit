package main

import (
	"os"
	"testing"
)

// The tests make repositories of their own and run git in them. A
// GIT_DIR, GIT_WORK_TREE or GIT_INDEX_FILE in the environment they are
// run from (inside a git hook, say) would send every one of those
// commands, and the ones AFK itself runs, to the caller's repository.
func TestMain(m *testing.M) {
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"} {
		os.Unsetenv(k)
	}
	// A state folder you set for yourself is never written by a test.
	os.Unsetenv("AFK_STATE_DIR")
	os.Exit(m.Run())
}
