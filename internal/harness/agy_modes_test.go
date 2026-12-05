package harness

import (
	"slices"
	"strings"
	"testing"
)

// agy -p with no --mode wrote files (nobody to ask), and --mode plan
// wrote a plan instead of answering. One-shot ask and read-only run with
// toolPermission strict; edits and auto keep agy's own modes.
func TestAgyOneShotModes(t *testing.T) {
	m, ok := ManifestFor("agy")
	if !ok {
		t.Fatal("no agy manifest")
	}
	for _, req := range []string{"read-only", "ask"} {
		flags, mode, _, ok := m.ModeFlags(req, true)
		if !ok || mode != "read-only" || !slices.Contains(flags, "--settings") || !strings.Contains(strings.Join(flags, " "), `"toolPermission":"strict"`) || slices.Contains(flags, "plan") {
			t.Errorf("%s: %v %s %v", req, flags, mode, ok)
		}
	}
	if _, _, note, _ := m.ModeFlags("ask", true); !strings.Contains(note, "can't read your files") {
		t.Errorf("one-shot ask doesn't say agy can't read files: %q", note)
	}
	if flags, mode, _, _ := m.ModeFlags("edits", true); mode != "edits" || !slices.Contains(flags, "accept-edits") {
		t.Errorf("edits: %v %s", flags, mode)
	}
	// In agy's own screen it can ask, so ask stays its default.
	if flags, mode, _, _ := m.ModeFlags("ask", false); mode != "ask" || len(flags) != 0 {
		t.Errorf("interactive ask: %v %s", flags, mode)
	}
}
