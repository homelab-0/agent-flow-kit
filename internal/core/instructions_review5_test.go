package core

import (
	"context"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/instructions"
)

// The explain document's row says how adopt would go, as the status
// document's does: a hand-written CLAUDE.md beside another AGENTS.md
// takes --replace.
func TestTheExplainRowSaysHowAdoptWouldGo(t *testing.T) {
	c, _ := instrCore(t, "2.1.332", map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": "# Mine\n"})
	ex, err := c.Explain(context.Background(), engine.RouteFlags{}, "fix the failing test")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := c.Instructions(context.Background(), "").Row("claude")
	if st.Fix != instructions.FixLink || st.Adopt != instructions.AdoptReplace {
		t.Fatalf("setup: claude's row is %+v", st)
	}
	for _, r := range ex.Instructions.Harnesses {
		if r.Harness == "claude" {
			if r.Fix != st.Fix || r.File != st.File || r.Adopt != st.Adopt {
				t.Errorf("explain says fix %q %q adopt %q, and afk instructions says %q %q adopt %q", r.Fix, r.File, r.Adopt, st.Fix, st.File, st.Adopt)
			}
			return
		}
	}
	t.Fatal("no row for claude in the explain document")
}
