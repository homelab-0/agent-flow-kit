package drive

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// pad records the calls a parsed line makes.
type pad struct{ calls []string }

func (p *pad) add(a ...any) error {
	p.calls = append(p.calls, strings.TrimSuffix(fmt.Sprintln(a...), "\n"))
	return nil
}

func (p *pad) Move(_ context.Context, x, y int) error { return p.add("move", x, y) }
func (p *pad) Click(_ context.Context, x, y int, b string, n int) error {
	return p.add("click", x, y, b, n)
}
func (p *pad) Drag(_ context.Context, a, b, x, y int) error { return p.add("drag", a, b, x, y) }
func (p *pad) Scroll(_ context.Context, x, y, dx, dy int) error {
	return p.add("scroll", x, y, dx, dy)
}
func (p *pad) Type(_ context.Context, s string) error  { return p.add("type", s) }
func (p *pad) Press(_ context.Context, s string) error { return p.add("press", s) }
func (p *pad) Release() error                          { return p.add("release") }

func TestParseActions(t *testing.T) {
	for line, want := range map[string]string{
		"move 0 0":              "move 0 0",
		"move 99 79":            "move 99 79",
		"click 1 2":             "click 1 2 left 1",
		"click 1 2 right":       "click 1 2 right 1",
		"click 1 2 x2":          "click 1 2 left 2",
		"click  1  2 middle x3": "click 1 2 middle 3",
		"drag 1 2 3 4":          "drag 1 2 3 4",
		"scroll 5 6 0 -7":       "scroll 5 6 0 -7",
		"scroll 5 6 -100 100":   "scroll 5 6 -100 100",
		`type "h\u00e9 \"q\""`:  `type hé "q"`,
		`type "a\x41\n"`:        "type aA\n",
		`type " "`:              "type  ",
		"press enter":           "press enter",
		"press ctrl+shift+t":    "press ctrl+shift+t",
		"press delete at 99 79": "press delete",
		`type at 1 2 "a at 3"`:  "type a at 3",
		"press ctrl++":          "press ctrl++",
		"press super":           "press super",
	} {
		if strings.Contains("click drag press", line[:4]) {
			if c, err := parse(line, 100, 80); err == nil || !strings.Contains(err.Error(), "in quotes") {
				t.Errorf("%q without what it does: %+v %v", line, c, err)
			}
			line += ` "the \"x\" button"`
		}
		c, err := parse(line, 100, 80)
		if err != nil || c.do == nil || strings.HasSuffix(line, `button"`) && (c.what != `the "x" button` || strings.Contains(c.bare, "button")) {
			t.Errorf("%q: %+v %v", line, c, err)
			continue
		}
		p := &pad{}
		if err := c.do(context.Background(), p); err != nil || len(p.calls) != 1 || p.calls[0] != want {
			t.Errorf("%q made %q, want %q", line, p.calls, want)
		}
	}
}

func TestParseWordsAndWaits(t *testing.T) {
	for _, verb := range []string{"say", "ask", "confirm", "done"} {
		c, err := parse(verb+` "some words"`, 100, 80)
		if err != nil || c.verb != verb || c.text != "some words" || c.do != nil {
			t.Errorf("%s: %+v %v", verb, c, err)
		}
	}
	c, err := parse("wait 250", 100, 80)
	if err != nil || c.pause != 250*time.Millisecond || c.do != nil {
		t.Errorf("wait: %+v %v", c, err)
	}
}

func TestParseRefuses(t *testing.T) {
	for _, line := range []string{
		"", "move 100 0", "move 0 80", "move -1 0", "move +1 0", "move 1", "move 1 2 3", "move 1.5 2",
		"move 99999999999999999999 1", "click 100 0", "click 1", "click 1 2 up", "click 1 2 x4",
		"click 1 2 x2 left", "drag 1 2 3", "drag 1 2 100 4", "scroll 1 1 0 101", "scroll 1 1 -101 0",
		"scroll -1 1 0 0", "wait 10001", "wait -1", "type hi", `type "a" "b"`, `type "a`, "type `a`",
		"type 'a'", `type ""`, `type "\u0000"`, `type "\r"`, `type "\xff"`, "type \"\xff\"", "press",
		"press ctrl+", "press a b", "press hyper+a", `say "  "`, "done", "open x", "Click 1 2",
		"click\t1 2", `click 100 0 "x"`, `click 1 "x"`, `click 1 2 up "x"`, `click 1 2 x4 "x"`, `click 1 2 x2 left "x"`,
		`drag 1 2 3 "x"`, `drag 1 2 100 4 "x"`, `press "x"`, `press ctrl+ "x"`, `press a b "x"`, `press hyper+a "x"`,
		`press a at 100 1 "x"`, `press a at 1 "x"`, `press at 1 2 "x"`, `type at 1 80 "a"`, `type at 1 "a"`,
		`click 1 2 ""`, `click 1 2 " . "`, `click 1 2 "a`, `click 1 2 a`, `click 1 2 "a" "b"`, `click 1 2 "a\nb"`, `click 1 2 "s\u200bend"`, "Sure, I will click.", `type "` + strings.Repeat("a", 9000) + `"`,
	} {
		if c, err := parse(line, 100, 80); err == nil {
			t.Errorf("%q parsed: %+v", line, c)
		}
	}
}
