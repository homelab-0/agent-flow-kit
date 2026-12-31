package computer

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

// What Windows gets as input, and the layout of some of its structures. Nothing
// here calls Windows, so the tests of it run on every system.

const (
	keyExtended, keyUp, keyUnicode   = 1, 2, 4
	mouseMove                        = 0x1 | 0x8000 | 0x4000 // absolute, on the whole desktop
	mouseWheel, mouseWheelRight      = 0x800, 0x1000
	vkShift, vkCtrl, vkAlt, vkDelete = 0x10, 0x11, 0x12, 0x2E
	pieceRunes                       = 8 // typed between two looks at the lock, the focus and the person's keys
)

// input is Windows' INPUT on 64 bits: the kind, then a MOUSEINPUT (x, y, data,
// flags, ...) or a KEYBDINPUT (key and scan code, flags, ...).
type input struct {
	kind uint64
	data [4]uint32
	_    [2]uint64
}

func mouseInput(x, y, data int, flags uint32) input {
	return input{data: [4]uint32{uint32(x), uint32(y), uint32(data), flags}}
}

func keyInput(vk, scan uint16, flags uint32) input {
	return input{kind: 1, data: [4]uint32{uint32(vk) | uint32(scan)<<16, flags}}
}

// undo is the event that lets go of what e presses. ok is false if it presses nothing.
func (e input) undo() (up input, ok bool) {
	up = e
	if e.kind == 1 {
		up.data[1] |= keyUp
		return up, up != e
	}
	const pressed = 0x2 | 0x8 | 0x20 // each button's release is the next bit
	up.data[3] = e.data[3] & pressed << 1
	return up, up.data[3] != 0
}

// holding brings a list of what is to be let go up to date with what was sent.
// What was pressed last comes first.
func holding(held, sent []input) []input {
	held = slices.Clone(held)
	for _, e := range sent {
		if up, ok := e.undo(); ok {
			held = append([]input{up}, held...)
		} else {
			held = slices.DeleteFunc(held, func(h input) bool { return h == e })
		}
	}
	return held
}

// tapped adds what lets go of all keys and buttons, in the opposite order.
func tapped(down ...input) []input { return append(down, holding(nil, down)...) }

// buttonInput presses a mouse button and lets go of it, if there is one of that name.
// Windows swaps the buttons of a left-handed person after this.
func buttonInput(button string, swapped bool) []input {
	flags := map[string]uint32{"left": 0x2, "": 0x2, "right": 0x8, "middle": 0x20}[button]
	if swapped {
		flags = map[uint32]uint32{0x2: 0x8, 0x8: 0x2, 0x20: 0x20}[flags]
	}
	return tapped(mouseInput(0, 0, 0, flags))
}

// spot turns pixel n of a desktop that is size pixels long into Windows' measure,
// in which it is 65,536 long. It means the middle of the pixel.
func spot(n, size int) int { return (2*n + 1) * 65536 / (2 * size) }

// wheel gives one event for each notch, first down or up and then to the side.
// Windows counts a turn away from the person, which scrolls up, as more than 0.
func wheel(dx, dy int) []input {
	down := mouseInput(0, 0, -120*dy/max(dy, -dy, 1), mouseWheel)
	right := mouseInput(0, 0, 120*dx/max(dx, -dx, 1), mouseWheelRight)
	return append(slices.Repeat([]input{down}, max(dy, -dy)), slices.Repeat([]input{right}, max(dx, -dx))...)
}

// keyCodes gives Windows' code for the keys that chord knows by name.
var keyCodes = map[int]uint16{
	28: 0x0D, 15: 0x09, 57: 0x20, 1: 0x1B, 14: 0x08, 111: vkDelete, 103: 0x26, 108: 0x28, 105: 0x25, 106: 0x27,
	102: 0x24, 107: 0x23, 104: 0x21, 109: 0x22, 110: 0x2D, 127: 0x5D, 42: vkShift, 29: vkCtrl, 56: vkAlt, 125: 0x5B,
	59: 0x70, 60: 0x71, 61: 0x72, 62: 0x73, 63: 0x74, 64: 0x75, 65: 0x76, 66: 0x77, 67: 0x78, 68: 0x79, 87: 0x7A, 88: 0x7B,
}

