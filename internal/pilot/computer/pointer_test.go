package computer

import "testing"

func TestPlace(t *testing.T) {
	alone := box{0, 0, 640, 400} // 1280x800 at scale 2
	beside := box{-2560, -300, 2560, 1440}
	for _, c := range []struct {
		m              box
		all            []box
		x, y, w, h     int
		px, py, ex, ey uint32
	}{
		{alone, []box{alone}, 0, 0, 1280, 800, 250, 250, 640000, 400000},
		{alone, []box{alone}, 1279, 799, 1280, 800, 639750, 399750, 640000, 400000},
		{alone, []box{alone, beside}, 101, 101, 1280, 800, 2610750, 350750, 3200000, 1440000},
		{beside, []box{alone, beside}, 799, 449, 1600, 900, 1279200, 719200, 3200000, 1440000},
	} {
		px, py, ex, ey := place(c.m, c.all, c.x, c.y, c.w, c.h)
		if px != c.px || py != c.py || ex != c.ex || ey != c.ey {
			t.Errorf("%d,%d is %d,%d in %dx%d", c.x, c.y, px, py, ex, ey)
		}
	}
}
