package tui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/png"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// Terminals with iTerm2 inline images or Sixel get real logo images, drawn
// over the logos' tokens (logo_token.go). Bubble Tea's cell renderer can't
// carry either (it drops OSC 1337, and Sixel moves the cursor), so an
// overlay draws them after each frame: it finds each token in the frame's
// text, saves the cursor, moves to the token, draws the image there, and
// puts the cursor back. The tokens stay in the cells underneath, so a logo
// the overlay can't place (the last screen row, a frame it hasn't caught
// up with) still shows as its tag.

// ImageProto is how the overlay draws an image.
type ImageProto string

const (
	ProtoITerm ImageProto = "iterm" // OSC 1337 inline images (iTerm2, WezTerm, Warp)
	ProtoSixel ImageProto = "sixel"
)

// Overlay draws logo images over a program's frames.
type Overlay struct {
	proto ImageProto
	// probing: a Sixel candidate waiting for the terminal's answers.
	probing      bool
	da1          bool // the terminal answered DA1
	sixel        bool // ... and listed Sixel
	forced       bool // AFK_LOGOS=sixel: Sixel whatever the terminal says
	cellW, cellH int
	cellAsked    bool // the terminal answered CSI 16 t
	bg           color.Color

	needles map[string]string // a token as rendered → logo name
	imgs    map[string]string // logo name → its escape sequence

	rows, cols int
	top        int  // the inline frame's first screen row (1-based); 0 unknown
	sized      bool // a window size has arrived
	lost       bool // the inline frame moved in a way the overlay can't follow
	holding    bool // waiting for the cursor position before the first frame
	gen        int
	pending    bool      // one paint timer, even under continuous input
	alt        bool      // last rendered screen
	visible    string    // logo rows in the last requested view
	changed    time.Time // when those rows changed
	drawn      string    // signature of the frame last drawn on

	// Finding an inline frame again (after a resize, or when the
	// terminal didn't say where the program started): the frame is shown
	// with the cursor at its top left, and the terminal is asked where
	// the cursor is.
	anchoring bool
	asked     bool      // a question is out
	anchorH   int       // the frame's height when it was asked
	anchorN   int       // questions asked since the frame was lost
	anchorQ   int       // questions asked in all, so a late timeout can't end a newer one
	shownAt   time.Time // when the frame with the cursor at its top left was due
}

// anchorTries is how often the overlay asks where an inline frame is
// before it leaves the logos as their tags.
const anchorTries = 3

// anchorSettle is how long the cursor is at the frame's top left before
// the terminal is asked: more than two frames at the slowest frame rate.
var anchorSettle = 250 * time.Millisecond

// NewOverlay is the overlay for this terminal, or nil when it draws no
// images this way: kitty-placeholder terminals, tmux, NO_COLOR and
// AFK_LOGOS=text|pixel|kitty never get one. iTerm2, WezTerm, Warp, VS Code
// (and Cursor and the other VS Code forks, with images turned on) and
// JetBrains IDEs use iTerm2 images (Warp shows no kitty placeholders).
// Any other terminal is asked whether it draws Sixel.
func NewOverlay(getenv func(string) string) *Overlay {
	mode := strings.ToLower(getenv("AFK_LOGOS"))
	switch mode {
	case "text", "off", "pixel", "blocks", "kitty":
		return nil
	}
	if getenv("NO_COLOR") != "" || getenv("TMUX") != "" || strings.HasPrefix(getenv("TERM"), "screen") {
		return nil
	}
	if mode != "iterm" && mode != "sixel" && DetectLogos(getenv) != LogosImage {
		return nil // kitty images already, or none at all
	}
	o := &Overlay{needles: map[string]string{}, imgs: map[string]string{}, holding: true}
	prog := getenv("TERM_PROGRAM")
	switch {
	case mode == "iterm", mode != "sixel" && (getenv("LC_TERMINAL") == "iTerm2" || prog == "iTerm.app" || prog == "WezTerm" || prog == "WarpTerminal" || prog == "vscode" || getenv("TERMINAL_EMULATOR") == "JetBrains-JediTerm"):
		o.proto = ProtoITerm
	default:
		// Asked at start: does it draw Sixel, and how big is a cell?
		o.proto, o.probing, o.sixel, o.forced = ProtoSixel, true, mode == "sixel", mode == "sixel"
	}
	// Two logos with the same token can't be told apart: neither is drawn.
	twice := map[string]bool{}
	for name, m := range tagMarks() {
		n := markSeg(m).s
		if _, ok := o.needles[n]; ok {
			twice[n] = true
		}
		o.needles[n] = name
	}
	for n := range twice {
		delete(o.needles, n)
	}
	return o
}

