package tui

import (
	"context"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// KeyRecord is a key to be recorded, and what the recording asks about it.
// Keys are written as in config.toml: super+shift+escape.
type KeyRecord struct {
	Title             string   // what the key does: "Stop Pilot"
	Intro             string   // a sentence above it
	Key               string   // the saved one
	Suggest           []string // while there is none, the first of these that is free is offered
	Other, OtherTitle string   // a key that this one can't be, and what that does
	// Label is a key as a person reads it: Super+Shift+Escape.
	Label func(key string) string
	// Parse is a key as config.toml has it. Its error is a sentence for a person.
	Parse func(text string) (string, error)
	// Taken says what the desktop uses a key for, if anything. An error: it can't tell.
	Taken func(ctx context.Context, key string) (string, error)
	// Note is what to know of a key that can be saved, if anything.
	Note func(key string) string
}

// What the Enter that opened the recording may still send. A terminal that
// reports no repeats sends a held Enter again after up to 660 ms, or later if it
// was set so. That may not take a suggestion, which nobody has chosen.
const keySettle, enterSettle, offerSettle = 250 * time.Millisecond, 700 * time.Millisecond, 1500 * time.Millisecond

// keyQuiet is how long no key may come before a person is told why that can be.
var keyQuiet = 4 * time.Second

// keyRecorder is the recording of one key, for the Config tab and RecordKey.
type keyRecorder struct {
	KeyRecord
	ctx           context.Context
	now           func() time.Time
	ready, opened time.Time // other keys count from ready on, Enter some time after opened

	key       string // what is shown
	held      string // Super and the like, held down without another key yet
	good      bool   // key can be saved
	say       string // why it can't, or what to know although it can
	suggested bool   // nobody pressed key yet
	save      bool   // Enter came while the desktop was still asked
	turn      int64  // of the latest key, so that a late message is left alone
	quiet     bool   // no key came for a while
	exact     bool   // the terminal reports exact keys
	typing    bool
	text      string
	done      bool
	result    string // the key to save, "" when it was cancelled
}

// keyRecordMsg is what Taken said about a key, or quiet, the end of a wait.
type keyRecordMsg struct {
	turn  int64
	quiet bool
	by    string
	err   error
}

func (keyRecordMsg) panelResult() {}

var keyTurns atomic.Int64

func newKeyRecorder(ctx context.Context, r KeyRecord, now func() time.Time) (*keyRecorder, tea.Cmd) {
	at := now()
	k := &keyRecorder{KeyRecord: r, ctx: ctx, now: now, ready: at.Add(keySettle), opened: at, turn: keyTurns.Add(1)}
	wait := k.wait()
	if k.suggested = r.Key == ""; k.suggested {
		return k, tea.Batch(wait, k.offer())
	}
	return k, wait
}

func (k *keyRecorder) wait() tea.Cmd {
	turn := k.turn
	return tea.Tick(keyQuiet, func(time.Time) tea.Msg { return keyRecordMsg{turn: turn, quiet: true} })
}

// offer shows the next suggestion, if there is one.
func (k *keyRecorder) offer() tea.Cmd {
	if len(k.Suggest) == 0 {
		k.key, k.suggested = "", false
		return nil
	}
	next := k.Suggest[0]
	k.Suggest = k.Suggest[1:]
	return k.take(next)
}

// take shows a key and asks whether it can be saved.
func (k *keyRecorder) take(text string) tea.Cmd {
	k.key, k.good, k.say, k.quiet, k.turn = text, false, "", false, keyTurns.Add(1)
	key, err := k.Parse(text)
	switch {
	case err != nil:
		return k.refuse(err.Error())
	case key == k.Other:
		return k.refuse(k.OtherTitle + " already has this key. Choose another.")
	}
	k.key = key
	turn := k.turn
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(k.ctx, 2*time.Second)
		defer cancel()
		by, err := k.Taken(ctx, key)
		return keyRecordMsg{turn: turn, by: by, err: err}
	}
}

