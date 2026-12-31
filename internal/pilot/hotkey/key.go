// Package hotkey asks the desktop for keys that work whatever window has the focus,
// and gives them back. It never changes a file and never takes a key that is in use.
//
// One thing can go wrong: Hyprland removes a binding by its key. If the person's own
// binding for AFK's key comes in the instant between AFK's last look and the removal, it
// goes too, until Hyprland loads its configuration again.
package hotkey

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"unicode"
)

// Key is one key with the modifiers held for it.
type Key struct {
	Super, Ctrl, Alt, Shift bool
	Name                    string // the key without Shift, as in config.toml
}

// board is what a desktop needs to know of a key.
type board struct {
	label string // the name is this in lower case
	syms  string // XKB names, the first is the one AFK uses
	upper string // XKB names with Shift on a US keyboard
	code  int    // XKB key code: its place on the keyboard
}

// others has the keys that are neither a letter, a digit nor F1 to F24. Starting
// afk costs nothing for it: it is plain data in the program.
var others = [...]board{
	{"Escape", "Escape", "", 9}, {"Space", "space", "", 65}, {"Tab", "Tab", "ISO_Left_Tab", 23},
	{"Return", "Return", "", 36}, {"Backspace", "BackSpace", "", 22}, {"Delete", "Delete", "", 119},
	{"Insert", "Insert", "", 118}, {"Home", "Home", "", 110}, {"End", "End", "", 115},
	{"PageUp", "Prior Page_Up", "", 112}, {"PageDown", "Next Page_Down", "", 117},
	{"Up", "Up", "", 111}, {"Down", "Down", "", 116}, {"Left", "Left", "", 113}, {"Right", "Right", "", 114},
	{"Pause", "Pause", "Break", 127}, {"Print", "Print", "Sys_Req", 107},
	{"Comma", "comma", "less", 59}, {"Period", "period", "greater", 60}, {"Minus", "minus", "underscore", 20},
	{"Equal", "equal", "plus", 21}, {"Slash", "slash", "question", 61}, {"Backslash", "backslash", "bar", 51},
	{"Semicolon", "semicolon", "colon", 47}, {"Apostrophe", "apostrophe quoteright", "quotedbl", 48}, {"Grave", "grave quoteleft", "asciitilde", 49},
	{"BracketLeft", "bracketleft", "braceleft", 34}, {"BracketRight", "bracketright", "braceright", 35},
}

// find says what is known of the key with this name.
func find(name string) (board, bool) {
	if len(name) == 1 {
		label := strings.ToUpper(name)
		for _, row := range [...]struct {
			first int
			keys  string
		}{{24, "qwertyuiop"}, {38, "asdfghjkl"}, {52, "zxcvbnm"}, {10, "1234567890"}} {
			if i := strings.Index(row.keys, name); i >= 0 {
				b := board{label, name, "", row.first + i}
				if row.first == 10 {
					// What the key is on a French keyboard, but for 4 and 6, whose names are other keys elsewhere.
					b.syms += " " + strings.Split("ampersand,eacute,quotedbl,,parenleft,,egrave,underscore,ccedilla,agrave", ",")[i]
					b.upper = strings.Fields("exclam at numbersign dollar percent asciicircum ampersand asterisk parenleft parenright")[i]
				}
				return b, true
			}
		}
	}
	var n int
	if _, err := fmt.Sscanf(name, "f%d", &n); err == nil && n >= 1 && n <= 24 && name == fmt.Sprint("f", n) {
		b := board{fmt.Sprint("F", n), fmt.Sprint("F", n), "", 66 + n}
		switch {
		case n > 12: // most keyboards give these another name, or none
			b.code = 178 + n
			b.syms += strings.Split("| XF86Tools| XF86Launch5| XF86Launch6| XF86Launch7| XF86Launch8| XF86Launch9|| XF86AudioMicMute| XF86TouchpadToggle| XF86TouchpadOn| XF86TouchpadOff|", "|")[n-12]
		case n > 10:
			b.code = 84 + n
		}
		return b, true
	}
	for _, b := range others {
		if strings.ToLower(b.label) == name {
			return b, true
		}
	}
	return board{}, false
}

