package tui

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
)

// FilesView is one CLI's own files and declared settings, open over the
// Harnesses tab (f on a row).
type FilesView struct {
	Harness, Display string
	Items            []FileRow
	SettingsFile     string
	Settings         []SettingRow
	// Other are the settings file's other keys, by name only.
	Other    []string
	Problems []string
}

// FileRow is one file of a CLI.
type FileRow struct {
	// Name is what afk harness files takes (an agent file's name
	// without .md); Title an agent's own name: line when it differs.
	Kind, Name, Title, Path string
	Exists                  bool
	Bytes                   int64
	Lines                   int
	Model                   string // an agent's model: line
	Managed, Changed        bool
}

// SettingRow is one setting the CLI's module declares.
type SettingRow struct {
	Name, Value, Kind, Note string
	Set                     bool
	Values, Loosens         []string
}

// filesView is what is open over the Harnesses tab.
type filesView struct {
	v   *FilesView
	sel int
	// typing is the setting whose value is being typed, text what is
	// typed so far.
	typing, text string
	// armed is the row x was pressed on once (unset, forget).
	armed string
}

type filesMsg struct {
	panel, gen int
	v          *FilesView
	err        error
}

type filesDoneMsg struct {
	panel   int
	text    string
	err     error
	harness string
}

func (p *Panel) filesLoad(name string) tea.Cmd {
	src, ctx, id := p.src, p.ctx, p.id
	if src == nil {
		return nil
	}
	p.filesGen++
	gen := p.filesGen
	return func() tea.Msg {
		v, err := src.HarnessFiles(ctx, name)
		return filesMsg{panel: id, gen: gen, v: v, err: err}
	}
}

func (p *Panel) filesDo(name, op string, args ...string) tea.Cmd {
	src, ctx, id := p.src, p.ctx, p.id
	if src == nil {
		return nil
	}
	return func() tea.Msg {
		text, err := src.HarnessFilesDo(ctx, op, append([]string{name}, args...)...)
		return filesDoneMsg{panel: id, text: text, err: err, harness: name}
	}
}

// filesRows is how many rows the view has: files, then settings.
func (f *filesView) rows() int { return len(f.v.Items) + len(f.v.Settings) }

func (f *filesView) setting() (SettingRow, bool) {
	i := f.sel - len(f.v.Items)
	if i < 0 || i >= len(f.v.Settings) {
		return SettingRow{}, false
	}
	return f.v.Settings[i], true
}

func (f *filesView) file() (FileRow, bool) {
	if f.sel < 0 || f.sel >= len(f.v.Items) {
		return FileRow{}, false
	}
	return f.v.Items[f.sel], true
}

// fileArgs is how afk harness files names a file: kind, and an agent's name.
func fileArgs(r FileRow) []string {
	if r.Kind == "agent" {
		return []string{r.Kind, r.Name}
	}
	return []string{r.Kind}
}

func (p *Panel) filesKey(k string) tea.Cmd {
	f := p.files
	name := f.v.Harness
	if f.typing != "" {
		switch k {
		case "enter":
			s, text := f.typing, strings.TrimSpace(f.text)
			if text == "" {
				f.typing, f.text = "", ""
				p.notice = "nothing was changed (x unsets a setting)"
				return nil
			}
			// A value that loosens the CLI's permissions takes a second ↵.
			for _, row := range f.v.Settings {
				if row.Name == s && slices.Contains(row.Loosens, text) && f.armed != "set:"+s+"="+text {
					f.armed = "set:" + s + "=" + text
					p.notice = fmt.Sprintf("%s %s lets %s do more without asking you first; press enter again to set it", s, text, name)
					return nil
				}
			}
			f.typing, f.text, f.armed = "", "", ""
			return p.filesDo(name, "set", s, text)
		case "esc":
			f.typing, f.text, f.armed = "", "", ""
		case "backspace":
			f.armed = ""
			if f.text != "" {
				_, n := utf8.DecodeLastRuneInString(f.text)
				f.text = f.text[:len(f.text)-n]
			}
		case "space":
			f.text += " "
		case "ctrl+u":
			f.text = ""
		default:
			if utf8.RuneCountInString(k) == 1 {
				f.text += k
			}
		}
		return nil
	}
	armed := f.armed
	f.armed = ""
	switch k {
	case "esc", "backspace", "left", "h":
		p.closeFiles()
	case "up", "k":
		if f.sel > 0 {
			f.sel--
		}
	case "down", "j":
		if f.sel < f.rows()-1 {
			f.sel++
		}
	case "home", "g":
		f.sel = 0
	case "end", "G":
		f.sel = max(f.rows()-1, 0)
	case "q", "ctrl+c":
		p.quit = true
	case "r":
		return p.filesLoad(name)
	case "a":
		return p.filesDo(name, "adopt")
	case "enter", "space", "right", "l", "e":
		if r, ok := f.file(); ok {
			return p.run(append([]string{"harness", "files", "edit", name}, fileArgs(r)...)...)
		}
		if s, ok := f.setting(); ok {
			switch s.Kind {
			case "bool":
				next := "true"
				if s.Value == "true" {
					next = "false"
				}
				return p.filesDo(name, "set", s.Name, next)
			case "enum":
				i := slices.Index(s.Values, s.Value)
				next := s.Values[(i+1)%len(s.Values)]
				if slices.Contains(s.Loosens, next) && armed != "set:"+s.Name+"="+next {
					f.armed = "set:" + s.Name + "=" + next
					p.notice = fmt.Sprintf("%s %s lets %s do more without asking you first; press %s again to set it", s.Name, next, name, k)
					return nil
				}
				return p.filesDo(name, "set", s.Name, next)
			default:
				f.typing, f.text = s.Name, s.Value
			}
		}
	case "x":
		if s, ok := f.setting(); ok {
			if !s.Set {
				p.notice = s.Name + " isn't set"
				return nil
			}
			if armed != "unset:"+s.Name {
				f.armed = "unset:" + s.Name
				p.notice = "press x again to remove " + s.Name + " from " + f.v.SettingsFile
				return nil
			}
			return p.filesDo(name, "unset", s.Name)
		}
		if r, ok := f.file(); ok && r.Managed {
			return p.filesDo(name, "forget", fileArgs(r)...)
		}
	}
	return nil
}