// refuse says why a key can't be saved. A suggestion nobody took makes room for the next.
func (k *keyRecorder) refuse(why string) tea.Cmd {
	if k.suggested && !k.save {
		return k.offer()
	}
	k.say, k.save, k.suggested = harmless(why), false, false
	return k.wait()
}

func (k *keyRecorder) allow(note string) {
	k.good, k.say = true, strings.TrimSpace(note+" "+k.Note(k.key))
	if k.save {
		k.done, k.result = true, k.key
	}
}

func (k *keyRecorder) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.KeyboardEnhancementsMsg:
		k.exact = msg.SupportsKeyDisambiguation()
	case keyRecordMsg:
		switch {
		case msg.quiet:
			k.quiet = k.quiet || msg.turn == k.turn || k.suggested || k.key == ""
		case msg.turn != k.turn:
		case msg.by != "":
			return k.refuse("Your desktop already uses this for " + msg.by + ". Choose another.")
		case msg.err != nil:
			k.allow("AFK can't check whether your desktop already uses this key. If pressing it does something else, choose another.")
		default:
			k.allow("")
		}
	case tea.PasteMsg: // text, as if it had been typed, and never a key press
		k.write(harmless(msg.Content))
	case tea.KeyReleaseMsg:
		if k.held != "" {
			k.held = keyMods(msg.Mod)
		}
	case tea.KeyPressMsg:
		return k.press(tea.Key(msg))
	}
	return nil
}

func (k *keyRecorder) press(key tea.Key) tea.Cmd {
	key = superOf(key, k.exact)
	mods, now, odd := keyMods(key.Mod), k.now(), key.Mod&(tea.ModMeta|tea.ModHyper) != 0
	alone := mods == "" && !odd
	switch {
	case alone && key.Code == tea.KeyEscape, isInterrupt(key):
		k.done, k.say = true, "nothing was changed"
		if alone && !k.exact && !k.typing {
			again := "press ↵ here again and type the key's name"
			if k.Intro != "" { // this doesn't come back
				again = "in afk, Config, Pilot, you can type the key's name"
			}
			k.say += ". If you held other keys too, this terminal didn't report them: " + again
		}
	case alone && k.held != "": // its release never came, and it hides the key
		k.held = ""
	case alone && (key.Code == tea.KeyEnter || key.Code == tea.KeyKpEnter):
		settle := enterSettle
		if k.suggested && !k.exact {
			settle = offerSettle
		}
		if now.Sub(k.opened) < settle {
			k.opened = now // still the one that opened this
		} else if !key.IsRepeat {
			return k.confirm()
		}
	case now.Before(k.ready):
	case key.Code >= tea.KeyLeftShift && key.Code <= tea.KeyIsoLevel5Shift:
		k.held = mods
	case k.typing && (mods == "" || mods == "shift+" || key.Text != "" || mods == "ctrl+" && key.Code == 'u'):
		k.edit(key)
	case key.IsRepeat:
	case (mods == "" || mods == "shift+") && len(key.Text) == 1 && isLetter(rune(key.Text[0])):
		k.write(key.Text) // no such key works from anywhere, so somebody types the name
	default:
		k.held, k.typing, k.text, k.save, k.suggested = "", false, "", false, false
		if name := keyName(key, k.exact); name != "" && !odd {
			return k.take(mods + name)
		}
		k.key, k.good, k.turn = "", false, keyTurns.Add(1)
		if key.Code > unicode.MaxASCII && unicode.IsPrint(key.Code) {
			return k.refuse("That key is only on some keyboard layouts, so your desktop might not react to it. Choose one that all have, such as Escape, Space or F9, with Super, Ctrl or Alt.")
		}
		return k.refuse("AFK can't use that key. Choose another.")
	}
	return nil
}

// confirm is Enter: it saves what is shown or typed as soon as it can.
func (k *keyRecorder) confirm() tea.Cmd {
	k.save = k.typing && k.text != "" || k.good || k.key != "" && k.say == ""
	if k.typing && k.save {
		return k.take(k.text)
	} else if k.good {
		k.done, k.result = true, k.key
	}
	return nil
}