// cellSize is the fallback for a cell's size in pixels; tests replace it.
var cellSize = ttyCellSize

// Proto is how the overlay draws.
func (o *Overlay) Proto() ImageProto { return o.proto }

// The overlay's own messages.
type (
	overlayTick    struct{ gen int }
	overlayRelease struct{}
	// anchorTimeout ends question q about the cursor unanswered.
	anchorTimeout struct{ q int }
)

// WithOverlay wraps a program's model so its frames get logo images. A nil
// overlay returns m unchanged.
func WithOverlay(m tea.Model, o *Overlay) tea.Model {
	if o == nil {
		return m
	}
	return &overlayModel{inner: m, o: o}
}

type overlayModel struct {
	inner tea.Model
	o     *Overlay
	// While the first frame is held back, nothing the inner model draws
	// is on screen, so a wait for its alerts to have been seen can't end.
	// acks are the waits that ended during the hold, and first is when
	// the hold ended: a wait that ends less than ackAfter after that
	// began before anything was drawn. Each starts over from the first
	// frame, whichever wait it is.
	acks  []alertsDrawnMsg
	first time.Time
}

func (m *overlayModel) Init() tea.Cmd {
	cmds := []tea.Cmd{m.inner.Init(), tea.RequestCursorPosition, tea.RequestBackgroundColor,
		tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg { return overlayRelease{} })}
	if m.o.probing {
		// Cell size in pixels, then DA1, which every terminal answers.
		cmds = append(cmds, tea.Raw("\x1b[16t"+ansi.RequestPrimaryDeviceAttributes))
	}
	return tea.Batch(cmds...)
}

