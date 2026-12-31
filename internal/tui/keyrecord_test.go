package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func testRecord() KeyRecord {
	return KeyRecord{Title: "Stop Pilot", Suggest: []string{"super+shift+escape"}, Other: "super+t", OtherTitle: "Talk to Pilot", Label: strings.ToUpper,
		Parse: func(s string) (string, error) {
			if !strings.Contains(s, "+") || s == "ctrl+q" {
				return "", errors.New("Not that\x1b one.")
			}
			return strings.ToLower(s), nil
		},
		Note: func(key string) string { return map[string]string{"super+u": "Only here."}[key] },
		Taken: func(_ context.Context, key string) (string, error) {
			return map[string]string{"super+k": "Files"}[key], map[string]error{"super+u": errors.New("?")}[key]
		}}
}

func TestRecordKey(t *testing.T) {
	defer func(d time.Duration) { keyQuiet = d }(keyQuiet)
	keyQuiet = 0
	const super, shift = tea.ModSuper, tea.ModShift
	press := func(code rune, mod tea.KeyMod) tea.Msg { return tea.KeyPressMsg{Code: code, Mod: mod} }
	enter, esc, exact := press(tea.KeyEnter, 0), press(tea.KeyEscape, 0), tea.KeyboardEnhancementsMsg{Flags: 15}
	stop := press(tea.KeyEscape, super|shift)
	none := func(*KeyRecord) {}
	set := func(r *KeyRecord) { r.Key = "ctrl+alt+p" }
	for name, c := range map[string]struct {
		with  func(*KeyRecord)
		msgs  []tea.Msg
		shown string // on the screen after them, or in the notice
		saved string // what one more Enter saves
	}{
		"nothing yet":        {set, nil, "It is CTRL+ALT+P now.", ""},
		"no key came":        {set, nil, "this terminal can't report them", ""},
		"typing is offered":  {set, nil, "Or type it: super+shift+escape", ""},
		"suggestion":         {none, nil, "This is a suggestion", "super+shift+escape"},
		"suggestion in use":  {func(r *KeyRecord) { r.Suggest = []string{"super+k"} }, nil, "Press the keys", ""},
		"next suggestion":    {func(r *KeyRecord) { r.Suggest = []string{"super+k", "super+t", "super+n"} }, nil, "SUPER+N", "super+n"},
		"super with shift":   {set, []tea.Msg{exact, stop}, "SUPER+SHIFT+ESCAPE", "super+shift+escape"},
		"replaced":           {none, []tea.Msg{press('k', super), stop}, "SUPER+SHIFT+ESCAPE", "super+shift+escape"},
		"digit with shift":   {set, []tea.Msg{exact, tea.KeyPressMsg{Code: '1', ShiftedCode: '!', Mod: super | shift}}, "SUPER+SHIFT+1", "super+shift+1"},
		"shifted sign":       {set, []tea.Msg{press('!', tea.ModCtrl|shift)}, "CTRL+SHIFT+1", "ctrl+shift+1"},
		"held":               {set, []tea.Msg{exact, press(tea.KeyLeftSuper, super), press(tea.KeyLeftShift, super|shift)}, "SUPER+SHIFT+…", ""},
		"held for ever":      {none, []tea.Msg{press(tea.KeyLeftSuper, super)}, "SUPER+…", ""},
		"release and repeat": {set, []tea.Msg{exact, tea.KeyReleaseMsg{Code: 'b', Mod: super}, tea.KeyPressMsg{Code: 'b', Mod: super, IsRepeat: true}}, "It is CTRL+ALT+P now.", ""},
		"another layout":     {set, []tea.Msg{exact, tea.KeyPressMsg{Code: 'ф', BaseCode: 'a', Mod: super | tea.ModNumLock}}, "only on some keyboard layouts", ""},
		"no name":            {set, []tea.Msg{press(tea.KeyMute, super)}, "AFK can't use that key", ""},
		"refused":            {set, []tea.Msg{press('q', tea.ModCtrl)}, "Not that one.", ""},
		"in use":             {set, []tea.Msg{press('k', super)}, "Your desktop already uses this for Files. Choose another.", ""},
		"can't tell":         {set, []tea.Msg{press('u', super)}, "choose another. Only here.", "super+u"},
		"both the same":      {set, []tea.Msg{press('t', super)}, "Talk to Pilot already has this key", ""},
		"esc":                {none, []tea.Msg{exact, esc}, "nothing was changed", ""},
		"esc without super":  {none, []tea.Msg{esc}, "this terminal didn't report them", ""},
		"a paste is text":    {none, []tea.Msg{tea.PasteMsg{Content: "super+\nj"}, tea.KeyPressMsg{Code: tea.KeyBackspace}, key("i")}, "super+ i▏", "super+ i"},
		"typed":              {none, []tea.Msg{key("s"), key("+"), key("1")}, "s+1▏", "s+1"},
		"typed and refused":  {none, []tea.Msg{key("s"), enter}, "Not that one.", ""},
		"typed and in use":   {none, []tea.Msg{tea.PasteMsg{Content: "Super+K"}, enter}, "uses this for Files", ""},
	} {
		for _, size := range [][2]int{{100, 30}, {24, 20}} {
			r := testRecord()
			c.with(&r)
			p := panelAt(t, TabConfig)
			src, now := p.src.(*fakePanel), time.Now()
			p.now = func() time.Time { return now }
			p.data.config = &ConfigView{Rows: [][2]string{{PilotStopHotkey, "not set"}}, Edit: map[string]ConfigEdit{PilotStopHotkey: {Record: &r}}}
			p.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			var send func(tea.Msg)
			send = func(msg tea.Msg) {
				if batch, ok := msg.(tea.BatchMsg); ok {
					for _, cmd := range batch {
						send(cmd())
					}
				} else if cmd := p.Update(msg); cmd != nil && p.tab == TabConfig && !p.loading[TabConfig] {
					send(cmd())
				}
			}
			// The second Enter and its release still belong to the first.
			for _, m := range []tea.Msg{enter, enter, tea.KeyReleaseMsg{Code: tea.KeyEnter}, press('z', super)} {
				send(m)
			}
			if p.rec == nil || p.rec.key == "super+z" || !p.View().KeyboardEnhancements.ReportEventTypes {
				t.Fatalf("%s: a key was taken too soon, or exact keys aren't asked for", name)
			}
			now = now.Add(900 * time.Millisecond)
			if send(enter); p.rec == nil && p.data.config != nil && r.Key == "" {
				t.Fatalf("%s: a held Enter took the suggestion", name)
			}
			now = now.Add(2 * time.Second)
			for _, m := range c.msgs {
				send(m)
			}
			if !strings.Contains(strings.Join(strings.Fields(panelText(p)), " "), c.shown) {
				t.Errorf("%s at %v: no %q in\n%s", name, size, c.shown, panelText(p))
			}
			if p.rec != nil {
				send(enter)
			}
			asks := p.rec == nil && p.View().KeyboardEnhancements.ReportEventTypes
			if got := strings.Join(slices.Concat(src.ran...), " "); asks || got != strings.TrimSuffix("config-set "+PilotStopHotkey+" "+c.saved, "config-set "+PilotStopHotkey+" ") {
				t.Errorf("%s: saved %q, want %q. Exact keys still asked for: %v", name, got, c.saved, asks)
			}
		}
	}
}

