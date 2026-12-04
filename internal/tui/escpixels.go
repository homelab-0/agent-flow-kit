package tui

// EscPixels is Esc as pixels, for a surface that draws it itself (the web
// UI draws each pixel as a square): the same grid and palette the
// terminal draws from, one string per pixel row, '.' for none. Z is how
// many letters of "z z Z" the frame shows over the hammock (the web draws
// those as text, as the terminal does).
type EscPixels struct {
	Rows    []string          `json:"rows"`
	Palette map[string]string `json:"palette"`
	Z       int               `json:"z,omitempty"`
	// Bang marks a startled frame: a "!" over Esc's head at column BangX.
	Bang  bool `json:"bang,omitempty"`
	BangX int  `json:"bang_x,omitempty"`
}

// EscFrame is one pose of the 24-pixel-wide header picture, as pixels.
func EscFrame(p Pose) EscPixels {
	g := newGrid(24)
	out := EscPixels{Palette: map[string]string{}}
	if p.Stand {
		g.hammock(0, 0, false, "")
		g.esc(p.X, p)
		if p.Eyes == "wide" && p.X+11 < 24 {
			out.Bang, out.BangX = true, p.X+11
		}
	} else {
		eyes := p.Eyes
		if eyes == "" {
			eyes = "closed"
		}
		g.hammock(0, p.Sway, true, eyes)
		out.Z = p.Z
	}
	for _, r := range g {
		out.Rows = append(out.Rows, string(r))
	}
	for k, v := range escPalette {
		out.Palette[string(k)] = v
	}
	return out
}
