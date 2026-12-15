package tui

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func envOf(kv ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

func TestNewOverlay(t *testing.T) {
	for _, c := range []struct {
		env  []string
		want ImageProto // "" no overlay
	}{
		{[]string{"TERM_PROGRAM", "iTerm.app"}, ProtoITerm},
		{[]string{"LC_TERMINAL", "iTerm2", "TERM", "xterm-256color"}, ProtoITerm},
		{[]string{"TERM_PROGRAM", "WezTerm"}, ProtoITerm},
		{[]string{"TERM_PROGRAM", "WarpTerminal"}, ProtoITerm},
		{[]string{"TERM_PROGRAM", "vscode"}, ProtoITerm},
		{[]string{"TERMINAL_EMULATOR", "JetBrains-JediTerm"}, ProtoITerm},
		{[]string{"TERM", "foot"}, ProtoSixel}, // asked at start
		{[]string{"TERM", "xterm-kitty"}, ""},
		{[]string{"TERM_PROGRAM", "iTerm.app", "TMUX", "/tmp/x"}, ""},
		{[]string{"TERM_PROGRAM", "iTerm.app", "NO_COLOR", "1"}, ""},
		{[]string{"TERM_PROGRAM", "iTerm.app", "AFK_LOGOS", "pixel"}, ""},
		{[]string{"TERM", "xterm", "AFK_LOGOS", "iterm"}, ProtoITerm},
		{[]string{"TERM", "xterm-kitty", "AFK_LOGOS", "sixel"}, ProtoSixel},
	} {
		o := NewOverlay(envOf(c.env...))
		got := ImageProto("")
		if o != nil {
			got = o.Proto()
		}
		if got != c.want {
			t.Errorf("%v: %q, want %q", c.env, got, c.want)
		}
	}
}

// The overlay finds each pixel mark where the frame draws it, on a
// selected row too.
func TestOverlayLocate(t *testing.T) {
	o := NewOverlay(envOf("TERM_PROGRAM", "iTerm.app"))
	theme := NewTheme(true).WithLogos(PixelLogos())
	p := NewPanel(context.Background(), &fakePanel{}, theme, TabHarnesses, "0.2.0", nil)
	p.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	p.Update(p.Init()())
	content := p.View().Content
	places := o.locate(content)
	rows := strings.Split(content, "\n")
	found := map[string]bool{}
	for _, pl := range places {
		found[pl.name] = true
		// The two cells there are the logo's tag.
		cells := ansi.Strip(ansi.Cut(rows[pl.row], pl.col, pl.col+2))
		if cells != logoCode(pl.name) {
			t.Errorf("%s at %d,%d sits on %q", pl.name, pl.row, pl.col, cells)
		}
	}
	// grok is line art with no pixel mark; they still get images.
	for _, n := range []string{"claude", "codex", "grok-light"} {
		if !found[n] {
			t.Errorf("%s not found in\n%s", n, content)
		}
	}
}

func TestOverlayFrames(t *testing.T) {
	o := NewOverlay(envOf("TERM_PROGRAM", "iTerm.app"))
	theme := NewTheme(true).WithLogos(PixelLogos())
	inner := PanelModel{P: NewPanel(context.Background(), &fakePanel{}, theme, TabHarnesses, "0.2.0", nil)}
	m := WithOverlay(inner, o).(*overlayModel)
	m.Init()
	if v := m.View(); v.Content != "" {
		t.Fatal("the first frame must wait for the cursor position")
	}
	m.Update(tea.CursorPositionMsg{X: 0, Y: 4})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(inner.P.Init()())
	_, cmd := m.Update(overlayTick{gen: o.gen})
	if cmd == nil {
		t.Fatal("nothing drawn")
	}
	seq := string(cmd().(tea.RawMsg).Msg.(string))
	// The panel is on the alternate screen: rows count from 1.
	if !strings.Contains(seq, "\x1b7\x1b[m\x1b[") || !strings.Contains(seq, "]1337;File=inline=1;") || !strings.HasSuffix(seq, "\x1b8") {
		t.Fatalf("sequence %q", seq[:min(len(seq), 200)])
	}
	if c := regexp.MustCompile(`\x1b\[(\d+);(\d+)H`).FindStringSubmatch(seq); c == nil {
		t.Errorf("no cursor move in %q", seq[:80])
	}
	// The same frame again draws nothing; a stale tick draws nothing.
	if _, cmd := m.Update(overlayTick{gen: o.gen}); cmd != nil {
		t.Error("redrew an unchanged frame")
	}
	if _, cmd := m.Update(overlayTick{gen: o.gen - 1}); cmd != nil {
		t.Error("a stale tick drew")
	}
}

// Inline frames are placed from the cursor row the program started on,
// and move up when they outgrow the screen.
func TestOverlayInline(t *testing.T) {
	o := NewOverlay(envOf("TERM_PROGRAM", "iTerm.app"))
	o.holding, o.top, o.rows, o.cols = false, 20, 24, 80
	mark := markSeg(tagMarks()["claude"]).s
	v := tea.NewView("title\n  " + mark + " claude")
	seq := o.frame(v)
	if !strings.Contains(seq, ansi.CursorPosition(3, 21)) {
		t.Errorf("want row 21 col 3 in %q", seq[:40])
	}
	o.drawn = ""
	v = tea.NewView(strings.Repeat("x\n", 9) + "  " + mark + "\nlast")
	seq = o.frame(v) // 11 rows from row 20 → the frame now starts at 14
	if o.top != 14 || !strings.Contains(seq, ansi.CursorPosition(3, 23)) {
		t.Errorf("top %d, seq %q", o.top, seq[:min(len(seq), 40)])
	}
	// The last screen row is never drawn on.
	o.drawn = ""
	v = tea.NewView(strings.Repeat("x\n", 10) + mark)
	if seq := o.frame(v); seq != "" {
		t.Errorf("drew on the last row: %q", seq[:min(len(seq), 40)])
	}
	defer func(d time.Duration) { anchorSettle = d }(anchorSettle)
	anchorSettle = 0
	// After a resize the inline frame's place is unknown: tags only,
	// until the terminal says where it is again.
	m := &overlayModel{inner: inlineModel{"title\n  " + mark + " claude"}, o: o}
	o.sized = true
	m.Update(tea.WindowSizeMsg{Width: 70, Height: 24})
	o.drawn = ""
	if seq := o.frame(tea.NewView("  " + mark)); seq != "" || !o.lost {
		t.Error("drew after a resize")
	}
	// The next tick shows the frame with the cursor at its top left...
	m.Update(overlayTick{gen: o.gen})
	if c := m.View().Cursor; c == nil || c.X != 0 || c.Y != 0 {
		t.Fatalf("cursor %+v, want the frame's top left", c)
	}
	// ...the one after asks the terminal where the cursor is...
	_, cmd := m.Update(overlayTick{gen: o.gen})
	if !o.asked || cmd == nil {
		t.Fatal("didn't ask where the cursor is")
	}
	// ...and the answer places the frame, hides the cursor and draws.
	m.Update(tea.CursorPositionMsg{X: 0, Y: 9})
	o.changed = time.Time{} // the resized text has flushed
	if o.lost || o.top != 10 || m.View().Cursor != nil {
		t.Fatalf("lost %v top %d cursor %v", o.lost, o.top, m.View().Cursor)
	}
	_, cmd = m.Update(overlayTick{gen: o.gen})
	if cmd == nil {
		t.Fatal("nothing drawn after the frame was found")
	}
	if seq := string(cmd().(tea.RawMsg).Msg.(string)); !strings.Contains(seq, ansi.CursorPosition(3, 11)) {
		t.Errorf("want row 11 col 3 in %q", seq[:min(len(seq), 40)])
	}
}

// A terminal that never says where its cursor is is asked a few times,
// then the logos stay as their tags and the cursor is hidden again.
func TestOverlayAnchorUnanswered(t *testing.T) {
	o := NewOverlay(envOf("TERM_PROGRAM", "WarpTerminal"))
	o.holding, o.rows, o.cols, o.sized = false, 24, 80, true
	defer func(d time.Duration) { anchorSettle = d }(anchorSettle)
	anchorSettle = 0
	m := &overlayModel{inner: inlineModel{"x\n" + markSeg(tagMarks()["grok-light"]).s}, o: o}
	for range 3 * anchorTries {
		m.Update(overlayTick{gen: o.gen})
		if o.asked {
			// A timeout left from an earlier question changes nothing.
			m.Update(anchorTimeout{o.anchorQ - 1})
			if !o.asked {
				t.Fatal("a stale timeout ended the question")
			}
			// While the question is out, F3 is its answer, not a key.
			if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyF3}); cmd != nil {
				t.Error("F3 went on while a question was out")
			}
			m.Update(anchorTimeout{o.anchorQ})
		}
	}
	if o.anchorN != anchorTries || o.anchoring || m.View().Cursor != nil {
		t.Errorf("asked %d times, anchoring %v, cursor %v", o.anchorN, o.anchoring, m.View().Cursor)
	}
}