// By itself it gives the terminal's keys back, also when it is ended from outside.
func TestRecordKeyByItself(t *testing.T) {
	for _, in := range []string{"\x1b[27;10u\r", ""} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		pr, pw := io.Pipe()
		go func() {
			time.Sleep(enterSettle + 100*time.Millisecond)
			_, _ = io.WriteString(pw, in)
		}()
		var out bytes.Buffer
		got, _, err := RecordKey(ctx, testRecord(), NewTheme(true), tea.WithInput(pr), tea.WithOutput(&out), tea.WithEnvironment([]string{"TERM=xterm-kitty"}), tea.WithoutSignals())
		cancel()
		if in != "" && (err != nil || got != "super+shift+escape") || in == "" && got != "" {
			t.Errorf("%q: %q %v", in, got, err)
		}
		if s := out.String(); !strings.Contains(s, "\x1b[>15u") || strings.LastIndex(s, "\x1b[<") < strings.LastIndex(s, "\x1b[>15u") {
			t.Errorf("the terminal keeps the keys: %q", s)
		}
	}
}

// keyBytes are what foot, Kitty, Ghostty and Alacritty send for each key once they are
// asked for exact keys: what comes before the modifiers, and the last letter.
func keyBytes() map[string][2]string {
	all := map[string][2]string{
		"escape": {"27", "u"}, "space": {"32", "u"}, "tab": {"9", "u"}, "return": {"13", "u"}, "backspace": {"127", "u"},
		"insert": {"2", "~"}, "delete": {"3", "~"}, "pageup": {"5", "~"}, "pagedown": {"6", "~"},
		"up": {"1", "A"}, "down": {"1", "B"}, "right": {"1", "C"}, "left": {"1", "D"}, "end": {"1", "F"}, "home": {"1", "H"},
		"print": {"57361", "u"}, "pause": {"57362", "u"},
		"f1": {"1", "P"}, "f2": {"1", "Q"}, "f3": {"13", "~"}, "f4": {"1", "S"}, "f5": {"15", "~"}, "f6": {"17", "~"},
		"f7": {"18", "~"}, "f8": {"19", "~"}, "f9": {"20", "~"}, "f10": {"21", "~"}, "f11": {"23", "~"}, "f12": {"24", "~"},
	}
	for n := 13; n <= 24; n++ {
		all[fmt.Sprint("f", n)] = [2]string{fmt.Sprint(57376 + n - 13), "u"}
	}
	for c, name := range keyNames {
		if c > ' ' && c < 127 {
			all[name] = [2]string{fmt.Sprint(c), "u"}
		}
	}
	for _, c := range "abcdefghijklmnopqrstuvwxyz0123456789" {
		all[string(c)] = [2]string{fmt.Sprint(c), "u"}
	}
	return all
}