// Parse reads a key such as "super+shift+escape", in any order and case. Its error
// is a sentence for a person.
func Parse(s string) (Key, error) {
	var k Key
	for _, word := range strings.Split(strings.ToLower(s), "+") {
		word = strings.TrimSpace(word)
		held := map[string]*bool{"super": &k.Super, "win": &k.Super, "ctrl": &k.Ctrl, "control": &k.Ctrl, "alt": &k.Alt, "shift": &k.Shift}[word]
		switch _, known := find(word); {
		case held != nil && *held, known && k.Name != "":
			return Key{}, errors.New("Use one key with Super, Ctrl, Alt or Shift, each only once, such as super+shift+escape.")
		case held != nil:
			*held = true
		case known:
			k.Name = word
		case word == "":
			return Key{}, errors.New("Write the key as words with + between them, such as super+shift+escape.")
		default:
			return Key{}, fmt.Errorf("AFK doesn't know the key %q. Write it without Shift, such as super+shift+1 or super+comma.", word)
		}
	}
	return k, k.check()
}

func (k Key) check() error {
	letter := len(k.Name) == 1 && k.Name[0] >= 'a'
	about, known := find(k.Name)
	switch plain := !k.Super && !k.Ctrl && !k.Alt; {
	case !known:
		return errors.New("A key is missing: Super, Ctrl, Alt and Shift only work together with one.")
	case plain && k.Name != "pause" && (k.Name[0] != 'f' || letter):
		return fmt.Errorf("%s alone is needed for typing. Add Super, Ctrl or Alt.", k.Label())
	case k.Ctrl && !k.Alt && !k.Super && letter:
		return fmt.Errorf("Terminals and other programs need %s themselves. Add Super or Alt.", k.Label())
	case k.Ctrl && k.Alt && k.Name[0] == 'f' && !letter && about.code < 191:
		return fmt.Errorf("%s leaves the desktop for a text screen on Linux. Choose another key.", k.Label())
	}
	switch s := k.String(); s {
	case "alt+f4", "alt+tab", "alt+shift+tab", "super+l", "ctrl+alt+delete":
		return fmt.Errorf("%s has a fixed meaning on most computers. Choose another key.", k.Label())
	}
	return nil
}

func (k Key) join(super, ctrl, alt, shift, sep, name string) string {
	var words []string
	for _, m := range [...]struct {
		held bool
		word string
	}{{k.Super, super}, {k.Ctrl, ctrl}, {k.Alt, alt}, {k.Shift, shift}, {true, name}} {
		if m.held {
			words = append(words, m.word)
		}
	}
	return strings.Join(words, sep)
}

// String is the key as in config.toml.
func (k Key) String() string { return k.join("super", "ctrl", "alt", "shift", "+", k.Name) }

// Label is the key as a person sees it.
func (k Key) Label() string {
	b, _ := find(k.Name)
	super := "Super"
	if runtime.GOOS == "windows" {
		super = "Win"
	}
	return k.join(super, "Ctrl", "Alt", "Shift", "+", b.label)
}

// Note is what a person should know who chooses this key, or "".
func (k Key) Note() string {
	if !strings.Contains(" comma period minus equal slash backslash semicolon apostrophe grave bracketleft bracketright ", " "+k.Name+" ") {
		return ""
	}
	return k.Label() + " is only sure on a US keyboard layout. On another one it may do nothing."
}

// Suggest is a key for Stop that is free by default. On Windows the Windows key is
// kept for the system and goes to the other computer in a remote desktop, Escape has
// a meaning with every modifier, and Ctrl+Alt with a letter types a character on many
// keyboards. Ctrl+Alt+Backspace is none of these.
func Suggest() Key {
	if runtime.GOOS == "windows" {
		return Key{Ctrl: true, Alt: true, Name: "backspace"}
	}
	return Key{Super: true, Shift: true, Name: "escape"}
}

// shown makes text from the desktop fit for one line on the screen.
func shown(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }), " ")
	if r := []rune(s); len(r) > 80 {
		s = string(r[:79]) + "…"
	}
	return s
}
