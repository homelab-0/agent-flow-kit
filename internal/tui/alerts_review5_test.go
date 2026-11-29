package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// settle brings the wait for the alerts on screen to its end, and runs
// what the model then reports as shown.
func settle(m *Model) {
	if _, cmd := m.Update(alertsDrawnMsg{m.ackGen}); cmd != nil {
		cmd()
	}
}

func alertComposer(t *testing.T, width, height int) *Model {
	t.Helper()
	f := fixtures(t)
	m := New(f, Options{Width: width, FPS: 30, Dark: true, Compose: true,
		Now: func() time.Time { return frameNow }, Loc: time.UTC, Environ: []string{"PATH=/bin"}})
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	m.Update(previewMsg{f.ex, m.previewFlags(), m.previewGen})
	return m
}

// The terminal is drawn on a timer. A key pressed right as the alerts
// arrive replaces their frame before it is drawn, so an alert counts as
// shown only once it has stayed on screen through the wait.
func TestAnAlertReplacedBeforeItsFrameIsDrawnStaysNew(t *testing.T) {
	m := alertComposer(t, 100, 40)
	shown := 0
	_, cmd := m.Update(poolsMsg{alerts: []string{narrowAlert}, shown: func([]string) { shown++ }})
	if cmd == nil || shown != 0 {
		t.Fatalf("the alert is on screen: a wait should begin and nothing be reported yet (shown %d)", shown)
	}
	first := alertsDrawnMsg{m.ackGen}
	// ? opens the shortcuts, which leave the alert rows out.
	press(m, "?")
	if !m.help || strings.Contains(ansi.Strip(m.Render()), "▲") {
		t.Fatalf("setup: the shortcuts are not open over the alerts:\n%s", ansi.Strip(m.Render()))
	}
	if _, cmd := m.Update(first); cmd != nil {
		cmd()
	}
	if shown != 0 {
		t.Fatal("an alert whose frame the shortcuts replaced was reported as shown")
	}
	// Closed again: the alert is drawn, and a new wait begins. The old
	// wait's message still counts for nothing.
	press(m, "?")
	if m.help || !strings.Contains(ansi.Strip(m.Render()), "▲") {
		t.Fatalf("setup: the alert is not back:\n%s", ansi.Strip(m.Render()))
	}
	if _, cmd := m.Update(first); cmd != nil {
		cmd()
	}
	if shown != 0 {
		t.Fatal("the wait that began before the shortcuts opened reported the alert")
	}
	if settle(m); shown != 1 {
		t.Fatalf("the alert stayed on screen through a wait: reported %d times, want 1", shown)
	}
	if settle(m); shown != 1 || len(m.unshown) != 0 {
		t.Errorf("reported %d times, %d batches left", shown, len(m.unshown))
	}
}

// The wait is real time on the model's own timer.
func TestTheWaitForAnAlertIsATimer(t *testing.T) {
	old := ackAfter
	ackAfter = time.Millisecond
	defer func() { ackAfter = old }()
	m := alertComposer(t, 100, 40)
	shown := 0
	_, cmd := m.Update(poolsMsg{alerts: []string{narrowAlert}, shown: func([]string) { shown++ }})
	if cmd == nil {
		t.Fatal("no wait")
	}
	msg, ok := cmd().(alertsDrawnMsg)
	if !ok {
		t.Fatalf("the wait ends with %T", cmd())
	}
	if _, ack := m.Update(msg); ack == nil {
		t.Fatal("the wait ended and nothing is reported")
	} else if ack(); shown != 1 {
		t.Errorf("reported %d times", shown)
	}
}

