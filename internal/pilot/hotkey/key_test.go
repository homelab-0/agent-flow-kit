package hotkey

import (
	"fmt"
	"strings"
	"testing"
)

func TestKeys(t *testing.T) {
	for in, want := range map[string]string{
		"super+shift+escape": "super+shift+escape", " Shift + SUPER+Escape": "super+shift+escape", "win+alt+Ctrl+1": "super+ctrl+alt+1",
		"f5": "f5", "shift+F24": "shift+f24", "pause": "pause", "ctrl+pause": "ctrl+pause", "super+ctrl+c": "super+ctrl+c", "ctrl+alt+c": "ctrl+alt+c", "ctrl+alt+f13": "ctrl+alt+f13", "ctrl+alt+1": "ctrl+alt+1",
	} {
		if k, err := Parse(in); err != nil || k.String() != want {
			t.Errorf("%q is %q, %v", in, k, err)
		}
	}
	for in, sentence := range map[string]string{
		"": "with + between", "super+": "with + between", "super": "key is missing", "a": "alone is needed", "f": "alone is needed", "shift+a": "alone is needed",
		"ctrl+c": "Terminals", "ctrl+shift+v": "Terminals", "alt+f4": "fixed meaning", "shift+alt+tab": "fixed meaning", "super+l": "fixed meaning", "ctrl+alt+f1": "text screen", "super+ctrl+alt+shift+f12": "text screen",
		"super+exclam": "without Shift", "super+f25": "doesn't know", "super+f01": "doesn't know", "super+super+a": "only once", "super+a+b": "only once",
	} {
		if k, err := Parse(in); err == nil || !strings.Contains(err.Error(), sentence) {
			t.Errorf("%q is %q, %v", in, k, err)
		}
	}
	if one := (Key{Super: true, Name: "1"}); one.xkb() != "code:10" {
		t.Error("the digit isn't claimed by place:", one.xkb())
	}
	if (Key{Super: true, Name: "slash"}).Note() == "" || Suggest().Note() != "" || (Key{Super: true, Name: "1"}).Note() != "" {
		t.Error("the note is on the wrong keys")
	}
	if k := Suggest(); k.check() != nil {
		t.Error("the suggestion is refused:", k.check())
	}
}

// Every name of the contract is known, and no two keys share a place or a number.
func TestBoard(t *testing.T) {
	names := strings.Fields("escape space tab return backspace delete insert home end pageup pagedown up down left right pause print comma period minus equal slash backslash semicolon apostrophe grave bracketleft bracketright")
	for c := 'a'; c <= 'z'; c++ {
		names = append(names, string(c))
	}
	for i := range 24 {
		names = append(names, fmt.Sprint("f", i+1), fmt.Sprint(i%10))
	}
	codes := map[int]string{}
	for _, name := range names {
		b, ok := find(name)
		if !ok || b.code < 9 || b.syms == "" || strings.ToLower(b.label) != name {
			t.Errorf("%s is %+v", name, b)
		}
		if other := codes[b.code]; other != "" && other != name {
			t.Errorf("%s and %s are the same key", name, other)
		}
		codes[b.code] = name
	}
	// From linux/input-event-codes.h with 8 added.
	for name, want := range map[string]int{"q": 24, "m": 58, "0": 19, "f10": 76, "f11": 95, "f13": 191, "f20": 198} {
		if b, _ := find(name); b.code != want {
			t.Errorf("%s is %+v", name, b)
		}
	}
	if b, _ := find("f20"); b.syms != "F20 XF86AudioMicMute" {
		t.Error("F20 is", b.syms)
	}
}
