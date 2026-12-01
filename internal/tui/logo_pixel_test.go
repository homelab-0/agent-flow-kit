package tui

import "testing"

// The overlay finds a logo by its mark, so no two logos may share one
// (the light OpenCode and LM Studio logos once did, and neither was drawn
// as an image).
func TestPixelMarksAreDistinct(t *testing.T) {
	seen := map[string]string{}
	for name, m := range pixelMarks() {
		s := markSeg(m).s
		if other, ok := seen[s]; ok {
			t.Errorf("%s and %s share a mark", name, other)
		}
		seen[s] = name
	}
	if _, ok := pixelMarks()["opencode-light"]; !ok {
		t.Error("opencode-light has no mark")
	}
}
