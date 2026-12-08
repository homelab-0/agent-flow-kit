package tui

import (
	"bytes"
	"image/color"
	"image/png"
	"strings"
	"sync"
)

// In terminals that draw iTerm2 or Sixel images, each logo is written
// into the frame as a token: its 2-letter tag in the logo's own colour.
// The overlay finds the tokens in the frame and draws the images over
// them. A logo the overlay can't place (the last screen row, a frame it
// hasn't caught up with, a terminal that turned out to draw nothing)
// still reads as its tag instead of as two coloured blocks. Every token
// is different from every other one, so each finds its own image.

var (
	tokensOnce sync.Once
	tokens     map[string][2]markCell
)

// tagMarks are every embedded logo's token, made once.
func tagMarks() map[string][2]markCell {
	tokensOnce.Do(func() {
		tokens = map[string][2]markCell{}
		for _, name := range logoNames() {
			b, err := logoFS.ReadFile("logos/" + name + ".png")
			if err != nil {
				continue
			}
			code := logoCode(name)
			c := logoColour(b)
			tokens[name] = [2]markCell{{ch: code[:1], fg: c}, {ch: code[1:2], fg: c}}
		}
		distinctMarks(tokens)
	})
	return tokens
}

// logoCode is the 2-letter tag of an embedded logo: the CLI's or the
// engine's code, else the first two letters of its name.
func logoCode(name string) string {
	// A family's copy for gateway rows reads as the gateway's tag, which
	// is what the row shows where no image is drawn.
	if strings.HasPrefix(name, gatewayMark) {
		return "GW"
	}
	base := strings.TrimSuffix(strings.TrimSuffix(name, "-light"), "-dark")
	if c, ok := badgeCodes[base]; ok {
		return c
	}
	if c, ok := engineCodes[base]; ok {
		return c
	}
	if c, ok := familyCodes[base]; ok {
		return c
	}
	u := strings.ToUpper(base)
	if len(u) >= 2 {
		return u[:2]
	}
	return col(u, 2)
}

// logoColour is the mean colour of a logo's solid pixels, or the
// terminal's own when it has none.
func logoColour(b []byte) color.Color {
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return color.RGBA{0x80, 0x80, 0x80, 0xff}
	}
	var s rgba
	r := img.Bounds()
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			if c.A < 128 {
				continue
			}
			s = s.add(rgba{r: float64(c.R) / 255, g: float64(c.G) / 255, b: float64(c.B) / 255, a: 1})
		}
	}
	if s.n == 0 {
		return color.RGBA{0x80, 0x80, 0x80, 0xff}
	}
	return s.mean()
}
