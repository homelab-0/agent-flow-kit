package tui

import (
	"fmt"
	"strings"
	"testing"
)

// Every tab, open or not, fits the strip at every width, and at 80
// columns every label is still there.
func TestNavFitsWithAnyTabOpen(t *testing.T) {
	th := NewTheme(true)
	for w := 60; w <= 100; w++ {
		for tab := range tabNames {
			ls := th.navLines(Tab(tab), w, "")
			if got := ls[0].width(); got > w {
				t.Errorf("w=%d tab=%d: strip is %d wide", w, tab, got)
			}
			if w == 80 {
				s := plainLines(join(ls))[0]
				for i := range tabNames {
					if want := fmt.Sprintf("%d %s", i+1, navShort(Tab(i))); !strings.Contains(s, want) {
						t.Errorf("w=80 tab=%d: %q missing from %q", tab, want, s)
					}
				}
			}
		}
	}
}