// inlineModel is a fixed inline frame.
type inlineModel struct{ content string }

func (m inlineModel) Init() tea.Cmd                       { return nil }
func (m inlineModel) Update(tea.Msg) (tea.Model, tea.Cmd) { return m, nil }
func (m inlineModel) View() tea.View                      { return tea.NewView(m.content) }

// With the terminal's background known, iTerm2 images are laid on it and
// the tag under them is left in place, so a terminal that draws nothing
// (VS Code with images off) still shows the tag.
func TestOverlayKeepsTagUnderOpaqueImage(t *testing.T) {
	o := NewOverlay(envOf("TERM_PROGRAM", "vscode"))
	o.holding, o.top, o.rows, o.cols = false, 1, 24, 80
	mark := markSeg(tagMarks()["grok-light"]).s
	blank := ansi.CursorPosition(3, 2) + "  " + ansi.CursorPosition(3, 2)
	if seq := o.frame(tea.NewView("x\n  " + mark)); !strings.Contains(seq, blank) {
		t.Errorf("background unknown: the cells should be blanked in %q", seq[:min(len(seq), 60)])
	}
	o.imgs["grok-light"] = "stale"
	m := &overlayModel{inner: inlineModel{"x\n  " + mark}, o: o}
	m.Update(tea.BackgroundColorMsg{Color: color.RGBA{0x10, 0x10, 0x20, 0xff}})
	if o.drawn != "" || len(o.imgs) != 0 {
		t.Fatal("the background didn't clear the drawn frame and the images")
	}
	seq := o.frame(tea.NewView("x\n  " + mark))
	if seq == "" || strings.Contains(seq, blank) {
		t.Fatalf("background known: drew %q", seq[:min(len(seq), 60)])
	}
	img := o.imgs["grok-light"]
	data, _ := base64.StdEncoding.DecodeString(img[strings.Index(img, ":")+1 : len(img)-1])
	im, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := im.At(0, 0).RGBA(); a != 0xffff {
		t.Error("the image isn't opaque")
	}
	// Half-covered white on the background comes out halfway between.
	half := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	half.SetNRGBA(0, 0, color.NRGBA{0xff, 0xff, 0xff, 0x80})
	var buf bytes.Buffer
	_ = png.Encode(&buf, half)
	mixed, _ := png.Decode(bytes.NewReader(opaquePNG(buf.Bytes(), color.RGBA{0, 0, 0, 0xff})))
	if c := color.NRGBAModel.Convert(mixed.At(0, 0)).(color.NRGBA); c.R != 0x80 || c.A != 0xff {
		t.Errorf("half white on black is %v", c)
	}
}

