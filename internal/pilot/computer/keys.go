package computer

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// rows are the printing keys of a US board with the evdev code of each first
// key, and what each gives with shift. Typed characters only ever sit on these,
// because some programs act on the key code and would take a character on a
// spare code for Esc or Delete.
var rows = []struct {
	first         int
	keys, shifted string
}{
	{2, "1234567890-=", "!@#$%^&*()_+"}, {16, "qwertyuiop[]", "QWERTYUIOP{}"},
	{30, "asdfghjkl;'`", `ASDFGHJKL:"~`}, {43, `\zxcvbnm,./`, "|ZXCVBNM<>?"},
}

type key struct {
	code    int
	symbols string // XKB keysyms, one per shift level
}

var named = map[string]key{
	"enter": {28, "Return"}, "return": {28, "Return"}, "tab": {15, "Tab"}, "space": {57, "space"},
	"esc": {1, "Escape"}, "escape": {1, "Escape"}, "backspace": {14, "BackSpace"}, "delete": {111, "Delete"},
	"up": {103, "Up"}, "down": {108, "Down"}, "left": {105, "Left"}, "right": {106, "Right"},
	"home": {102, "Home"}, "end": {107, "End"}, "pageup": {104, "Prior"}, "pagedown": {109, "Next"},
	"insert": {110, "Insert"}, "menu": {127, "Menu"},
	"f1": {59, "F1"}, "f2": {60, "F2"}, "f3": {61, "F3"}, "f4": {62, "F4"}, "f5": {63, "F5"}, "f6": {64, "F6"},
	"f7": {65, "F7"}, "f8": {66, "F8"}, "f9": {67, "F9"}, "f10": {68, "F10"}, "f11": {87, "F11"}, "f12": {88, "F12"},
}

type modifier struct {
	key
	mask uint32
	real string
}

var (
	ctrl      = modifier{key{29, "Control_L"}, 4, "Control"}
	super     = modifier{key{125, "Super_L"}, 64, "Mod4"}
	modifiers = map[string]modifier{
		"ctrl": ctrl, "control": ctrl, "super": super, "meta": super, "win": super,
		"shift": {key{42, "Shift_L"}, 1, "Shift"}, "alt": {key{56, "Alt_L"}, 8, "Mod1"},
	}
)

// keymap writes an XKB keymap holding exactly the given keys and modifiers.
func keymap(keys []key) string {
	var codes, symbols strings.Builder
	for _, m := range []string{"ctrl", "shift", "alt", "super"} {
		mod := modifiers[m]
		keys = append(keys, mod.key)
		fmt.Fprintf(&symbols, "modifier_map %s { <K%d> };\n", mod.real, mod.code+8)
	}
	seen := map[int]bool{}
	for _, k := range keys {
		if !seen[k.code] {
			seen[k.code] = true
			fmt.Fprintf(&codes, "<K%d> = %d;\n", k.code+8, k.code+8)
			fmt.Fprintf(&symbols, "key <K%d> { [ %s ] };\n", k.code+8, k.symbols)
		}
	}
	return "xkb_keymap {\nxkb_keycodes \"afk\" {\nminimum = 8;\nmaximum = 255;\n" + codes.String() +
		"};\nxkb_types \"afk\" { include \"complete\" };\nxkb_compatibility \"afk\" { include \"complete\" };\n" +
		"xkb_symbols \"afk\" {\n" + symbols.String() + "};\n};\n\x00"
}

type run struct {
	keys  []key // the key map this stretch of text needs
	codes []int // the keys to tap, in order
}

// spell splits text into stretches that each fit on the printing keys.
func spell(text string) ([]run, error) {
	if !utf8.ValidString(text) {
		return nil, fmt.Errorf("computer: text is not valid UTF-8")
	}
	var pool []int
	for _, row := range rows {
		for i := range row.keys {
			pool = append(pool, row.first+i)
		}
	}
	var runs []run
	var used map[rune]int
	for _, r := range strings.ReplaceAll(text, "\r\n", "\n") {
		special, ok := map[rune]key{'\n': named["enter"], '\r': named["enter"], '\t': named["tab"], ' ': named["space"]}[r]
		if !ok && unicode.IsControl(r) {
			return nil, fmt.Errorf("computer: cannot type control character %U", r)
		}
		if len(runs) == 0 || !ok && used[r] == 0 && len(used) == len(pool) {
			runs, used = append(runs, run{}), map[rune]int{}
		}
		last := &runs[len(runs)-1]
		switch {
		case ok:
			if !slices.Contains(last.keys, special) {
				last.keys = append(last.keys, special)
			}
		case used[r] == 0:
			special = key{pool[len(used)], fmt.Sprintf("U%04X", r)}
			used[r], last.keys = special.code, append(last.keys, special)
		default:
			special.code = used[r]
		}
		last.codes = append(last.codes, special.code)
	}
	return runs, nil
}

// chord parses "ctrl+l", "enter" or "super" into modifiers and at most one key.
func chord(s string) (mods []modifier, main []key, err error) {
	parts := strings.Split(s, "+")
	if s == "+" || strings.HasSuffix(s, "++") {
		parts = append(parts[:len(parts)-2], "+")
	}
	for i, part := range parts {
		name := strings.ToLower(part)
		if m, ok := modifiers[name]; ok {
			mods = append(mods, m)
			continue
		}
		k, ok := named[name]
		if r, size := utf8.DecodeRuneInString(part); !ok && size > 0 && size == len(part) && unicode.IsGraphic(r) && r != ' ' {
			r = unicode.ToLower(r)
			code, shifted := 30, unicode.ToUpper(r)
			for _, row := range rows {
				if at := strings.IndexRune(row.keys, r); at >= 0 {
					code, shifted = row.first+at, rune(row.shifted[at])
				}
			}
			k, ok = key{code, fmt.Sprintf("U%04X, U%04X", r, shifted)}, true
		}
		if !ok || i != len(parts)-1 {
			return nil, nil, fmt.Errorf("computer: unknown key chord %q", s)
		}
		main = []key{k}
	}
	return mods, main, nil
}

// signs are the names that config.toml has for keys with a sign on them.
var signs = map[string]string{
	"comma": ",", "period": ".", "minus": "-", "equal": "=", "slash": "/", "backslash": `\`, "semicolon": ";",
	"apostrophe": "'", "grave": "`", "bracketleft": "[", "bracketright": "]",
}

// Same reports whether pressing the chord s could be key, which is written as in
// config.toml. A sign that needs Shift is the key it is on, whether Shift is named or not.
func Same(s, key string) bool {
	at := strings.LastIndex(key, "+") + 1
	if sign, ok := signs[key[at:]]; ok {
		key = key[:at] + sign
	}
	mods, main, err := chord(s)
	want, one, bad := chord(key)
	if err != nil || bad != nil || len(main) != 1 || len(one) != 1 {
		return false
	}
	var held, needed uint32
	for _, m := range mods {
		held |= m.mask
	}
	for _, m := range want {
		needed |= m.mask
	}
	last, _ := utf8.DecodeLastRuneInString(s)
	for _, row := range rows {
		if i := strings.IndexRune(row.shifted, last); i >= 0 && !unicode.IsLetter(last) {
			return held|1 == needed|1 && row.first+i == one[0].code
		}
	}
	return held == needed && main[0].code == one[0].code
}