func (m *overlayModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	o := m.o
	again := func(a alertsDrawnMsg, in time.Duration) tea.Cmd {
		return tea.Tick(in, func(time.Time) tea.Msg { return a })
	}
	held := o.holding
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		// A cursor on the top row is answered as CSI 1;1R, which is also
		// F3: while a question is out, that F3 is the answer.
		if (o.asked || o.holding) && msg.Code == tea.KeyF3 && msg.Mod == 0 {
			return m, nil
		}
	case alertsDrawnMsg:
		if o.holding {
			m.acks = append(m.acks, msg)
			return m, nil
		}
		if on := time.Since(m.first); !m.first.IsZero() && on < ackAfter {
			// On screen for less than the wait: the rest of it is
			// waited out.
			return m, again(msg, ackAfter-on)
		}
	case tea.CursorPositionMsg:
		switch {
		case o.holding:
			o.top, o.holding = msg.Y+1, false
		case o.anchoring && o.asked:
			// The cursor sat at the frame's top left. A frame that grew
			// since may have scrolled, so then it is asked again.
			if frameHeight(m.inner.View()) == o.anchorH {
				o.top, o.lost, o.anchoring, o.drawn = msg.Y+1, false, false, ""
			}
			o.asked = false
			return m, m.schedule()
		}
	case overlayRelease:
		o.holding = false
	case anchorTimeout:
		if o.asked && o.anchorQ == msg.q {
			o.asked = false
			return m, m.schedule()
		}
		return m, nil
	case uv.CellSizeEvent:
		o.cellW, o.cellH, o.cellAsked = msg.Width, msg.Height, true
		return m, m.schedule()
	case uv.PrimaryDeviceAttributesEvent:
		o.da1 = true
		for _, a := range msg {
			o.sixel = o.sixel || a == 4
		}
		o.probing = false
		if !o.cellAsked && o.cellW == 0 {
			// DA1 comes after CSI 16 t, so that went unanswered.
			o.cellW, o.cellH = cellSize()
		}
		return m, m.schedule()
	case tea.BackgroundColorMsg:
		o.bg = msg.Color
		o.imgs = map[string]string{} // images are laid on it
		o.drawn = ""
	case tea.WindowSizeMsg:
		if o.sized && (msg.Width != o.cols || msg.Height != o.rows) {
			// The inline frame reflows somewhere new: ask where again.
			o.lost, o.anchorN, o.asked = true, 0, false
			o.imgs = map[string]string{}
		}
		o.rows, o.cols, o.sized = msg.Height, msg.Width, true
		if !o.cellAsked && o.da1 {
			o.cellW, o.cellH = cellSize() // a font change resizes too
		}
	case overlayTick:
		if msg.gen != o.gen {
			return m, nil
		}
		o.pending = false
		v := m.inner.View()
		if o.needsAnchor(v) {
			if !o.anchoring {
				// Show the frame with the cursor at its top left first.
				o.anchoring, o.shownAt = true, time.Now()
				return m, m.schedule()
			}
			if !o.asked {
				// The question goes out ahead of the next frame, so it
				// waits until a frame (10 a second over SSH) has drawn
				// the cursor where it should be.
				if wait := anchorSettle - time.Since(o.shownAt); wait > 0 {
					gen := o.gen
					return m, tea.Tick(wait, func(time.Time) tea.Msg { return overlayTick{gen} })
				}
				o.asked, o.anchorH = true, frameHeight(v)
				o.anchorN++
				o.anchorQ++
				q := o.anchorQ
				return m, tea.Batch(tea.RequestCursorPosition,
					tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg { return anchorTimeout{q} }))
			}
			return m, nil
		}
		// The renderer flushes raw bytes before its text. Wait at least
		// one frame at 10 FPS after the logo rows change, or a clear
		// and redraw can immediately erase the images we just sent.
		if time.Since(o.changed) < 110*time.Millisecond {
			return m, m.schedule()
		}
		if seq := o.frame(v); seq != "" {
			return m, tea.Raw(seq)
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.inner, cmd = m.inner.Update(msg)
	if held && !o.holding {
		// The first frame is drawn from here on.
		m.first = time.Now()
		for _, a := range m.acks {
			cmd = tea.Batch(cmd, again(a, ackAfter))
		}
		m.acks = nil
	}
	return m, tea.Batch(cmd, m.schedule())
}

// schedule draws on the frame once the renderer has written it: Bubble
// Tea writes raw output before each frame, so the images go out on a
// later tick than the frame they belong to.
func (m *overlayModel) schedule() tea.Cmd {
	// Restarting the timer for every event starved it whenever the
	// renderer received input faster than one event every 60ms.
	if m.o.pending {
		return nil
	}
	m.o.pending = true
	m.o.gen++
	gen := m.o.gen
	return tea.Tick(60*time.Millisecond, func(time.Time) tea.Msg { return overlayTick{gen} })
}

func (m *overlayModel) View() tea.View {
	if m.o.holding {
		return tea.NewView("") // the cursor still marks where the frame starts
	}
	v := m.inner.View()
	o := m.o
	if v.AltScreen != o.alt {
		o.alt, o.drawn = v.AltScreen, ""
		o.anchoring, o.asked = false, false
		if !v.AltScreen {
			o.lost, o.anchorN = true, 0
		}
	}
	// A tall menu can scroll the frame and disappear before a paint
	// tick. Keep track of the origin on each rendered frame.
	o.scroll(v)
	if sig := o.logoRows(v); sig != o.visible {
		o.visible, o.changed, o.drawn = sig, time.Now(), ""
	}
	if m.o.anchoring && v.Cursor == nil && !v.AltScreen {
		// Bubble Tea leaves the cursor where the frame says, so the
		// terminal's answer is the frame's top row.
		c := tea.NewCursor(0, 0)
		c.Blink = false
		v.Cursor = c
	}
	return v
}

