package harness

import (
	"context"
	"testing"
)

// CodexLogin's own comment: "A command that couldn't start, or was
// stopped, gave none." A `codex login status` that was killed by a signal
// (a crash, the OOM killer, a session being shut down) comes back as an
// *exec.ExitError like any non-zero exit, and is taken for Codex having
// answered that it is signed in with neither kind. StatusSignIn, next to
// it, asks for exit.ExitCode() > 0.
func TestACodexKilledByASignalGaveNoAnswer(t *testing.T) {
	for _, script := range []string{
		"#!/bin/sh\nkill -9 $$\n",
		"#!/bin/sh\necho 'Logged in using' ; kill -TERM $$\n",
		// It had said how it is signed in, and was killed all the same.
		"#!/bin/sh\necho 'Logged in using ChatGPT' ; kill -9 $$\n",
		"#!/bin/sh\necho 'Not logged in' ; kill -TERM $$\n",
	} {
		mode, answered := CodexLogin(context.Background(), codexStub(t, script))
		if answered {
			t.Errorf("%q: a codex stopped by a signal counts as an answer (mode %q)", script, mode)
		}
	}
}
