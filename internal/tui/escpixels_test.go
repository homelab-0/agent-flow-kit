package tui

import (
	"strings"
	"testing"
)

// The web's pixels are the terminal's: each cell of the sprite is two of
// them, top and bottom.
func TestEscFrameIsTheSpritesPixels(t *testing.T) {
	for _, p := range []Pose{{Sway: 1, Z: 2}, {Stand: true, X: 7, Eyes: "wide", Legs: "a"}, {Eyes: "happy"}} {
		px := EscFrame(p)
		cells := Sprite(p)
		if len(px.Rows) != escRows || len(px.Rows[0]) != 24 {
			t.Fatalf("%d rows", len(px.Rows))
		}
		for r := 0; r < escRows; r += 2 {
			for c := 0; c < 24; c++ {
				a, b := px.Rows[r][c], px.Rows[r+1][c]
				cell := cells[r/2][c]
				if cell.style != 0 {
					continue // a letter drawn over the picture
				}
				switch {
				case a == '.' && b == '.':
					if cell.ch != " " {
						t.Errorf("%+v %d,%d: %q", p, r, c, cell.ch)
					}
				case a == '.':
					if cell.fg != b {
						t.Errorf("%+v %d,%d", p, r, c)
					}
				default:
					if cell.fg != a {
						t.Errorf("%+v %d,%d", p, r, c)
					}
				}
			}
		}
		for _, row := range px.Rows {
			for _, ch := range strings.ReplaceAll(row, ".", "") {
				if px.Palette[string(ch)] == "" {
					t.Errorf("no colour for %q", ch)
				}
			}
		}
	}
}