// A frame taller than the window loses its top rows. With more alert
// rows than the window has, only the alerts that fit are drawn, a row
// says how many are left, and only what was drawn is reported.
func TestOnlyAlertsTheWindowHasRowsForAreReported(t *testing.T) {
	a := []string{
		"claude: 96% of the 5-hour window used, resets in 40m (read 3h ago)",
		"codex: 85% of the weekly window used, resets in 30h (read 2h ago)",
		"grok: 82% of the weekly window used, resets in 4d 2h (read 1h ago)",
	}
	const width = 36
	m := alertComposer(t, width, 0)
	rows := len(m.theme.alertRows(a[0], composeAlertIndent, width))
	if rows < 2 {
		t.Fatalf("setup: the first alert takes %d rows at %d columns", rows, width)
	}
	// Room for the first alert and the rows that say the rest is left out.
	tail := len(m.theme.alertRows("2 more alerts: a taller window shows them", composeAlertIndent, width))
	height := rows + tail
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	var shown [2]int
	m.Update(poolsMsg{alerts: a[:1], shown: func([]string) { shown[0]++ }})
	m.Update(poolsMsg{alerts: a[1:], shown: func([]string) { shown[1]++ }})
	view := strings.Join(strings.Fields(ansi.Strip(m.Render())), " ")
	if !strings.Contains(view, strings.Join(strings.Fields("▲ "+a[0]), " ")) || strings.Contains(view, "codex:") || strings.Contains(view, "grok:") {
		t.Fatalf("a window of %d rows:\n%s", height, ansi.Strip(m.Render()))
	}
	if !strings.Contains(view, "▲ 2 more alerts: a taller window shows them") {
		t.Errorf("nothing says two alerts are left out:\n%s", ansi.Strip(m.Render()))
	}
	lines := strings.Split(ansi.Strip(m.Render()), "\n")
	if last := lines[max(len(lines)-height, 0):]; !strings.Contains(last[0], "▲ claude:") {
		t.Errorf("the first alert is not within the last %d rows, which is all the window shows:\n%s", height, strings.Join(last, "\n"))
	}
	if settle(m); shown != [2]int{1, 0} {
		t.Fatalf("reported %v, want only the batch that was drawn", shown)
	}
	// A taller window draws the rest, and they are reported after a wait
	// of their own.
	if _, cmd := m.Update(tea.WindowSizeMsg{Width: width, Height: 60}); cmd == nil {
		t.Fatal("the rest is drawn now, and no wait began")
	}
	view = strings.Join(strings.Fields(ansi.Strip(m.Render())), " ")
	if !strings.Contains(view, "codex:") || !strings.Contains(view, "grok:") || strings.Contains(view, "more alert") {
		t.Fatalf("a window of 60 rows:\n%s", ansi.Strip(m.Render()))
	}
	if settle(m); shown != [2]int{1, 1} {
		t.Errorf("reported %v after the window grew", shown)
	}
	// One left out is said in the singular. A look whose alerts don't all
	// fit is reported for the ones that were drawn, once; the other stays
	// new until a window that draws it has.
	m2 := alertComposer(t, width, height)
	var got [][]string
	m2.Update(poolsMsg{alerts: a[:2], shown: func(drawn []string) { got = append(got, drawn) }})
	if view := strings.Join(strings.Fields(ansi.Strip(m2.Render())), " "); !strings.Contains(view, "▲ 1 more alert: a taller window shows it") {
		t.Errorf("one alert left out:\n%s", ansi.Strip(m2.Render()))
	}
	for i := 0; i < 3; i++ {
		settle(m2)
		m2.Update(spinMsg{})
	}
	if len(got) != 1 || len(got[0]) != 1 || got[0][0] != a[0] {
		t.Fatalf("a look half drawn: reported %q, want the alert that was drawn, once", got)
	}
	if len(m2.unshown) != 1 || len(m2.unshown[0].lines) != 1 || m2.unshown[0].lines[0] != a[1] {
		t.Fatalf("still to report: %+v", m2.unshown)
	}
	if _, cmd := m2.Update(tea.WindowSizeMsg{Width: width, Height: 60}); cmd == nil {
		t.Fatal("the other alert is drawn now, and no wait began")
	}
	if settle(m2); len(got) != 2 || len(got[1]) != 1 || got[1][0] != a[1] || len(m2.unshown) != 0 {
		t.Errorf("after the window grew: reported %q, %d still to report", got, len(m2.unshown))
	}
	// A window with no room at all draws and reports nothing.
	m3 := alertComposer(t, width, 1)
	n := 0
	m3.Update(poolsMsg{alerts: a[:2], shown: func([]string) { n++ }})
	if settle(m3); n != 0 || strings.Contains(ansi.Strip(m3.Render()), "claude:") {
		t.Errorf("a window of one row: reported %d times\n%s", n, ansi.Strip(m3.Render()))
	}
}

