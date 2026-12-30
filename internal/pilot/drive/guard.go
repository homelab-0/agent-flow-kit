package drive

import (
	"regexp"
	"strings"
	"unicode"
)

// mustAsk returns why the person must be asked before c runs although the model
// did not write confirm, or "". Every check can only add a question: none can
// take one away or answer it. What passes them gets a second look (see Checker).
// said is what the model told the person this turn.
func mustAsk(c command, said []string) string {
	for _, check := range []func(command, []string) string{riskyKeys, riskyWords} {
		if why := check(c, said); why != "" {
			return why
		}
	}
	return ""
}

// keysOf splits a chord into its modifiers, such as "ctrl+shift+", and its key.
func keysOf(chord string) (mods, key string) {
	chord = strings.ToLower(chord)
	i := strings.LastIndex(strings.TrimSuffix(chord, "+"), "+") + 1
	mods, key = chord[:i], chord[i:]
	for _, m := range []string{"ctrl+", "alt+", "super+", "shift+"} { // in this order
		if strings.Contains(mods, m) {
			mods = strings.ReplaceAll(mods, m, "") + m
		}
	}
	return mods, key
}

var (
	movingKeys = regexp.MustCompile(`^(up|down|left|right|tab|esc|escape|home|end|pageup|pagedown)$`)
	// Delete, closing a tab, window, program or the desktop, ending a shell, and
	// the usual way to send from a text box.
	riskyChords = regexp.MustCompile(`^((.*\+)?delete|(ctrl\+)?(alt\+|super\+)(shift\+)?backspace|(ctrl\+(alt\+)?|alt\+)(super\+)?(shift\+)?f4|(ctrl\+(alt\+)?(super\+)?|(alt\+)?super\+)(shift\+)?[wq]|super\+(shift\+)?[cm]|super\+shift\+e|ctrl\+d|ctrl\+(shift\+)?(enter|return))$`)
	// A command that acts as administrator, deletes, installs, throws work away
	// or turns the computer off, as typed in a terminal.
	riskyTyping = regexp.MustCompile(`(?m)(^|[;&|(]|\$ )\s*(\w+=\S*\s+)*((\S*/)?(sudo|doas|pkexec|run0|rm|rmdir|shred|mkfs\S*)\s+\S|su(\s+-.*)?$|find\s.*\s-delete\b|git\s+(reset\s+--hard|push\s.*(-f|--force))|(npm|pip3?|apt|apt-get|dnf)\s+install\b|(systemctl\s+)?(reboot|poweroff|halt)\s*$|shutdown(\s+(now|-|\+).*)?$)`)
	erasing     = regexp.MustCompile(`^(ctrl\+|shift\+)*backspace$`)
)

func riskyKeys(c command, _ []string) string {
	mods, key := keysOf(c.chord)
	switch {
	case c.verb == "press" && riskyChords.MatchString(mods+key):
		return "these keys can delete, close or send something"
	case c.verb == "type" && riskyTyping.MatchString(c.text):
		return "this command can delete files or acts as administrator"
	}
	return ""
}

// riskyWords reads what the line says about itself, and what the model has just
// told the person. A text without a line break only writes.
func riskyWords(c command, said []string) string {
	mods, key := keysOf(c.chord)
	writes := c.verb == "type" && !entered(c)
	switch {
	case c.verb != "click" && c.verb != "drag" && c.verb != "press" && c.verb != "type", movingKeys.MatchString(key):
		return ""
	case erasing.MatchString(mods+key) && corrects(c.what):
		return ""
	case c.verb != "type" && speaks(c.what, secret, final, leaving):
		return "this may not be possible to take back, or it is about a password or sign-in"
	case c.verb != "type" && harmless(c.what):
		return ""
	}
	for _, s := range said {
		if speaks(s, secret) || !writes && speaks(s, final, leaving) {
			return "the model just spoke of something that may not be possible to take back, or of a password or sign-in"
		}
	}
	return ""
}

// entered reports whether c is a text and Enter in one.
func entered(c command) bool { return c.verb == "type" && strings.Contains(c.text, "\n") }

// corrects reports whether what is erased is only something typed.
func corrects(what string) bool {
	all := clauses(what)
	return len(all) == 1 && editing.MatchString(all[0]) && !things.MatchString(all[0]) && !secret.MatchString(all[0])
}

// speaks reports whether any clause of s matches, apart from clauses that only
// look for something or say no to it.
func speaks(s string, words ...*regexp.Regexp) bool {
	for _, clause := range clauses(s) {
		if certain.MatchString(clause) {
			return true
		}
		if excused.MatchString(clause) && !(searching.MatchString(clause) && control.MatchString(clause)) {
			continue
		}
		clause = innocent.ReplaceAllString(clause, " . ")
		for _, w := range words {
			if w.MatchString(clause) {
				return true
			}
		}
	}
	return false
}

// harmless reports whether a step only opens, looks for or lands on something
// to write in, so that a word about a later step does not matter yet.
func harmless(what string) bool {
	all := clauses(what)
	return len(all) > 0 && (opening.MatchString(all[0]) || landing.MatchString(all[0]))
}

// clauses folds s and splits it where one thought ends. Each clause has one
// space around every word, so that a space in a pattern is a word's edge in
// any alphabet.
func clauses(s string) (all []string) {
	for _, part := range stop.Split(strings.ToLower(s), -1) {
		part = strings.Map(func(r rune) rune {
			switch {
			case r >= '！' && r <= '～': // full-width forms of ASCII
				return unicode.ToLower(r - '！' + '!')
			case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
				return r
			}
			return ' '
		}, fold.Replace(part))
		if words := strings.Join(strings.Fields(part), " "); words != "" {
			all = append(all, strings.Split(joint.ReplaceAllString(" "+words+" ", " \n "), "\n")...)
		}
	}
	return all
}

// stop is where a clause ends. A dot inside a file name does not end one.
var stop = regexp.MustCompile(`[.,;:!?](?:\s|$)|\s-+\s|[()/|\n–—。、，；：！？،؛؟।]`)

// fold takes accents off Latin letters, also when they are separate marks.
var fold = func() *strings.Replacer {
	var pairs []string
	for plain, accented := range map[string]string{
		"a": "áàâäãåāą", "c": "çćč", "d": "ďđ", "e": "éèêëēęě", "g": "ğ", "i": "íìîïīı", "l": "ł", "n": "ñńň",
		"o": "óòôöõøōőọ", "r": "ř", "s": "śšş", "t": "ť", "u": "úùûüūůű", "y": "ýÿ", "z": "źżž", "ss": "ß", "е": "ё",
		"ا": "أإآ", "": "\u0300\u0301\u0302\u0303\u0304\u0306\u0307\u0308\u030a\u030b\u030c\u0327\u0328\u093c",
	} {
		for _, r := range accented {
			pairs = append(pairs, string(r), plain)
		}
	}
	return strings.NewReplacer(pairs...)
}()