// needsAnchor reports whether an inline frame's place on screen has to be
// asked for before images can go on it.
func (o *Overlay) needsAnchor(v tea.View) bool {
	if v.AltScreen || !o.ready() || o.holding || o.rows == 0 {
		o.anchoring = false
		return false
	}
	if (!o.lost && o.top != 0) || (o.anchorN >= anchorTries && !o.asked) {
		// Placed, or the terminal doesn't say where its cursor is: the
		// logos stay as their tags.
		o.anchoring = false
		return false
	}
	return true
}

// frameHeight is how many rows a frame takes.
func frameHeight(v tea.View) int { return strings.Count(v.Content, "\n") + 1 }

// Inner is the wrapped model.
func (m *overlayModel) Inner() tea.Model { return m.inner }

// ready reports whether the overlay can draw at all.
func (o *Overlay) ready() bool {
	switch o.proto {
	case ProtoITerm:
		return true
	case ProtoSixel:
		return o.sixel && o.cellW > 0 && o.cellH >= 6
	}
	return false
}

// place is a logo at a frame position (0-based row and cell column).
type place struct {
	name     string
	row, col int
}

// locate finds every logo token in a frame's text.
func (o *Overlay) locate(content string) []place {
	var out []place
	for row, l := range strings.Split(content, "\n") {
		for needle, name := range o.needles {
			from := 0
			for {
				i := strings.Index(l[from:], needle)
				if i < 0 {
					break
				}
				at := from + i
				out = append(out, place{name: name, row: row, col: ansi.StringWidth(l[:at])})
				from = at + len(needle)
			}
		}
	}
	return out
}

func (o *Overlay) scroll(v tea.View) {
	if !v.AltScreen && !o.lost && o.top > 0 && o.rows > 0 {
		o.top = min(o.top, max(1, o.rows-frameHeight(v)+1))
	}
}

func (o *Overlay) logoRows(v tea.View) string {
	sum := fnv.New64a()
	// The inline renderer clears and rebuilds the whole frame when
	// it grows or shrinks, even for a change below every logo.
	fmt.Fprintf(sum, "%v|%d|%d|%d|", v.AltScreen, o.rows, o.cols, frameHeight(v))
	// A blink or a moving mascot elsewhere on screen must not resend
	// every PNG. Include the entire logo row so selection changes repaint.
	for i, row := range strings.Split(v.Content, "\n") {
		for needle := range o.needles {
			if strings.Contains(row, needle) {
				fmt.Fprintf(sum, "%d|%s\n", i, row)
				break
			}
		}
	}
	return fmt.Sprintf("%x", sum.Sum64())
}

// frame is the escape sequence drawing the logos on v, or "" when there
// is nothing new to draw.
func (o *Overlay) frame(v tea.View) string {
	if !o.ready() || o.holding || o.rows == 0 {
		return ""
	}
	top := 1
	if !v.AltScreen {
		if o.lost || o.top == 0 {
			return ""
		}
		// A frame taller than the room below it scrolls the screen up;
		// it never comes back down.
		o.scroll(v)
		// The inline renderer discards leading rows of an oversized
		// frame. The first visible row then lands on screen row 1.
		top = o.top - max(0, frameHeight(v)-o.rows)
	}
	sig := fmt.Sprintf("%d|%s", top, o.logoRows(v))
	if sig == o.drawn {
		return ""
	}
	o.drawn = sig
	var b strings.Builder
	for _, p := range o.locate(v.Content) {
		row := top + p.row
		// Never on the last row: an image there could scroll the screen.
		if row < 1 || row >= o.rows || p.col+2 > o.cols {
			continue
		}
		img := o.image(p.name)
		if img == "" {
			continue
		}
		pos := ansi.CursorPosition(p.col+1, row)
		b.WriteString("\x1b7\x1b[m" + pos)
		if (o.proto == ProtoSixel && !o.forced) || (o.proto == ProtoITerm && o.bg == nil) {
			// Blank the cells first. An iTerm2 image whose background
			// isn't known has transparent pixels the tag would show
			// through; one laid on a known background covers the tag
			// itself, so a terminal that draws nothing still shows it.
			// A Sixel image is a whole number of 6-pixel bands, so it
			// can stop short of the cell's foot, and the tag showed
			// in the rows left; the terminal said it draws Sixel. One
			// told to (AFK_LOGOS=sixel) may draw nothing: its tags stay.
			b.WriteString("  " + pos)
		}
		b.WriteString(img)
		b.WriteString("\x1b8")
	}
	return b.String()
}

