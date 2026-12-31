package computer

import (
	"slices"
	"strings"
	"testing"
)

func TestKeys(t *testing.T) {
	text := "é€\"\r\n" + strings.Repeat("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789", 2)
	runs, err := spell(text)
	if err != nil || len(runs) < 2 {
		t.Fatal(len(runs), err)
	}
	var got []rune
	for _, r := range runs {
		symbols := map[int]string{}
		for _, k := range r.keys {
			if symbols[k.code] != "" {
				t.Fatal("two characters on one key")
			}
			symbols[k.code] = k.symbols
		}
		for _, code := range r.codes {
			c := '\n'
			if s := symbols[code]; s != "Return" {
				c = 0
				for _, digit := range strings.TrimPrefix(s, "U") {
					c = c*16 + rune(strings.IndexRune("0123456789ABCDEF", digit))
				}
			}
			got = append(got, c)
		}
	}
	if string(got) != strings.ReplaceAll(text, "\r\n", "\n") {
		t.Errorf("spelled %q", string(got))
	}
	for _, bad := range []string{"a\x00", "\x1b", "\xff"} {
		if _, err := spell(bad); err == nil {
			t.Errorf("spelled %q", bad)
		}
	}
	for s, want := range map[string][]int{"ctrl+l": {29, 38}, "Super": {125}, "enter": {28}, "ctrl+shift+T": {29, 42, 20}, "ctrl++": {29, 30}} {
		mods, main, err := chord(s)
		var codes []int
		for _, m := range mods {
			codes = append(codes, m.code)
		}
		for _, k := range main {
			codes = append(codes, k.code)
		}
		if err != nil || !slices.Equal(codes, want) {
			t.Errorf("%q is %v, %v", s, codes, err)
		}
	}
	for s, want := range map[string]string{"shift+1": "U0031, U0021", "shift+a": "U0061, U0041", "super+;": "U003B, U003A", "é": "U00E9, U00C9"} {
		if _, main, err := chord(s); err != nil || main[0].symbols != want {
			t.Errorf("%q gives %v, %v", s, main, err)
		}
	}
	for _, bad := range []string{"", "hyper+a", "a+ctrl", "ctrl+nothing", "ctrl+"} {
		if _, _, err := chord(bad); err == nil {
			t.Errorf("accepted chord %q", bad)
		}
	}
}

func TestSame(t *testing.T) {
	for key, chords := range map[string]string{
		"super+shift+escape": "shift+super+esc win+Shift+ESCAPE meta+shift+escape",
		"super+alt+v":        "alt+super+V super+super+alt+v",
		"super+1":            "super+1 super+!", "super+shift+1": "super+shift+1 super+! super+shift+!",
		"ctrl+shift+comma": "shift+ctrl+, ctrl+<", "ctrl+shift+equal": "ctrl++ control+shift+=",
		"super+return": "super+enter", "f9": "F9",
	} {
		for _, s := range strings.Fields(chords) {
			if !Same(s, key) {
				t.Errorf("%s isn't %s", s, key)
			}
		}
	}
	for s, key := range map[string]string{"super+esc": "super+shift+escape", "super+v": "super+alt+v", "super": "super+a", "super+!": "super+a", "nothing": "pause", "a": "super+a", "ctrl+alt+a": "ctrl+alt+b"} {
		if Same(s, key) {
			t.Errorf("%s is %s", s, key)
		}
	}
}