// layout is the keyboard layout of the window that gets the keys. find gives the
// key of a character and what has to be held with it: 1 is Shift, 2 Ctrl and 4 Alt.
// It gives -1 if there is none.
type layout struct {
	find func(half uint16) int
	scan func(vk uint16) uint16
}

func (on layout) key(vk uint16) input {
	// Page up to down, insert, delete, Windows and menu share a scan code with
	// a key of the number pad or none.
	if vk >= 0x21 && vk <= 0x28 || vk == 0x2D || vk == vkDelete || vk >= 0x5B && vk <= 0x5D {
		return keyInput(vk, on.scan(vk), keyExtended)
	}
	return keyInput(vk, on.scan(vk), 0)
}

// pieces splits text into what goes to Windows in one call. Enter or Tab can bring up
// another window, so a piece ends there.
func pieces(text string) (all [][]rune) {
	var piece []rune
	for _, r := range strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text) {
		if piece = append(piece, r); r == '\n' || r == '\t' || len(piece) == pieceRunes {
			all, piece = append(all, piece), nil
		}
	}
	if len(piece) > 0 {
		all = append(all, piece)
	}
	return all
}

// typing gives the events for a text, whatever the layout. A character outside the
// basic plane goes as its two halves.
func typing(text []rune, on layout) (events []input) {
	for _, r := range text {
		if vk := map[rune]uint16{'\n': 0x0D, '\t': 0x09}[r]; vk != 0 {
			events = append(events, tapped(on.key(vk))...)
			continue
		}
		for _, half := range utf16.AppendRune(nil, r) {
			events = append(events, tapped(keyInput(0, half, keyUnicode))...)
		}
	}
	return events
}

// chording gives the events for "ctrl+l", "enter" or "super", to be sent at once.
func chording(s string, on layout) ([]input, error) {
	mods, main, err := chord(s)
	if err != nil {
		return nil, err
	}
	var keys []uint16
	shortcut := false
	for _, m := range mods {
		keys, shortcut = append(keys, keyCodes[m.code]), shortcut || m.real != "Shift"
	}
	for _, k := range main {
		vk := keyCodes[k.code]
		var r, shifted rune
		if _, err := fmt.Sscanf(k.symbols, "U%X, U%X", &r, &shifted); err == nil {
			if !shortcut { // as a character, which Caps Lock doesn't change
				if len(mods) > 0 {
					r = shifted
				}
				return typing([]rune{r}, on), nil
			}
			found := on.find(uint16(min(r, 0xFFFF)))
			if strings.ContainsRune("abcdefghijklmnopqrstuvwxyz0123456789", r) {
				// Every layout has these, some the digits only with Shift, which a
				// person leaves out in a shortcut.
				found = int(unicode.ToUpper(r))
			} else if found < 0 || found > 0x7FF {
				return nil, fmt.Errorf("computer: the keyboard layout of that window has no key for %q", r)
			} else if found>>8&6 == 6 {
				return nil, fmt.Errorf("computer: on the keyboard of that window %q needs AltGr, which is Ctrl and Alt, so a shortcut with it would only type it; use another way", r)
			}
			for i, held := range []uint16{vkShift, vkCtrl, vkAlt} {
				if found>>8&(1<<i) != 0 && !slices.Contains(keys, held) {
					keys = append(keys, held)
				}
			}
			vk = uint16(found & 0xFF)
		}
		if keys = append(keys, vk); vk == vkDelete && slices.Contains(keys, vkCtrl) && slices.Contains(keys, vkAlt) {
			return nil, errors.New("computer: Windows takes ctrl+alt+delete only from the person")
		}
	}
	var down []input
	for _, vk := range keys {
		down = append(down, on.key(vk))
	}
	return tapped(down...), nil
}

// displayDevice is DISPLAY_DEVICEW.
type displayDevice struct {
	size  uint32
	name  [32]uint16
	_     [128]uint16
	state uint32
	_     [256]uint16
}

// displayMode is DEVMODEW as it is used for a monitor.
type displayMode struct {
	_             [34]uint16
	size, _       uint16
	_             uint32
	x, y          int32
	_             [42]uint16
	_             uint32
	width, height uint32
	_             [10]uint32
}
