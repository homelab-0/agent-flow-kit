package harness

import (
	"strings"
	"testing"
)

// A CLI asked for its plan, models or usage never gets the terminal tab's
// pane identity: Claude Code runs its SessionStart hooks even then.
func TestQuietEnvDropsThePaneIdentity(t *testing.T) {
	t.Setenv("ORCA_PANE_KEY", "tab-1")
	t.Setenv("ORCA_AGENT_HOOK_PORT", "4444")
	t.Setenv("ORCA_TERMINAL_ID", "term-9")
	env := QuietEnv()
	kept := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "ORCA_PANE_KEY=") || strings.HasPrefix(kv, "ORCA_AGENT_HOOK_") {
			t.Errorf("QuietEnv kept %s", kv)
		}
		kept = kept || kv == "ORCA_TERMINAL_ID=term-9"
	}
	if !kept {
		t.Error("QuietEnv dropped an unrelated variable")
	}
}