func TestOverlaySixel(t *testing.T) {
	o := NewOverlay(envOf("TERM", "foot"))
	o.holding, o.top, o.rows, o.cols = false, 1, 24, 80
	mark := markSeg(tagMarks()["claude"]).s
	if o.frame(tea.NewView(mark)) != "" {
		t.Error("drew before the terminal said it draws Sixel")
	}
	m := &overlayModel{inner: PanelModel{P: NewPanel(context.Background(), &fakePanel{}, NewTheme(true), TabHarnesses, "", nil)}, o: o}
	m.Update(uv.CellSizeEvent{Width: 9, Height: 20})
	m.Update(uv.PrimaryDeviceAttributesEvent{62, 4, 22})
	m.Update(tea.BackgroundColorMsg{Color: color.RGBA{0x10, 0x10, 0x20, 0xff}})
	o.drawn = ""
	seq := o.frame(tea.NewView(mark))
	if !strings.Contains(seq, "\x1bP0;1;0q\"1;1;18;18") {
		t.Fatalf("sixel header (18×18 for 9×20 cells) missing in %q", seq[:min(len(seq), 60)])
	}
	// No DA1 Sixel: nothing.
	o2 := NewOverlay(envOf("TERM", "xterm-256color"))
	o2.holding, o2.top, o2.rows, o2.cols = false, 1, 24, 80
	m2 := &overlayModel{inner: m.inner, o: o2}
	m2.Update(uv.CellSizeEvent{Width: 9, Height: 20})
	m2.Update(uv.PrimaryDeviceAttributesEvent{62, 22})
	if o2.frame(tea.NewView(mark)) != "" {
		t.Error("drew Sixel on a terminal without it")
	}
}

