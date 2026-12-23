package pilot

import (
	"strconv"

	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// Use the terminal's original sprite data, including the walking cycle.
func poses() map[string]tui.EscPixels {
	out := map[string]tui.EscPixels{}
	add := func(key string, p tui.Pose) { out[key] = tui.EscFrame(p) }
	for i := range 8 {
		add("sleep"+strconv.Itoa(i), tui.Pose{Sway: i / 4, Z: i % 4})
	}
	add("peek", tui.Pose{Eyes: "peek"})
	add("wake", tui.Pose{Eyes: "lidded"})
	add("stretch", tui.Pose{Stand: true, X: 7, Eyes: "closed", Mouth: "o"})
	add("hop", tui.Pose{Stand: true, X: 7, Eyes: "happy", Hop: true})
	add("smile", tui.Pose{Stand: true, X: 7, Eyes: "happy", Mouth: "smile"})
	add("rest", tui.Pose{Eyes: "happy"})
	for _, eyes := range []string{"left", "right", "lidded", "wide"} {
		add(eyes, tui.Pose{Stand: true, X: 7, Eyes: eyes})
	}
	for i := range 16 {
		x, eyes := 2+i, "right"
		if i >= 8 {
			x, eyes = 18-x, "left"
		}
		add("walk"+strconv.Itoa(i), tui.Pose{Stand: true, X: x, Eyes: eyes, Legs: []string{"a", "b"}[i%2], Bob: i%2 == 1})
	}
	return out
}