// recordAll starts a recording anew for each input, all in one program.
type recordAll struct {
	recordModel // its width is 1 once the terminal has exact keys
	saved       chan string
}

func (m recordAll) again() (recordAll, tea.Cmd) {
	m.k, m.first = newKeyRecorder(context.Background(), testRecord(), time.Now)
	m.k.exact, m.k.now = m.width == 1, func() time.Time { return time.Now().Add(time.Minute) }
	return m, m.first
}

func (m recordAll) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if e, ok := msg.(tea.KeyboardEnhancementsMsg); ok && e.SupportsKeyDisambiguation() {
		m.width = 1
	}
	if k, ok := msg.(tea.KeyPressMsg); ok && isInterrupt(tea.Key(k)) {
		m.saved <- "interrupted"
		return m.again()
	}
	cmd := m.k.update(msg)
	if !m.k.done {
		return m, cmd
	}
	m.saved <- m.k.result + m.k.say
	return m.again()
}

func (m recordAll) View() tea.View { return tea.NewView("") }

// From the bytes of a terminal to the key that is saved, for every key there is.
func TestRecordKeyBytes(t *testing.T) {
	defer func(d time.Duration) { keyQuiet = d }(keyQuiet)
	keyQuiet = time.Hour
	pr, pw := io.Pipe()
	defer pr.Close()
	m, _ := recordAll{recordModel{}, make(chan string, 9)}.again()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	ended := make(chan error, 1)
	go func() {
		_, err := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(pr), tea.WithOutput(io.Discard), tea.WithoutSignals()).Run()
		ended <- err
		close(ended)
	}()
	defer func() { cancel(); <-ended }() // before keyQuiet is put back
	before := "\x1b[?15u"
	check := func(name, in, want string) {
		t.Helper()
		go func() { _, _ = io.WriteString(pw, in) }()
		select {
		case got := <-m.saved:
			if got != want {
				t.Errorf("%s: %q gave %q, want %q", name, in, got, want)
			}
		case err := <-ended:
			t.Fatalf("%s: %q gave nothing, %v", name, in, err)
		}
	}
	all := keyBytes()
	for _, name := range keyNames {
		if all[name][0] == "" {
			t.Error("no bytes for", name)
		}
	}
	const enter, esc = "\x1b[13u", "\x1b[27u"
	for name, b := range all {
		for held, mods := range map[int]string{9: "super+", 10: "super+shift+", 7: "ctrl+alt+", 8 + 128: "ctrl+alt+shift+"} {
			for _, first := range []string{"", ":1"} { // some terminals write it out
				event := func(kind string) string { return fmt.Sprintf("\x1b[%s;%d%s%s", b[0], held, kind, b[1]) }
				if mods+name != "super+t" && mods+name != "super+u" && mods+name != "super+k" { // these are not free
					check(name, before+"\x1b[57444;9u"+event(first)+event(":2")+event(":3")+"\x1b[57444;9:3u"+enter, mods+name)
				}
				before = ""
			}
		}
	}
	// The layout has something else on the key than a US keyboard, or it is no key for this.
	for name, c := range map[string][2]string{
		"German ü":        {"\x1b[252::91;9u" + enter + esc, "nothing was changed"},
		"German z":        {"\x1b[122::121;9u" + enter, "super+z"},
		"German minus":    {"\x1b[45::47;9u" + enter, "super+minus"},
		"French 1":        {"\x1b[38::49;9u" + enter, "super+1"},
		"French 4":        {"\x1b[39::52;9u" + enter, "super+4"},
		"Russian ф":       {"\x1b[1092::97;9u" + enter + esc, "nothing was changed"},
		"Russian Ctrl+C":  {"\x1b[1089::99;5u", "interrupted"},
		"Dvorak Ctrl+J":   {"\x1b[106::99;5u" + enter, "ctrl+j"},
		"Meta, not Super": {"\x1b[24;33~" + enter + esc, "nothing was changed"},
	} {
		check(name, c[0], c[1])
	}
}
