package tui

import (
	"slices"
	"strings"
	"testing"
)

func TestParseTermReplies(t *testing.T) {
	r := ParseTermReplies([]byte("\x1b[12;1R\x1b[6;17;8t\x1b[?62;4;22c"))
	if r.CursorRow != 12 || r.CellW != 8 || r.CellH != 17 || !r.CellAnswered || !r.DA1 || !r.Sixel {
		t.Errorf("%+v", r)
	}
	// Warp-like: DA1 only, no Sixel, no cursor position.
	r = ParseTermReplies([]byte("\x1b[?1;2c"))
	if r.CursorRow != 0 || !r.DA1 || r.Sixel {
		t.Errorf("%+v", r)
	}
	if AnswersDone([]byte("\x1b[12;1R")) || !AnswersDone([]byte("\x1b[?1;2c")) {
		t.Error("only DA1 ends the wait")
	}
}

func TestLogoCheck(t *testing.T) {
	c := LogoCheck{Mode: LogosImage, Proto: ProtoITerm, Asked: true, Dark: true, Replies: TermReplies{DA1: true}}
	sum := strings.Join(c.Summary(), "\n")
	if !strings.Contains(sum, "iTerm2 inline images") || !strings.Contains(sum, "cursor position no") || !strings.Contains(sum, "route view  tags only") {
		t.Errorf("summary:\n%s", sum)
	}
	for _, cli := range LogoCLIs {
		s := c.Sample(cli)
		if !strings.Contains(s, "]1337;File=inline=1;") || !strings.HasSuffix(s, " "+cli) {
			t.Errorf("%s: no iTerm2 image in %q", cli, s[:min(len(s), 60)])
		}
	}
	c = LogoCheck{Mode: LogosText, Dark: true}
	if s := c.Sample("kimi"); !strings.Contains(s, "KM") || strings.Contains(s, "\x1b]") {
		t.Errorf("text sample %q", s)
	}
	c = LogoCheck{Mode: LogosImage, Proto: ProtoSixel, Asked: true, Replies: TermReplies{CursorRow: 3, DA1: true, Sixel: true, CellW: 9, CellH: 18, CellAnswered: true}}
	if s := c.Sample("grok"); !strings.Contains(s, "\x1bP0;1;0q") {
		t.Errorf("no Sixel in %q", s[:min(len(s), 60)])
	}
	c = LogoCheck{Mode: LogosKittyTmux, Dark: true}
	if s := c.Sample("claude"); !strings.Contains(s, "\x1bPtmux;\x1b\x1b_G") || !strings.Contains(s, placeholder) {
		t.Errorf("no tmux-wrapped kitty image in %q", s[:min(len(s), 60)])
	}
}

// Summary and Sample agree on whether Sixel can be drawn: both use the
// terminal's cell size, else the system's.
func TestLogoCheckSixelSize(t *testing.T) {
	old := cellSize
	defer func() { cellSize = old }()
	for _, c := range []struct {
		name   string
		check  LogoCheck
		system [2]int
		images bool
	}{
		{"forced, no size anywhere", LogoCheck{Mode: LogosImage, Proto: ProtoSixel, Forced: true}, [2]int{0, 0}, false},
		{"forced, system size", LogoCheck{Mode: LogosImage, Proto: ProtoSixel, Forced: true}, [2]int{8, 17}, true},
		// The TUI takes the terminal's answer once it gives one, even an unusable one.
		{"terminal height too small", LogoCheck{Mode: LogosImage, Proto: ProtoSixel, Asked: true, Replies: TermReplies{DA1: true, Sixel: true, CellW: 8, CellH: 3, CellAnswered: true}}, [2]int{9, 18}, false},
		{"listed, system size", LogoCheck{Mode: LogosImage, Proto: ProtoSixel, Asked: true, Replies: TermReplies{DA1: true, Sixel: true}}, [2]int{9, 18}, true},
		{"listed, no size anywhere", LogoCheck{Mode: LogosImage, Proto: ProtoSixel, Asked: true, Replies: TermReplies{DA1: true, Sixel: true}}, [2]int{0, 0}, false},
	} {
		cellSize = func() (int, int) { return c.system[0], c.system[1] }
		sum := strings.Join(c.check.Summary(), "\n")
		drew := strings.Contains(c.check.Sample("claude"), "\x1bP0;1;0q")
		said := strings.Contains(sum, "logos       images")
		if drew != c.images || said != c.images {
			t.Errorf("%s: drew %v, summary says images %v, want %v\n%s", c.name, drew, said, c.images, sum)
		}
	}
}

func TestLogoSamplesCoverEnginesAndFamilies(t *testing.T) {
	c := LogoCheck{Mode: LogosKitty, Dark: true}
	seen := map[string]string{}
	line := func(kind, name, s string) {
		t.Helper()
		if !strings.Contains(s, name) {
			t.Errorf("%s %s: line doesn't name it: %q", kind, name, s)
		}
		i := strings.Index(s, "\x1b[38;2;")
		if i < 0 {
			return
		}
		id := s[i : i+strings.Index(s[i:], "m")]
		if was, ok := seen[id]; ok {
			t.Errorf("%s %s shares its image id with %s", kind, name, was)
		}
		seen[id] = kind + " " + name
	}
	for _, cli := range LogoCLIs {
		line("cli", cli, c.Sample(cli))
	}
	for _, e := range LogoEngines {
		s := c.EngineSample(e)
		line("engine", engineName(e), s)
		if _, ok := brandLogos[e]; ok && !strings.Contains(s, "\x1b_G") {
			t.Errorf("engine %s has a logo but the line draws none", e)
		}
	}
	for _, f := range LogoFamilies() {
		s := c.FamilySample(f)
		line("family", f, s)
		if !strings.Contains(s, "\x1b_G") {
			t.Errorf("family %s: no image drawn", f)
		}
	}
	if s := (LogoCheck{Mode: LogosText}).EngineSample("sglang"); !strings.Contains(s, "SG") {
		t.Errorf("text mode engine line = %q", s)
	}
}

// Every engine AFK has a tag for is in `afk logos`.
func TestLogoEnginesComplete(t *testing.T) {
	for e := range engineCodes {
		if !slices.Contains(LogoEngines, e) {
			t.Errorf("engine %s isn't in LogoEngines", e)
		}
	}
}
