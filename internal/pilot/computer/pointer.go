package computer

// box is a rectangle in the compositor's layout.
type box struct{ x, y, w, h int }

// place finds pixel x,y of a width by height picture of monitor m. The virtual
// mouse counts from the top left of the box around all monitors, here in
// thousandths, so it also returns that box's size.
func place(m box, all []box, x, y, width, height int) (px, py, ex, ey uint32) {
	left, top, right, bottom := m.x, m.y, m.x+m.w, m.y+m.h
	for _, o := range all {
		left, top, right, bottom = min(left, o.x), min(top, o.y), max(right, o.x+o.w), max(bottom, o.y+o.h)
	}
	px = uint32((float64(m.x-left) + (float64(x)+.5)*float64(m.w)/float64(width)) * 1000)
	py = uint32((float64(m.y-top) + (float64(y)+.5)*float64(m.h)/float64(height)) * 1000)
	return px, py, uint32(right-left) * 1000, uint32(bottom-top) * 1000
}
