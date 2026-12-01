package tui

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/session"
)

// A command, path or tool name comes from the model. Escape sequences are
// taken out of a step line, and so are the characters that change the
// direction text is drawn in (which internal/config refuses in a rule's
// name for the same reason), in the live view and in the transcript,
// wherever the step came from.
func TestStepLinesKeepNoDirectionCharacters(t *testing.T) {
	d := session.NewDecoder("codex-items")
	var log session.Log
	for _, ev := range d.Line([]byte(`{"type":"item.completed","item":{"id":"i1","type":"command_execution","command":"cat notes\u202egpj.sh \u2066x\u2069","exit_code":0}}`)) {
		log.Add(ev)
	}
	// A step that was not made by AFK's own decoder.
	log.Add(session.Event{Kind: session.Tool, Step: &session.Step{Name: "Ba\u202esh\x1b[2J", Detail: "echo \u2066x\u2069 \u200f\u061c\u202dgnp.exe", Status: session.StepDone}})
	th := NewTheme(true)
	m := NewRun(true, false, func(context.Context, func(RunEvent)) {})
	m.now, m.started = time.Now, time.Now()
	m.log = log
	for name, s := range map[string]string{"transcript": th.StepsText(log, 12, 80), "live view": m.Render()} {
		if strings.ContainsAny(s, "\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069") || strings.Contains(s, "\x1b[2J") {
			t.Errorf("%s: %q", name, ansi.Strip(s))
		}
		if p := ansi.Strip(s); !strings.Contains(p, "cat notesgpj.sh x") || !strings.Contains(p, "Bash[2J echo x gnp.exe") {
			t.Errorf("%s: %q", name, p)
		}
	}
}

// The tail of a long answer starts wherever liveTail bytes from the end
// fall. These fall inside a character of two, three and four bytes.
func TestAnswerTailCutsInsideACharacter(t *testing.T) {
	cut := 0
	for _, ch := range []string{"é", "日", "😀"} {
		// Every offset the cut can have in a character.
		for pad := 0; pad < len(ch); pad++ {
			for _, end := range []string{"", "\n"} {
				text := strings.Repeat("a", pad) + strings.Repeat(ch, liveTail) + end
				if !utf8.RuneStart(text[len(text)-liveTail]) {
					cut++
				}
				// A wide window shows the whole tail, its first character
				// with it.
				for _, w := range []int{8, 9, 20, 38, 2 * liveTail} {
					lines := answerTail(text, liveLines, w)
					if len(lines) == 0 {
						t.Errorf("%s pad %d w=%d: nothing shown", ch, pad, w)
					}
					for _, l := range lines {
						if strings.ContainsRune(l, utf8.RuneError) || ansi.StringWidth(l) > w || strings.Trim(l, ch) != "" {
							t.Errorf("%s pad %d w=%d: %q…", ch, pad, w, l[:min(len(l), 24)])
						}
					}
				}
			}
		}
	}
	if cut < 6 {
		t.Fatalf("only %d of the texts were cut inside a character", cut)
	}
	// A cut inside the last line's first character, after a newline.
	text := strings.Repeat("é", liveTail/2-1) + "\n" + "x" + strings.Repeat("日", liveTail) + "\n"
	for _, l := range answerTail(text, 3, 20) {
		if strings.ContainsRune(l, utf8.RuneError) || ansi.StringWidth(l) > 20 {
			t.Errorf("%q", l)
		}
	}
}

// Width: nothing the turn adds to the frame is wider than the window.
func TestRunFrameFitsNarrowWindows(t *testing.T) {
	for _, w := range []int{20, 24, 30, 40} {
		m := NewRun(true, false, func(context.Context, func(RunEvent)) {})
		m.now, m.started = time.Now, time.Now()
		m.Update(teaSize(w, 30))
		for i := 0; i < 8; i++ {
			m.Update(runEventMsg{RunEvent{Event: step("", "Read\tthe\nfile", strings.Repeat("日本語/", 20)+"x.go", session.StepStarted)}, true})
		}
		m.Update(runEventMsg{RunEvent{Event: &session.Event{Kind: session.Text, Text: strings.Repeat("日本語 wide and long ", 40) + "\n\tend\ttabs\t" + strings.Repeat("x", 100)}}, true})
		for _, l := range plainLines(m.Render()) {
			if strings.HasPrefix(l, "  ") && ansi.StringWidth(l) > w {
				t.Errorf("width %d: %d cells: %q", w, ansi.StringWidth(l), l)
			}
		}
	}
}