// xterm answers DA1 but not CSI 16 t unless allowWindowOps is on: the
// cell size then comes from the tty's window size.
func TestOverlayCellSizeFallback(t *testing.T) {
	old := cellSize
	defer func() { cellSize = old }()
	cellSize = func() (int, int) { return 8, 17 }
	o := NewOverlay(envOf("TERM", "xterm"))
	o.holding, o.top, o.rows, o.cols = false, 1, 24, 80
	m := &overlayModel{inner: PanelModel{P: NewPanel(context.Background(), &fakePanel{}, NewTheme(true), TabHarnesses, "", nil)}, o: o}
	m.Update(uv.PrimaryDeviceAttributesEvent{63, 1, 2, 4, 6})
	if !strings.Contains(o.frame(tea.NewView(markSeg(tagMarks()["claude"]).s)), "\x1bP0;1;0q\"1;1;16;12") {
		t.Errorf("no image from the fallback cell size (%d×%d)", o.cellW, o.cellH)
	}
	// An answer to CSI 16 t wins over the fallback.
	o2 := NewOverlay(envOf("TERM", "xterm"))
	m2 := &overlayModel{inner: m.inner, o: o2}
	m2.Update(uv.CellSizeEvent{Width: 10, Height: 22})
	m2.Update(uv.PrimaryDeviceAttributesEvent{63, 4})
	m2.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if o2.cellW != 10 || o2.cellH != 22 {
		t.Errorf("cell %d×%d, want the terminal's 10×22", o2.cellW, o2.cellH)
	}
}