func (k *keyRecorder) edit(key tea.Key) {
	switch _, n := utf8.DecodeLastRuneInString(k.text); {
	case key.Mod.Contains(tea.ModCtrl):
		k.text = ""
	case key.Code == tea.KeyBackspace:
		k.text = k.text[:len(k.text)-n]
	}
	k.write(key.Text)
	k.typing = k.text != "" // or back to pressing
}

// write adds to the typed name, which replaces any key shown.
func (k *keyRecorder) write(s string) {
	k.typing, k.key, k.say, k.good, k.save, k.suggested, k.turn = true, "", "", false, false, false, 0
	if len(k.text)+len(s) <= 64 {
		k.text += s
	}
}

// ask has the terminal report exact keys until a frame doesn't ask, or the end.
func (k *keyRecorder) ask(v *tea.View) {
	on := !k.typing && !k.done
	v.KeyboardEnhancements = tea.KeyboardEnhancements{ReportEventTypes: on, ReportAlternateKeys: on, ReportAllKeysAsEscapeCodes: on}
}

// lines is the recording as shown, and its key hints.
func (k *keyRecorder) lines(t Theme, w int) ([]line, line) {
	var out []line
	add := func(st lipgloss.Style, indent, s string) {
		for _, l := range wrapAll(s, max(w-len(indent)-1, 1)) {
			out = append(out, line{sg(st, indent+l)})
		}
	}
	if k.Intro != "" {
		add(t.Plain, " ", k.Intro)
		out = append(out, nil)
	}
	add(t.Bold, " ", k.Title)
	head, verb, foot := "Press the keys you want.", "", "Or type it: super+shift+escape"
	if k.typing {
		head, verb, foot = "Type the key's name.", "save", "Such as super+shift+escape or ctrl+alt+space."
	} else if k.held == "" && k.key != "" && (k.good || k.say == "") {
		verb = "save"
	}
	add(t.Plain, " ", head)
	out = append(out, nil)
	switch {
	case k.typing:
		out = append(out, line{sg(t.Plain, "   "+k.text), sg(t.Accent, "▏")})
	case k.held != "": // Label is for whole keys, so it is made whole and cut again
		add(t.Accent.Bold(true), "   ", strings.TrimSuffix(k.Label(k.held+"a"), "A")+"…")
	case k.key != "":
		add(t.Accent.Bold(true), "   ", k.Label(k.key))
	case k.Key != "":
		add(t.Dim, "   ", "It is "+k.Label(k.Key)+" now.")
	}
	if k.suggested && k.held == "" {
		verb = "take it"
		add(t.Dim, "   ", "This is a suggestion. Press ↵ to take it.")
	}
	if k.held == "" {
		add(map[bool]lipgloss.Style{true: t.Dim, false: t.Warn}[k.good], "   ", k.say)
	}
	out = append(out, nil)
	if k.quiet && !k.typing {
		add(t.Warn, " ", "If you pressed keys and don't see them here, your desktop uses them itself or this terminal can't report them.")
	}
	add(t.Dim, " ", foot)
	leave := " cancel  "
	if k.Intro != "" { // something comes after it
		leave = " go on without a key  "
	}
	hint := line{sg(t.Key, "esc"), sg(t.Dim, leave)}
	if verb != "" {
		hint = append(line{sg(t.Key, "↵"), sg(t.Dim, " "+verb+"  ")}, hint...)
	}
	return out, hint
}

// keyMods are the held modifiers as config.toml has them, each with its +.
func keyMods(m tea.KeyMod) (s string) {
	for i, mod := range []tea.KeyMod{tea.ModSuper, tea.ModCtrl, tea.ModAlt, tea.ModShift} {
		if m.Contains(mod) {
			s += []string{"super+", "ctrl+", "alt+", "shift+"}[i]
		}
	}
	return s
}

func isLetter(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }

// superOf repairs a key whose code is as old as terminals, such as an arrow or F12.
// With exact keys the input library has Super and Meta the wrong way round there.
func superOf(k tea.Key, exact bool) tea.Key {
	const both = tea.ModSuper | tea.ModMeta
	if old := k.Code >= tea.KeyUp && k.Code <= tea.KeyEnd || k.Code >= tea.KeyF1 && k.Code <= tea.KeyF12; exact && old && k.Mod&both != 0 && k.Mod&both != both {
		k.Mod ^= both
	}
	return k
}

