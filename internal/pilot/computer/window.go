//go:build linux

package computer

// SameList reports whether both windows come from one reading of the desktop's
// window list. The list is read anew when its connection is lost, and then
// nothing can tell whether an old and a new Window are one and the same.
func (w Window) SameList(other Window) bool {
	return w.from != nil && w.from == other.from
}