// decodeSixel turns sixelImage's output back into pixels.
func decodeSixel(t *testing.T, s string) *image.RGBA {
	t.Helper()
	m := regexp.MustCompile(`^\x1bP0;1;0q"1;1;(\d+);(\d+)`).FindStringSubmatch(s)
	if m == nil || !strings.HasSuffix(s, "\x1b\\") {
		t.Fatalf("not a sixel image: %q", s[:min(len(s), 40)])
	}
	w, _ := strconv.Atoi(m[1])
	h, _ := strconv.Atoi(m[2])
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	body := s[len(m[0]) : len(s)-2]
	pal := map[int]color.RGBA{}
	cur, x, band := 0, 0, 0
	num := func(i int) (int, int) {
		j := i
		for j < len(body) && body[j] >= '0' && body[j] <= '9' {
			j++
		}
		n, _ := strconv.Atoi(body[i:j])
		return n, j
	}
	put := func(c byte, n int) {
		bits := int(c) - 63
		for k := 0; k < n; k++ {
			for b := 0; b < 6; b++ {
				if bits&(1<<b) != 0 {
					img.Set(x, band*6+b, pal[cur])
				}
			}
			x++
		}
	}
	for i := 0; i < len(body); {
		switch c := body[i]; {
		case c == '#':
			n, j := num(i + 1)
			if j < len(body) && body[j] == ';' {
				var v [4]int
				k := j
				for q := 0; q < 4; q++ {
					v[q], k = num(k + 1)
				}
				pal[n] = color.RGBA{uint8(v[1] * 255 / 100), uint8(v[2] * 255 / 100), uint8(v[3] * 255 / 100), 255}
				i = k
				continue
			}
			cur, i = n, j
		case c == '!':
			n, j := num(i + 1)
			put(body[j], n)
			i = j + 1
		case c == '$':
			x, i = 0, i+1
		case c == '-':
			x, band, i = 0, band+1, i+1
		case c >= 63 && c <= 126:
			put(c, 1)
			i++
		default:
			t.Fatalf("unexpected %q at %d", c, i)
		}
	}
	return img
}

func TestSixelImage(t *testing.T) {
	b, _ := logoFS.ReadFile("logos/claude.png")
	src, _ := png.Decode(bytes.NewReader(b))
	bg := color.RGBA{0x10, 0x10, 0x20, 0xff}
	img := decodeSixel(t, sixelImage(src, 20, 18, bg, true))
	if img.Bounds().Dx() != 20 || img.Bounds().Dy() != 18 {
		t.Fatalf("size %v", img.Bounds())
	}
	// Every pixel is set (nothing shows through), the corners are the
	// background, and the middle is the logo's orange.
	for y := 0; y < 18; y++ {
		for x := 0; x < 20; x++ {
			if img.RGBAAt(x, y).A == 0 {
				t.Fatalf("pixel %d,%d unset", x, y)
			}
		}
	}
	c := img.RGBAAt(0, 0)
	if c.R > 0x40 || c.B > 0x40 {
		t.Errorf("corner %v, want the background", c)
	}
	mid := img.RGBAAt(10, 9)
	if mid.R < 0x99 || mid.B > mid.R {
		t.Errorf("middle %v, want the logo's colour", mid)
	}
	// The background is the terminal's own colour, not the cube's
	// nearest shade (which would be a visible box).
	if d := func(a, b uint8) int { return max(int(a)-int(b), int(b)-int(a)) }; d(c.R, bg.R) > 3 || d(c.G, bg.G) > 3 || d(c.B, bg.B) > 3 {
		t.Errorf("corner %v, want the background %v itself", c, bg)
	}
	// With the background only guessed, the pixels the logo leaves
	// aren't drawn at all.
	img = decodeSixel(t, sixelImage(src, 20, 18, color.Black, false))
	if img.RGBAAt(0, 0).A != 0 {
		t.Errorf("corner %v drawn on a guessed background", img.RGBAAt(0, 0))
	}
	if mid := img.RGBAAt(10, 9); mid.R < 0x99 || mid.A == 0 {
		t.Errorf("middle %v, want the logo's colour", mid)
	}
}

func TestITermImage(t *testing.T) {
	s := itermImage([]byte("png"))
	if s != "\x1b]1337;File=inline=1;size=3;width=2;height=1;preserveAspectRatio=1;doNotMoveCursor=1:cG5n\a" {
		t.Errorf("%q", s)
	}
}