// isInterrupt is Ctrl+C, also where the C key has a letter of another alphabet.
func isInterrupt(k tea.Key) bool {
	return keyMods(k.Mod) == "ctrl+" && (k.Code == 'c' || k.Code > unicode.MaxASCII && k.BaseCode == 'c')
}

// keyName is the pressed key without its modifiers, "" when config.toml has no
// name for it. A terminal with exact keys names the key without Shift. Any other
// sends what Shift made of it, read here as on a US keyboard.
//
// Desktops know a digit by its place, so that one counts, and all else by what the
// layout has there: Hyprland by its first layout, Sway by the one in use. A Cyrillic
// letter or a German Ü is no key for them that has a name on a US keyboard.
func keyName(k tea.Key, exact bool) string {
	if i := strings.IndexRune(`!@#$%^&*()<>?:"~{}|_+`, k.Code); i >= 0 && !exact && k.Mod.Contains(tea.ModShift) {
		k.Code = rune("1234567890,./;'`[]\\-="[i])
	}
	c := k.Code
	if k.BaseCode >= '0' && k.BaseCode <= '9' {
		c = k.BaseCode
	}
	switch {
	case isLetter(c), c >= '0' && c <= '9':
		return strings.ToLower(string(c))
	case c >= tea.KeyF1 && c <= tea.KeyF24:
		return tea.Key{Code: c}.Keystroke()
	}
	return keyNames[c]
}

var keyNames = map[rune]string{
	tea.KeyEscape: "escape", tea.KeySpace: "space", tea.KeyTab: "tab", tea.KeyEnter: "return", tea.KeyBackspace: "backspace",
	tea.KeyDelete: "delete", tea.KeyInsert: "insert", tea.KeyHome: "home", tea.KeyEnd: "end", tea.KeyPgUp: "pageup", tea.KeyPgDown: "pagedown",
	tea.KeyUp: "up", tea.KeyDown: "down", tea.KeyLeft: "left", tea.KeyRight: "right", tea.KeyPause: "pause", tea.KeyPrintScreen: "print",
	',': "comma", '.': "period", '-': "minus", '=': "equal", '/': "slash", '\\': "backslash", ';': "semicolon", '\'': "apostrophe",
	'`': "grave", '[': "bracketleft", ']': "bracketright",
}

// harmless is text from elsewhere, such as a desktop's, as one line without
// anything that a terminal acts on.
func harmless(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	}), " ")
}

// RecordKey records one key outside the control panel. It returns the key to
// save, "" when the person cancelled, and what to tell them. It saves nothing. Ctrl+C
// is tea.ErrInterrupted.
func RecordKey(ctx context.Context, r KeyRecord, theme Theme, opts ...tea.ProgramOption) (key, note string, err error) {
	m := recordModel{theme: theme, width: 80}
	m.k, m.first = newKeyRecorder(ctx, r, time.Now)
	_, err = tea.NewProgram(m, append(opts, tea.WithContext(ctx))...).Run()
	return m.k.result, m.k.say, err
}

type recordModel struct {
	k     *keyRecorder
	theme Theme
	first tea.Cmd
	width int
}

func (m recordModel) Init() tea.Cmd { return m.first }

func (m recordModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if s, ok := msg.(tea.WindowSizeMsg); ok {
		m.width = s.Width
	}
	cmd := m.k.update(msg)
	if key, ok := msg.(tea.KeyPressMsg); ok && isInterrupt(tea.Key(key)) {
		return m, tea.Interrupt
	}
	if m.k.done {
		cmd = tea.Quit
	}
	return m, cmd
}

func (m recordModel) View() tea.View {
	body, hint := m.k.lines(m.theme, m.width)
	v := tea.NewView(join(append(append(body, nil), m.theme.keyBars(hintPairs(hint), nil, m.width)...)))
	v.AltScreen = true
	m.k.ask(&v)
	return v
}
