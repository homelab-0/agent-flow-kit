//go:build !windows

package instructions

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A pipe named AGENTS.md is never opened: AFK would wait on it for ever.
func TestAPipeIsNeverRead(t *testing.T) {
	rs := readers("2.1.332")
	root := project(t, map[string]string{"CLAUDE.md": "# Rules\n"})
	if err := syscall.Mkfifo(filepath.Join(root, "AGENTS.md"), 0o644); err != nil {
		t.Skip(err)
	}
	done := make(chan Status, 1)
	go func() {
		st := Scan(root, rs)
		_, _ = Plan(root, rs)
		_, _ = PlanAdopt(root, "CLAUDE.md", rs, true)
		_, _ = PlanLink(root, "CLAUDE.md", rs)
		done <- st
	}()
	select {
	case st := <-done:
		if st.Source != "" {
			t.Errorf("a pipe is the source: %q", st.Source)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("AFK is waiting on a pipe named AGENTS.md")
	}
	// Nothing is adopted into a path something else already holds.
	if plan, err := PlanAdopt(root, "CLAUDE.md", rs, true); err == nil {
		t.Errorf("adopt would replace a pipe: %+v", plan)
	}
}