// A notice under the alerts takes a row of the window too.
func TestANoticeUnderTheAlertsTakesARow(t *testing.T) {
	const width = 36
	rows := len(NewTheme(true).alertRows(narrowAlert, composeAlertIndent, width))
	for _, notice := range []string{"", "saved"} {
		m := alertComposer(t, width, rows)
		m.notice = notice
		shown := 0
		m.Update(poolsMsg{alerts: []string{narrowAlert}, shown: func([]string) { shown++ }})
		// (a key would clear the notice; the wait ends without one)
		m.notice = notice
		want := 1
		if notice != "" {
			want = 0
		}
		if _, n := m.alertLines(composeAlertIndent); n != want {
			t.Errorf("notice %q, a window of %d rows: %d alerts drawn, want %d", notice, rows, n, want)
		}
		if settle(m); shown != want {
			t.Errorf("notice %q: reported %d times, want %d", notice, shown, want)
		}
	}
}

// Two looks at usage brought an alert each, and both are drawn. Before
// the wait is over the window shrinks and the second is left out: the
// wait starts over for what is drawn now, and only that is reported.
func TestAShrunkWindowStartsTheWaitOver(t *testing.T) {
	const width = 36
	a := []string{narrowAlert, "codex: 85% of the weekly window used, resets in 30h (read 2h ago)"}
	m := alertComposer(t, width, 60)
	var shown [2]int
	m.Update(poolsMsg{alerts: a[:1], shown: func([]string) { shown[0]++ }})
	m.Update(poolsMsg{alerts: a[1:], shown: func([]string) { shown[1]++ }})
	if got := m.alertsOnScreen(); len(got) != 2 {
		t.Fatalf("setup: %d alerts drawn", len(got))
	}
	first := alertsDrawnMsg{m.ackGen}
	rows := len(m.theme.alertRows(a[0], composeAlertIndent, width)) + len(m.theme.alertRows("1 more alert: a taller window shows it", composeAlertIndent, width))
	if _, cmd := m.Update(tea.WindowSizeMsg{Width: width, Height: rows}); cmd == nil {
		t.Fatal("what is drawn changed, and no new wait began")
	}
	if got := m.alertsOnScreen(); len(got) != 1 {
		t.Fatalf("setup: %d alerts drawn in a window of %d rows", len(got), rows)
	}
	if _, cmd := m.Update(first); cmd != nil {
		cmd()
	}
	if shown != [2]int{0, 0} {
		t.Fatalf("the first wait reported %v: it was for a screen that has changed", shown)
	}
	if settle(m); shown != [2]int{1, 0} {
		t.Errorf("reported %v, want only the alert still drawn", shown)
	}
}

// A word wider than the row (the path of a notifier that failed) goes on
// over the next rows. It is not cut: the line is recorded as said.
func TestALongWordInAnAlertIsNotCut(t *testing.T) {
	note := "alerts.desktop is on, but /usr/local/bin/notify-send-with-a-long-name failed (exit status 1)"
	for _, width := range []int{12, 20, 24, 40} {
		m := alertComposer(t, width, 60)
		m.Update(poolsMsg{alerts: []string{note}, shown: func([]string) {}})
		var got strings.Builder
		out := ansi.Strip(m.Render())
		if !strings.Contains(out, "▲") {
			t.Fatalf("width %d: no alert row drawn:\n%s", width, out)
		}
		for _, l := range strings.Split(out[strings.Index(out, "▲"):], "\n") {
			if n := ansi.StringWidth(l); n > width {
				t.Errorf("width %d: a row is %d cells wide: %q", width, n, l)
			}
			got.WriteString(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "▲")))
		}
		if want := strings.Join(strings.Fields(note), ""); !strings.Contains(strings.Join(strings.Fields(got.String()), ""), want) {
			t.Errorf("width %d: part of the alert is missing:\n%s", width, ansi.Strip(m.Render()))
		}
	}
}

func TestWrapAll(t *testing.T) {
	for _, c := range []struct {
		s    string
		w    int
		want string
	}{
		{"a bc def", 3, "a|bc|def"},
		{"a bc def", 4, "a bc|def"},
		{"abcdefgh ij", 3, "abc|def|gh|ij"},
		{"ab 設計文档 c", 4, "ab|設計|文档|c"},
		{"設計", 1, "設|計"},
		{"", 5, ""},
		{"abc", 0, "a|b|c"},
	} {
		if got := strings.Join(wrapAll(c.s, c.w), "|"); got != c.want {
			t.Errorf("wrapAll(%q, %d) = %q, want %q", c.s, c.w, got, c.want)
		}
	}
}
