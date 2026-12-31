package computer

import (
	"slices"
	"testing"
	"unsafe"
)

func TestWindowsLayouts(t *testing.T) {
	var d displayDevice
	var m displayMode
	var e input
	got := []uintptr{unsafe.Sizeof(e), unsafe.Offsetof(e.data), unsafe.Sizeof(d), unsafe.Offsetof(d.state), unsafe.Sizeof(m), unsafe.Offsetof(m.size), unsafe.Offsetof(m.x), unsafe.Offsetof(m.width)}
	if want := []uintptr{40, 8, 840, 324, 220, 68, 76, 172}; !slices.Equal(got, want) {
		t.Errorf("sizes and places %v, not %v", got, want)
	}
}

func TestWindowsMouse(t *testing.T) {
	for _, size := range []int{1, 800, 1366, 7680, 32767} {
		for n := range size {
			if at := spot(n, size); at > 65535 || at*size/65536 != n || at*size/65535 != n {
				t.Fatalf("pixel %d of %d is at %d", n, size, at)
			}
		}
	}
	for name, want := range map[string][2]uint32{"left": {2, 8}, "": {2, 8}, "right": {8, 2}, "middle": {32, 32}} {
		for i, swapped := range []bool{false, true} {
			if e := buttonInput(name, swapped); len(e) != 2 || e[0].data[3] != want[i] || e[1].data[3] != 2*want[i] {
				t.Errorf("%q, swapped %v: %v", name, swapped, e)
			}
		}
	}
	if e := wheel(-1, 2); len(e) != 3 || int32(e[1].data[2]) != -120 || e[1].data[3] != 0x800 || int32(e[2].data[2]) != -120 || e[2].data[3] != 0x1000 || len(wheel(0, 0)) != 0 {
		t.Error("wheel", e)
	}
}

// german is a part of that layout, with the key itself as its scan code.
var german = layout{func(half uint16) int {
	if vk, ok := map[uint16]int{'l': 0x4C, '1': 0x31, '+': 0xBB, '@': 0x651, '/': 0x137}[half]; ok {
		return vk
	}
	return -1
}, func(vk uint16) uint16 { return vk }}

func TestWindowsPieces(t *testing.T) {
	for text, want := range map[string][]string{
		"": nil, "ok\nabcde": {"ok\n", "abcde"}, "a\tb\r\n\rc": {"a\t", "b\n", "\n", "c"}, "1234567\n9": {"1234567\n", "9"}, "12345678\n": {"12345678", "\n"},
	} {
		var got []string
		for _, piece := range pieces(text) {
			got = append(got, string(piece))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q goes as %q", text, got)
		}
	}
}

func TestWindowsKeys(t *testing.T) {
	// A key counts as its code, or as 0x10000 and the character; extended ones add 0x20000.
	for s, want := range map[string][]uint32{
		"ctrl+l": {0x11, 0x4C}, "Super": {0x2005B}, "enter": {0x0D}, "shift+home": {0x10, 0x20024}, "ctrl++": {0x11, 0xBB}, "ctrl+shift+T": {0x11, 0x10, 0x54},
		"ctrl+/": {0x11, 0x10, 0x37}, "alt+@": nil, "ctrl+@": nil, "@": {0x10040}, "ctrl+1": {0x11, 0x31}, "/": {0x1002F}, "a": {0x10061}, "A": {0x10061}, "shift+a": {0x10041}, "shift+1": {0x10021}, "ctrl+é": nil, "ctrl+alt+delete": nil, "ctrl+": nil,
	} {
		events, err := chording(s, german)
		var got []uint32
		for _, e := range events[:len(events)/2] {
			vk, scan, flags := e.data[0]&0xFFFF, e.data[0]>>16, e.data[1]
			if flags&keyUnicode != 0 {
				vk = 0x10000 | scan
			}
			got = append(got, vk|flags&keyExtended<<17)
		}
		if !slices.Equal(got, want) || (err == nil) != (want != nil) || len(holding(nil, events)) != 0 {
			t.Errorf("%q is %x, %v", s, got, err)
		}
		// Whatever part of it Windows takes, letting go leaves nothing held.
		for n := range events {
			if held := holding(nil, events[:n]); len(holding(held, held)) != 0 || n > 0 && n <= len(events)/2 && len(held) != n {
				t.Errorf("%q: %d events leave %v", s, n, held)
			}
		}
	}
	var got []uint32
	for _, e := range typing([]rune("ü😀\n\t"), german) {
		got = append(got, e.data[0], e.data[1])
	}
	if want := []uint32{0xFC0000, 4, 0xFC0000, 6, 0xD83D0000, 4, 0xD83D0000, 6, 0xDE000000, 4, 0xDE000000, 6, 0xD000D, 0, 0xD000D, 2, 0x90009, 0, 0x90009, 2}; !slices.Equal(got, want) {
		t.Errorf("typed %x", got)
	}
}