// stamp is for lines printed directly between Bubble Tea programs.
// The overlay cannot revisit scrollback. Advance two cells first, then
// paint over them and restore the cursor. Spaces after an image erase it.
func (o *Overlay) stamp(s string) string {
	if o == nil || o.proto != ProtoITerm {
		return s
	}
	for token, name := range o.needles {
		if !strings.Contains(s, token) {
			continue
		}
		if img := o.image(name); img != "" {
			under := token
			if o.bg == nil {
				under = "  "
			}
			return strings.Replace(s, token, under+"\x1b7\x1b[2D"+img+"\x1b8", 1)
		}
	}
	return s
}

// image is a logo's escape sequence, made once.
func (o *Overlay) image(name string) string {
	if s, ok := o.imgs[name]; ok {
		return s
	}
	b, err := logoFS.ReadFile("logos/" + name + ".png")
	if err != nil {
		return ""
	}
	var s string
	switch o.proto {
	case ProtoITerm:
		if o.bg != nil {
			b = opaquePNG(b, o.bg)
		}
		s = itermImage(b)
	case ProtoSixel:
		img, err := png.Decode(bytes.NewReader(b))
		if err == nil {
			s = sixelImage(img, 2*o.cellW, o.cellH/6*6, o.bg, o.bg != nil)
		}
	}
	o.imgs[name] = s
	return s
}

// itermImage is an iTerm2 inline image filling 2×1 cells. The cursor
// stays where it was (doNotMoveCursor, iTerm2 3.5 and WezTerm); the
// overlay puts it back either way.
// sixelBack is the colour entry of the terminal's background, after the
// cube's 216; sixelNone marks a pixel that isn't drawn.
const (
	sixelBack = 216
	sixelNone = -1
)

func itermImage(pngData []byte) string {
	return fmt.Sprintf("\x1b]1337;File=inline=1;size=%d;width=2;height=1;preserveAspectRatio=1;doNotMoveCursor=1:%s\a",
		len(pngData), base64.StdEncoding.EncodeToString(pngData))
}