func TestOverlayDuringTypingAndScrollback(t *testing.T) {
	o := NewOverlay(envOf("TERM_PROGRAM", "iTerm.app"))
	o.holding, o.top, o.rows, o.cols = false, 10, 30, 90
	mark := markSeg(tagMarks()["claude"]).s
	m := &overlayModel{inner: inlineModel{"heading\n" + mark + " Claude\nfooter"}, o: o}
	_, cmd := m.Update(tea.KeyPressMsg{Text: "a"})
	if cmd == nil {
		t.Fatal("no initial timer")
	}
	gen := o.gen
	for range 50 {
		m.Update(tea.KeyPressMsg{Text: "b"})
	}
	if o.gen != gen {
		t.Fatal("continuous input starved image timer")
	}
	_, paint := m.Update(overlayTick{gen})
	if paint == nil {
		t.Fatal("no image after typing")
	}
	if seq := o.frame(tea.NewView("different Esc pose\n" + mark + " Claude\nfooter")); seq != "" {
		t.Fatal("retransmitted PNG for unrelated animation")
	}
	if seq := o.frame(tea.NewView("heading\n" + mark + " selected\nfooter")); seq == "" {
		t.Fatal("did not redraw changed logo row")
	}
	m.inner = inlineModel{strings.Repeat("menu\n", 26)}
	m.View()
	if o.top != 4 {
		t.Fatalf("lost scroll before next tick: %d", o.top)
	}
	theme := NewTheme(true).WithLogos(PixelLogos()).WithTranscript(o)
	route := engine.Route{Harness: "claude", Model: "sonnet"}
	for _, s := range []string{theme.LaunchText(route, "here", "r-one", false, 80), theme.SessionRuleText(route)} {
		if strings.Count(s, "]1337;File=") != 1 || !strings.Contains(s, "\x1b7\x1b[2D") || !strings.Contains(s, "\a\x1b8") {
			t.Fatal("scrollback printed plain initials or lost cursor")
		}
	}
	if s := NewTheme(true).LaunchText(route, "here", "r-one", false, 80); strings.Contains(s, "]1337;") {
		t.Fatal("forced images on text terminal")
	}
}

func TestOverlayWaitsForTextRedraw(t *testing.T) {
	o := NewOverlay(envOf("TERM_PROGRAM", "iTerm.app"))
	o.holding, o.top, o.rows, o.cols = false, 1, 30, 90
	mark := markSeg(tagMarks()["claude"]).s
	m := &overlayModel{inner: inlineModel{mark + "\nfirst animation frame"}, o: o}
	m.View()
	_, next := m.Update(overlayTick{gen: o.gen})
	if next == nil || !o.pending || o.drawn != "" {
		t.Fatal("raw image raced the upcoming text frame")
	}
	o.changed = time.Time{}
	m.inner = inlineModel{mark + "\nanother animation frame"}
	m.View()
	m.Update(overlayTick{gen: o.gen})
	if o.drawn == "" {
		t.Fatal("animation starved the paint")
	}
	m.inner = inlineModel{"menu"}
	m.View()
	m.inner = inlineModel{mark}
	m.View()
	if o.drawn != "" {
		t.Fatal("rapid changes left a stale image signature")
	}
}

func TestOverlayHeightChangeRedraw(t *testing.T) {
	o := NewOverlay(envOf("TERM_PROGRAM", "iTerm.app"))
	o.holding, o.top, o.rows, o.cols = false, 1, 40, 60
	mark := markSeg(tagMarks()["claude"]).s
	for _, s := range []string{mark, mark + "\nhelp", mark} {
		if o.frame(tea.NewView(s)) == "" {
			t.Fatal("inline height change erased image")
		}
	}
}

func TestOverlayClippedRows(t *testing.T) {
	o := NewOverlay(envOf("TERM_PROGRAM", "iTerm.app"))
	o.holding, o.top, o.rows, o.cols = false, 4, 12, 80
	mark := markSeg(tagMarks()["claude"]).s
	v := tea.NewView(mark + strings.Repeat("\n", 12) + "   " + mark + "\nfooter")
	seq := o.frame(v)
	if strings.Count(seq, "]1337;File=") != 1 || !strings.Contains(seq, ansi.CursorPosition(4, 11)) {
		t.Fatal("expected only the visible logo at row 11")
	}
}
