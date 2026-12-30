//go:build linux

package computer

import "testing"

func TestSameList(t *testing.T) {
	first, second := &windows{}, &windows{}
	a, b := Window{&toplevel{}, first}, Window{&toplevel{}, first}
	if !a.SameList(b) || !a.SameList(a) || a.SameList(Window{a.of, second}) || a.SameList(Window{}) || (Window{}).SameList(Window{}) {
		t.Error("windows of one list are not told from those of another")
	}
}
