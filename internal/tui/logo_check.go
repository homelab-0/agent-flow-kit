package tui

import (
	"bytes"
	"fmt"
	"image/color"
	"image/png"
	"regexp"
	"strconv"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// `afk logos` shows what the terminal does with AFK's logos: what AFK
// detected, what the terminal answers when asked, and every CLI's logo
// drawn the way the TUI draws it. It lets someone check a terminal
// without opening the TUI, and report back what they see.

// TermQuestions asks the terminal where the cursor is, how big a cell is
// in pixels, and its primary device attributes (DA1). Every terminal
// answers DA1, and it is asked last, so its answer ends the wait.
const TermQuestions = "\x1b[6n\x1b[16t\x1b[c"

// TermReplies is what a terminal answered to TermQuestions.
type TermReplies struct {
	CursorRow    int  // 1-based; 0 when the terminal didn't say
	DA1          bool // it answered DA1
	Sixel        bool // ... and listed Sixel (4)
	CellW, CellH int  // a cell in pixels; 0 when it didn't say
	CellAnswered bool // it answered CSI 16 t at all, even with zeros
}

var (
	cprRe  = regexp.MustCompile(`\x1b\[(\d+);(\d+)R`)
	cellRe = regexp.MustCompile(`\x1b\[6;(\d+);(\d+)t`)
	da1Re  = regexp.MustCompile(`\x1b\[\?([\d;]*)c`)
)

// ParseTermReplies reads a terminal's answers.
func ParseTermReplies(b []byte) TermReplies {
	var r TermReplies
	if m := cprRe.FindSubmatch(b); m != nil {
		r.CursorRow, _ = strconv.Atoi(string(m[1]))
	}
	if m := cellRe.FindSubmatch(b); m != nil {
		r.CellAnswered = true
		r.CellH, _ = strconv.Atoi(string(m[1]))
		r.CellW, _ = strconv.Atoi(string(m[2]))
	}
	if m := da1Re.FindSubmatch(b); m != nil {
		r.DA1 = true
		for _, a := range strings.Split(string(m[1]), ";") {
			r.Sixel = r.Sixel || a == "4"
		}
	}
	return r
}

// AnswersDone reports whether b holds the answer that ends the wait.
func AnswersDone(b []byte) bool { return da1Re.Match(b) }

// LogoCLIs are the CLIs whose logos `afk logos` draws, in its order.
var LogoCLIs = []string{"claude", "codex", "grok", "gemini", "agy", "cursor", "kiro", "qwen", "kimi", "opencode", "pi", "copilot", "devin"}

// LogoCheck is how this terminal gets AFK's logos.
type LogoCheck struct {
	Mode    LogoMode
	Proto   ImageProto // with LogosImage: how the images are drawn
	Forced  bool       // AFK_LOGOS=sixel: Sixel whatever the terminal says
	Replies TermReplies
	Asked   bool // the terminal was asked (it is a terminal)
	Dark    bool
}

// Summary says in words how the logos are drawn, and whether the TUI's
// main view can place them.
func (c LogoCheck) Summary() []string {
	var how string
	switch c.Mode {
	case LogosText:
		how = "text tags: this terminal draws no inline images"
	case LogosPixel:
		how = "pixel marks (AFK_LOGOS=pixel)"
	case LogosKitty:
		how = "images, through kitty's Unicode placeholders"
	case LogosKittyTmux:
		how = "images through tmux, if tmux passes them on (allow-passthrough)"
	case LogosImage:
		switch {
		case c.Proto == ProtoITerm:
			how = "images, as iTerm2 inline images drawn over the tags"
		case !c.Asked && !c.Forced:
			how = "images, if the terminal answers that it draws Sixel"
		case (c.Replies.Sixel || c.Forced) && c.sixelCell() == 0:
			how = "text tags: Sixel, but neither the terminal nor the system says how big a cell is"
		case c.Forced:
			how = "images, as Sixel (AFK_LOGOS=sixel)"
		case c.Replies.Sixel:
			how = "images, as Sixel drawn over the tags"
		default:
			how = "text tags: the terminal didn't list Sixel"
		}
	}
	out := []string{"logos       " + how}
	if c.Asked {
		yes := map[bool]string{true: "yes", false: "no"}
		cell := "not reported"
		if c.Replies.CellW > 0 {
			cell = fmt.Sprintf("%d×%d px", c.Replies.CellW, c.Replies.CellH)
		}
		out = append(out, fmt.Sprintf("answers     cursor position %s · Sixel %s · cell %s",
			yes[c.Replies.CursorRow > 0], yes[c.Replies.Sixel], cell))
		if c.Mode == LogosImage && c.Replies.CursorRow == 0 {
			out = append(out, "route view  tags only: the terminal didn't say where the cursor is, so images can't be placed in the route view (the tabs still get them)")
		}
	}
	return out
}

// Sample is one CLI's logo drawn the way the TUI draws it here, then its
// tag and name, as one line.
func (c LogoCheck) Sample(cli string) string {
	t := NewTheme(c.Dark)
	r := engine.Route{Harness: cli}
	name := t.logoName(r)
	tag := badge(r)
	text := t.Badge(tag).Render(tag)
	pngData, err := logoFS.ReadFile("logos/" + name + ".png")
	img := ""
	switch {
	case name == "" || err != nil:
	case c.Mode == LogosKitty || c.Mode == LogosKittyTmux:
		id := uint32(logoBase + 0x100 + len(name))
		for i, n := range LogoCLIs {
			if n == cli {
				id = uint32(logoBase + 0x100 + i)
			}
		}
		seq := kittyImage(id, pngData)
		if c.Mode == LogosKittyTmux {
			var b strings.Builder
			for _, part := range strings.SplitAfter(seq, "\x1b\\") {
				if part != "" {
					b.WriteString(tmuxWrap(part))
				}
			}
			seq = b.String()
		}
		img = seq + fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", id>>16&0xff, id>>8&0xff, id&0xff, placeholderCells)
	case c.Mode == LogosPixel:
		if m, ok := pixelMarks()[name]; ok {
			img = markSeg(m).s
		}
	case c.Mode == LogosImage && c.Proto == ProtoITerm:
		img = "\x1b7" + itermImage(pngData) + "\x1b8  "
	case c.Mode == LogosImage && (c.Replies.Sixel || c.Forced):
		w, h := c.sixelSize()
		if im, err := png.Decode(bytes.NewReader(pngData)); err == nil && w > 0 {
			var bg color.Color = color.White
			if c.Dark {
				bg = color.Black
			}
			img = "\x1b7" + sixelImage(im, 2*w, h/6*6, bg) + "\x1b8  "
		}
	}
	if img == "" {
		return "  " + text + "  " + cli
	}
	return "  " + img + "  " + text + "  " + cli
}

// sixelCell is a cell's width in pixels as the TUI would use it for
// Sixel: the terminal's answer, else the window size the system reports;
// 0 when neither says.
func (c LogoCheck) sixelCell() int {
	w, _ := c.sixelSize()
	return w
}

// sixelSize is a cell's size in pixels for Sixel as the TUI takes it: the
// terminal's answer when it gave one, else the window size the system
// reports; 0, 0 when that isn't usable. Summary and Sample both go by it.
func (c LogoCheck) sixelSize() (w, h int) {
	if c.Replies.CellAnswered {
		if c.Replies.CellW > 0 && c.Replies.CellH >= 6 {
			return c.Replies.CellW, c.Replies.CellH
		}
		return 0, 0
	}
	if w, h := cellSize(); w > 0 && h >= 6 {
		return w, h
	}
	return 0, 0
}