// sixelImage is img scaled to fit w×h pixels (h a multiple of 6, so it
// stays inside its cell row) as Sixel. Colours come from a 6×6×6 cube,
// which is plenty for a 2-cell logo. With solid, bg is the terminal's
// own background and fills the pixels the logo leaves, in a colour entry
// of its own: the cube's nearest shade would show as a box. Without it
// bg is a guess: the logo's edges are blended on it and the pixels the
// logo leaves aren't drawn, so whatever the terminal has there stays.
func sixelImage(img image.Image, w, h int, bg color.Color, solid bool) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	if bg == nil {
		bg = color.Black
	}
	// Fit the image, keeping its shape, centred; each pixel averages the
	// source area under it and is laid on bg.
	sb := img.Bounds()
	scale := min(float64(w)/float64(sb.Dx()), float64(h)/float64(sb.Dy()))
	dw, dh := max(int(float64(sb.Dx())*scale), 1), max(int(float64(sb.Dy())*scale), 1)
	ox, oy := (w-dw)/2, (h-dh)/2
	br, bgG, bb, _ := bg.RGBA()
	back := [3]float64{float64(br) / 0xffff, float64(bgG) / 0xffff, float64(bb) / 0xffff}
	level := func(v float64) int { return int(min(max(v, 0), 1)*5 + 0.5) } // 0..5
	idx := make([]int, w*h)
	used := map[int]bool{}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			px, cover := [3]float64(back), 0.0
			if x >= ox && x < ox+dw && y >= oy && y < oy+dh {
				sx0 := sb.Min.X + (x-ox)*sb.Dx()/dw
				sy0 := sb.Min.Y + (y-oy)*sb.Dy()/dh
				sx1 := max(sb.Min.X+(x-ox+1)*sb.Dx()/dw, sx0+1)
				sy1 := max(sb.Min.Y+(y-oy+1)*sb.Dy()/dh, sy0+1)
				a := average(img, image.Rect(sx0, sy0, sx1, sy1))
				px = [3]float64{a.r*a.a + back[0]*(1-a.a), a.g*a.a + back[1]*(1-a.a), a.b*a.a + back[2]*(1-a.a)}
				cover = a.a
			}
			i := level(px[0])*36 + level(px[1])*6 + level(px[2])
			switch {
			case cover < 0.04 && solid:
				i = sixelBack
			case cover < 0.04:
				i = sixelNone
			}
			idx[y*w+x] = i
			used[i] = true
		}
	}
	var s strings.Builder
	// P2=1: pixels no colour sets stay as they are (there are none here).
	fmt.Fprintf(&s, "\x1bP0;1;0q\"1;1;%d;%d", w, h)
	for i := range 216 {
		if used[i] {
			fmt.Fprintf(&s, "#%d;2;%d;%d;%d", i, i/36*20, i/6%6*20, i%6*20)
		}
	}
	if used[sixelBack] {
		pct := func(v float64) int { return int(v*100 + 0.5) }
		fmt.Fprintf(&s, "#%d;2;%d;%d;%d", sixelBack, pct(back[0]), pct(back[1]), pct(back[2]))
	}
	for band := 0; band < h; band += 6 {
		first := true
		for c := range sixelBack + 1 {
			if !used[c] {
				continue
			}
			var row []byte
			any := false
			for x := 0; x < w; x++ {
				bits := 0
				for k := 0; k < 6 && band+k < h; k++ {
					if idx[(band+k)*w+x] == c {
						bits |= 1 << k
					}
				}
				any = any || bits != 0
				row = append(row, byte(63+bits))
			}
			if !any {
				continue
			}
			if !first {
				s.WriteByte('$') // back to the band's start for the next colour
			}
			first = false
			fmt.Fprintf(&s, "#%d%s", c, sixelRLE(row))
		}
		if band+6 < h {
			s.WriteByte('-')
		}
	}
	s.WriteString("\x1b\\")
	return s.String()
}

// sixelRLE compresses runs: !<n><char>.
func sixelRLE(row []byte) string {
	var b strings.Builder
	for i := 0; i < len(row); {
		j := i
		for j < len(row) && row[j] == row[i] {
			j++
		}
		if n := j - i; n > 3 {
			fmt.Fprintf(&b, "!%d%c", n, row[i])
		} else {
			b.Write(row[i:j])
		}
		i = j
	}
	return b.String()
}

// opaquePNG is a logo laid on the terminal's background, so it covers the
// tag under it completely; the logo itself on any error.
func opaquePNG(b []byte, bg color.Color) []byte {
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return b
	}
	r := img.Bounds()
	out := image.NewNRGBA(r)
	br, bgg, bb, _ := bg.RGBA()
	back := color.NRGBA{uint8(br >> 8), uint8(bgg >> 8), uint8(bb >> 8), 255}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			a := int(c.A)
			mix := func(f, k uint8) uint8 { return uint8((int(f)*a + int(k)*(255-a) + 127) / 255) }
			out.SetNRGBA(x, y, color.NRGBA{mix(c.R, back.R), mix(c.G, back.G), mix(c.B, back.B), 255})
		}
	}
	var w bytes.Buffer
	if png.Encode(&w, out) != nil {
		return b
	}
	return w.Bytes()
}
