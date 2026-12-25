package companion

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strconv"

	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// frame is one ESC pose as a PNG data URI. The sleeping letters and the "!" are
// left out of the picture: Z counts the letters and BangX is the column of the "!".
type frame struct {
	Src   string `json:"src"`
	Z     int    `json:"z"`
	BangX int    `json:"bang"` // -1 for none
}

// frames draws the terminal's own sprite for each named pose.
func frames() (map[string]frame, error) {
	poses := map[string]tui.Pose{
		"peek":    {Eyes: "peek"},
		"rest":    {Eyes: "happy"},
		"wake":    {Eyes: "lidded"},
		"stretch": {Stand: true, X: 7, Eyes: "closed", Mouth: "o"},
		"blink":   {Stand: true, X: 7, Eyes: "closed"},
		"happy":   {Stand: true, X: 7, Eyes: "happy"},
		"talk0":   {Stand: true, X: 7, Eyes: "lidded", Mouth: "o"},
		"talk1":   {Stand: true, X: 7, Eyes: "lidded"}, // "smile" would look like "o"
		"ahead":   {Stand: true, X: 7, Eyes: "lidded"},
		"left":    {Stand: true, X: 7, Eyes: "left"},
		"right":   {Stand: true, X: 7, Eyes: "right"},
		"wide":    {Stand: true, X: 7, Eyes: "wide"},
	}
	for i := range 8 {
		poses["sleep"+strconv.Itoa(i)] = tui.Pose{Sway: i / 4, Z: i % 4}
	}
	for i := range 16 {
		x, eyes := 2+i, "right"
		if i >= 8 {
			x, eyes = 18-i, "left"
		}
		poses["walk"+strconv.Itoa(i)] = tui.Pose{Stand: true, X: x, Eyes: eyes,
			Legs: []string{"a", "b"}[i%2], Bob: i%2 == 1}
	}
	out := make(map[string]frame, len(poses))
	for name, pose := range poses {
		px := tui.EscFrame(pose)
		src, err := dataURI(px)
		if err != nil {
			return nil, err
		}
		f := frame{Src: src, Z: px.Z, BangX: -1}
		if px.Bang {
			f.BangX = px.BangX
		}
		out[name] = f
	}
	return out, nil
}

func dataURI(px tui.EscPixels) (string, error) {
	img := image.NewNRGBA(image.Rect(0, 0, len(px.Rows[0]), len(px.Rows)))
	for y, row := range px.Rows {
		for x := range len(row) {
			if hex, ok := px.Palette[row[x:x+1]]; ok {
				rgb, err := strconv.ParseUint(hex[1:], 16, 24)
				if err != nil {
					return "", err
				}
				img.SetNRGBA(x, y, color.NRGBA{uint8(rgb >> 16), uint8(rgb >> 8), uint8(rgb), 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}