func (p *Panel) filesLines(w int) ([]line, line) {
	t := p.theme
	f := p.files
	v := f.v
	hint := line{sg(t.Key, "↑↓"), sg(t.Dim, " pick  "), sg(t.Key, "↵"), sg(t.Dim, " edit  "), sg(t.Key, "x"), sg(t.Dim, " unset · forget  "), sg(t.Key, "a"), sg(t.Dim, " adopt all  "), sg(t.Key, "esc"), sg(t.Dim, " back  ")}
	if f.typing != "" {
		hint = line{sg(t.Key, "↵"), sg(t.Dim, " save  "), sg(t.Key, "esc"), sg(t.Dim, " cancel  "), sg(t.Key, "ctrl+u"), sg(t.Dim, " clear  ")}
	}
	name := v.Display
	if name == "" {
		name = v.Harness
	}
	out := []line{{sg(t.Bold, " "+name), sg(t.Dim, " · its own files, edited where "+v.Harness+" keeps them")}, nil}
	row := 0
	mark := func() (seg, bool) {
		on := row == f.sel
		row++
		if on {
			return sg(t.Accent, "▌"), true
		}
		return sg(t.Plain, " "), false
	}
	if len(v.Items) > 0 {
		out = append(out, line{sg(t.Dim, " FILES")})
	}
	lw := 20
	for _, it := range v.Items {
		m, on := mark()
		label := it.Kind
		if it.Kind == "agent" {
			label = "agent " + it.Name
		}
		st := sg(t.Dim, "not there yet")
		if it.Exists {
			st = sg(t.Dim, fmt.Sprintf("%d bytes · %d lines", it.Bytes, it.Lines))
		}
		lab := sg(t.Plain, col(label, lw))
		if on {
			lab = sg(t.Bold, col(label, lw))
		}
		l := line{m, sg(t.Plain, " "), lab, st}
		if it.Title != "" {
			l = append(l, sg(t.Dim, " · "+it.Title))
		}
		if it.Model != "" {
			l = append(l, sg(t.Dim, " · model "+it.Model))
		}
		switch {
		case it.Changed:
			l = append(l, sg(t.Warn, " · changed outside AFK"))
		case it.Managed:
			l = append(l, sg(t.Dim, " · noted"))
		}
		out = append(out, l)
		if on {
			out = append(out, line{sg(t.Plain, "   "), sg(t.Dim, clip(it.Path, w-4))})
		}
	}
	if len(v.Settings) > 0 {
		out = append(out, nil, line{sg(t.Dim, " SETTINGS"), sg(t.Dim, " · "+clip(v.SettingsFile, w-12))})
	}
	for _, s := range v.Settings {
		m, on := mark()
		lab := sg(t.Plain, col(s.Name, lw))
		if on {
			lab = sg(t.Bold, col(s.Name, lw))
		}
		val := sg(t.Dim, "(unset)")
		if s.Set {
			val = sg(t.Plain, s.Value)
			if slices.Contains(s.Loosens, s.Value) {
				val = sg(t.Warn, s.Value)
			}
		}
		l := line{m, sg(t.Plain, " "), lab, val}
		if f.typing == s.Name {
			l = line{m, sg(t.Plain, " "), lab, sg(t.Plain, f.text), sg(t.Accent, "▏")}
		}
		out = append(out, l)
		if on && s.Note != "" {
			note := s.Note
			if s.Kind == "enum" {
				note += " (" + strings.Join(s.Values, ", ") + ")"
			}
			out = append(out, line{sg(t.Plain, "   "), sg(t.Dim, clip(note, w-4))})
		}
	}
	if len(v.Other) > 0 {
		out = append(out, nil, line{sg(t.Dim, clip(" Other settings, to change in "+v.Harness+": "+strings.Join(v.Other, ", "), w))})
	}
	for _, pr := range v.Problems {
		out = append(out, line{sg(t.Warn, clip(" ! "+pr, w))})
	}
	if row == 0 {
		out = append(out, line{sg(t.Dim, " AFK's "+v.Harness+" module names no files yet.")})
	}
	return out, hint
}

// clip cuts s to w cells with an ellipsis.
func clip(s string, w int) string {
	if w <= 1 || lenCells(s) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && lenCells(string(r)) > w-1 {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

// closeFiles leaves the files view. A listing still on its way is
// dropped, so it can't open the view again.
func (p *Panel) closeFiles() {
	p.files = nil
	p.filesGen++
}
