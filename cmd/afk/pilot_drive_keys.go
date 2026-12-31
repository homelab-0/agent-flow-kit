package main

import (
	"unicode/utf16"
	"unicode/utf8"
)

// pilotRecord is an INPUT_RECORD of a Windows console, as a key or the focus fills it.
type pilotRecord struct {
	kind, _                 uint16
	down                    int32 // the key went down, or the window got the keyboard
	repeat, key, scan, char uint16
	state                   uint32
}

// pilotKeys turns such records into the bytes that other terminals send. The console
// already gives a key without a character as an escape sequence, one record for each
// character of it. Everything else, such as the mouse, gives nothing.
type pilotKeys struct{ half rune } // the first half of a character in two records

func (k *pilotKeys) bytes(records []pilotRecord) (text []byte) {
	const key, focus, alt = 1, 16, 0x12
	for _, r := range records {
		if r.kind == focus {
			text = append(text, map[bool]string{true: "\x1b[I", false: "\x1b[O"}[r.down != 0]...)
		}
		// Only Alt gives a character when it is let go, one typed by its number.
		if r.kind != key || r.char == 0 || r.down == 0 && r.key != alt {
			continue
		}
		c := rune(r.char)
		if half := k.half; !utf16.IsSurrogate(c) {
			k.half = 0
		} else if half == 0 {
			k.half = c
			continue
		} else {
			c, k.half = utf16.DecodeRune(half, c), 0
		}
		for range max(1, r.repeat) {
			text = utf8.AppendRune(text, c)
		}
	}
	return text
}

// pending is how many bytes the records will give. Half a character counts too, and k
// stays as it is.
func (k pilotKeys) pending(records []pilotRecord) int {
	n := len(k.bytes(records))
	return n + int(min(1, k.half))
}
