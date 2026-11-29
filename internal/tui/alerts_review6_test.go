package tui

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func alNoSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// alVisible is what a terminal of the model's size shows: the last
// m.height rows of the frame (Bubble Tea drops the top rows of an inline
// frame taller than the window).
func alVisible(m *Model) []string {
	if m.panel != nil {
		return nil // the control panel's own screen
	}
	rows := strings.Split(ansi.Strip(m.Render()), "\n")
	if m.height > 0 && len(rows) > m.height {
		rows = rows[len(rows)-m.height:]
	}
	return rows
}

func alShows(rows []string, alert string) bool {
	return strings.Contains(alNoSpace(strings.Join(rows, "\n")), "▲"+alNoSpace(alert))
}

// alRunCmd runs what an update gave back, as far as it is the report of
// shown alerts (it never waits on a timer: ackAfter is tiny in the test).
func alRunCmd(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	if b, ok := cmd().(tea.BatchMsg); ok {
		_ = b // only alertsDrawn's own command reports, and it is not batched
	}
}

// Random keys, sizes, pools messages and pauses. An alert is reported
// only after it was within the rows the window shows through a whole
// wait, and one that stays there is reported.
func TestAlertsOnRandomScreens(t *testing.T) {
	texts := []string{
		"claude: 96% of the 5-hour window used, resets in 40m (read 3h ago)",
		"codex: 85% of the weekly window used, resets in 30h (read 2h ago)",
		"grok: 82% of the weekly window used, resets in 4d 2h (read 1h ago)",
		"alerts.desktop is on, but the desktop notifier failed (/usr/local/bin/notify-send-with-a-long-name: exit status 1), so an alert was not shown there",
		"agy: 設計文档の5-hour window 96% used",
	}
	const wait = 250 * time.Millisecond
	for seed := int64(1); seed <= 200; seed++ {
		rng := rand.New(rand.NewSource(seed))
		m := alertComposer(t, 20+rng.Intn(80), rng.Intn(40))
		m.opt.Panel = &fakePanel{}
		f := fixtures(t)
		now := time.Duration(0)
		since := map[string]time.Duration{}
		type batch struct {
			lines    []string
			reported map[string]bool
		}
		var batches []*batch
		var log []string
		type tick struct {
			gen int
			at  time.Duration
		}
		var ticks []tick
		lastGen := m.ackGen
		look := func() {
			rows := alVisible(m)
			for _, a := range texts {
				if alShows(rows, a) {
					if _, ok := since[a]; !ok {
						since[a] = now
					}
				} else {
					delete(since, a)
				}
			}
			if m.ackWait != nil && m.ackGen != lastGen {
				ticks = append(ticks, tick{m.ackGen, now + wait})
			}
			lastGen = m.ackGen
			// Rows from the first alert row on are never wider than
			// the terminal.
			seen := false
			for _, r := range rows {
				seen = seen || strings.Contains(r, "▲")
				if seen && ansi.StringWidth(r) > m.width && m.st == sCompose && !m.help && len(m.menuItems()) == 0 {
					t.Fatalf("seed %d: a row %d cells wide in a terminal of %d: %q\n%s", seed, ansi.StringWidth(r), m.width, r, strings.Join(log, "\n"))
				}
			}
		}
		step := func(what string, msg tea.Msg) {
			log = append(log, fmt.Sprintf("%6dms %s (st %v, %dx%d)", now/time.Millisecond, what, m.st, m.width, m.height))
			_, cmd := m.Update(msg)
			if _, ok := msg.(alertsDrawnMsg); ok {
				alRunCmd(cmd)
			}
			look()
		}
		advance := func(d time.Duration) {
			until := now + d
			for len(ticks) > 0 && ticks[0].at <= until {
				tk := ticks[0]
				ticks = ticks[1:]
				now = tk.at
				step(fmt.Sprintf("tick gen %d", tk.gen), alertsDrawnMsg{tk.gen})
			}
			now = until
		}
		for i := 0; i < 60 && m.st != sDone; i++ {
			advance(time.Duration(rng.Intn(220)) * time.Millisecond)
			switch op := rng.Intn(14); {
			case op < 3:
				n := 1 + rng.Intn(2)
				b := &batch{reported: map[string]bool{}}
				for j := 0; j < n; j++ {
					b.lines = append(b.lines, texts[rng.Intn(len(texts))])
				}
				batches = append(batches, b)
				step(fmt.Sprintf("pools %d", len(batches)), poolsMsg{alerts: b.lines, shown: func(drawn []string) {
					if len(drawn) == 0 {
						t.Fatalf("seed %d: reported with nothing drawn\n%s", seed, strings.Join(log, "\n"))
					}
					// (A look can bring the same line twice.)
					for _, l := range slices.Compact(slices.Sorted(slices.Values(drawn))) {
						if b.reported[l] || !slices.Contains(b.lines, l) {
							t.Fatalf("seed %d: %q reported twice, or not of this look\n%s", seed, l, strings.Join(log, "\n"))
						}
						b.reported[l] = true
						s, ok := since[l]
						if !ok || now-s < wait {
							t.Fatalf("seed %d: %q reported at %dms; on screen since %v (%v)\n%s\n%s", seed, l, now/time.Millisecond, s, ok, strings.Join(log, "\n"), strings.Join(alVisible(m), "\n"))
						}
					}
				}})
			case op == 3:
				step("resize", tea.WindowSizeMsg{Width: 3 + rng.Intn(108), Height: rng.Intn(45)})
			case op == 4:
				step("resize same", tea.WindowSizeMsg{Width: m.width, Height: m.height})
			case op == 5:
				step("?", key("?"))
			case op == 6:
				step("/", key("/"))
			case op == 7:
				step("esc", key("esc"))
			case op == 8 && m.st == sCompose:
				step("2", key("2"))
			case op == 9 && m.st == sCompose && m.panel == nil:
				step("x", key("x"))
				step("enter", key("enter"))
				if m.st == sRouting {
					advance(time.Duration(rng.Intn(300)) * time.Millisecond)
					step("explain", explainMsg{ex: f.ex})
				}
			case op == 10 && m.st == sCard:
				step("w", key("w"))
			case op == 11 && m.st == sCard:
				step("e", key("e"))
			case op == 12:
				step("esc tick", escMsg{})
			default:
				step("spin", spinMsg{})
			}
		}
		if m.st == sDone {
			continue
		}
		advance(2 * time.Second)
		rows := alVisible(m)
		for i, b := range batches {
			for _, l := range b.lines {
				if alShows(rows, l) && !b.reported[l] {
					t.Fatalf("seed %d: %q of look %d is on screen, two seconds on, and was never reported (ackWait %v, gen %d)\n%s\n%s", seed, l, i+1, m.ackWait, m.ackGen, strings.Join(log, "\n"), strings.Join(rows, "\n"))
				}
			}
		}
	}
}

// Widths 1 to 8, under the composer and under the route card: nothing
// panics, no alert row is wider than the terminal, and an alert is only
// reported when the rows the window shows hold all of it.
func TestAlertsOnVeryNarrowTerminals(t *testing.T) {
	a := "agy: 96% 設計 used"
	for _, card := range []bool{false, true} {
		for width := 1; width <= 8; width++ {
			for _, height := range []int{0, 1, 3, 30, 200} {
				var m *Model
				if card {
					f := fixtures(t)
					m = New(f, Options{Prompt: framePrompt, Width: width, FPS: 30, Dark: true,
						Now: func() time.Time { return frameNow }, Loc: time.UTC, Environ: []string{"PATH=/bin"}})
					m.Init()
					m.Update(tea.WindowSizeMsg{Width: width, Height: height})
					m.Update(explainMsg{ex: f.ex})
				} else {
					m = alertComposer(t, width, height)
				}
				shown := 0
				m.Update(poolsMsg{alerts: []string{a}, shown: func([]string) { shown++ }})
				rows := alVisible(m)
				seen := false
				for _, r := range rows {
					seen = seen || strings.Contains(r, "▲")
					if seen && ansi.StringWidth(r) > width {
						t.Errorf("card %v, %dx%d: a row is %d cells wide: %q", card, width, height, ansi.StringWidth(r), r)
					}
				}
				settle(m)
				if shown == 1 && !alShows(rows, a) {
					t.Errorf("card %v, %dx%d: reported, and the window does not show all of it:\n%s", card, width, height, strings.Join(rows, "\n"))
				}
			}
		}
	}
}

// With iTerm2 or Sixel logos the program's model is the overlay around
// this one (cmd/afk/main.go), and the overlay draws an empty frame until
// the terminal says where the cursor is, or 250ms have passed. That time
// is not time on screen: a wait for the alerts that ends, or began,
// while the frame was held starts over from the first frame drawn.
func TestTheOverlaysHeldFrameIsNotTimeOnScreen(t *testing.T) {
	// run gives the inner model the message a returned wait ends with,
	// without sitting through the timer.
	type ticked struct {
		top   tea.Model
		shown *atomic.Int32
		m     *Model
	}
	start := func() ticked {
		m := alertComposer(t, 100, 40)
		o := &Overlay{proto: ProtoITerm, needles: map[string]string{}, imgs: map[string]string{}, holding: true}
		top := WithOverlay(m, o)
		shown := new(atomic.Int32)
		top.Update(poolsMsg{alerts: []string{narrowAlert}, shown: func([]string) { shown.Add(1) }})
		if got := top.View().Content; got != "" {
			t.Fatalf("setup: the overlay is not holding the frame:\n%s", got)
		}
		return ticked{top, shown, m}
	}
	report := func(cmd tea.Cmd) {
		// The inner model's report is the only command that isn't a timer.
		if cmd == nil {
			return
		}
		done := make(chan tea.Msg, 1)
		go func() { done <- cmd() }()
		select {
		case msg := <-done:
			if b, ok := msg.(tea.BatchMsg); ok {
				for _, c := range b {
					if c != nil {
						go c()
					}
				}
			}
		case <-time.After(20 * time.Millisecond):
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The wait is long here, so a slow machine can't run it out between
	// two lines of the test.
	defer func(d time.Duration) { ackAfter = d }(ackAfter)
	ackAfter = 5 * time.Second
	// seen is the first frame having been on screen for the whole wait.
	seen := func(om *overlayModel) { om.first = time.Now().Add(-ackAfter) }

	// The wait ends while the frame is held: nothing is reported, and it
	// is kept for when the frame is drawn.
	k := start()
	om := k.top.(*overlayModel)
	_, cmd := k.top.Update(alertsDrawnMsg{k.m.ackGen})
	report(cmd)
	if k.shown.Load() != 0 || cmd != nil {
		t.Fatalf("reported %d time(s) while the program still draws an empty frame", k.shown.Load())
	}
	if len(om.acks) != 1 {
		t.Fatal("the wait that ended during the hold was dropped")
	}
	// The hold ends: the wait starts over from the first frame.
	k.top.Update(overlayRelease{})
	if len(om.acks) != 0 || om.first.IsZero() || k.top.View().Content == "" {
		t.Fatalf("after the hold: %d kept, first frame at %v", len(om.acks), om.first)
	}
	if k.shown.Load() != 0 {
		t.Fatal("reported the moment the frame was first drawn")
	}
	// Once the frame has been on screen for the wait, its end reports
	// the alert, which stayed there.
	seen(om)
	_, cmd = k.top.Update(alertsDrawnMsg{k.m.ackGen})
	report(cmd)
	if k.shown.Load() != 1 {
		t.Errorf("reported %d times once the frame had been on screen for the wait", k.shown.Load())
	}

	// The hold ends before the wait does: the wait began before anything
	// was drawn, so its end is put off by what is left of a wait counted
	// from the first frame.
	k = start()
	om = k.top.(*overlayModel)
	k.top.Update(tea.CursorPositionMsg{Y: 3})
	for i := 0; i < 2; i++ {
		_, cmd = k.top.Update(alertsDrawnMsg{k.m.ackGen})
		if k.shown.Load() != 0 || cmd == nil {
			t.Fatalf("reported %d time(s) less than %v after the first frame", k.shown.Load(), ackAfter)
		}
	}
	seen(om)
	_, cmd = k.top.Update(alertsDrawnMsg{k.m.ackGen})
	report(cmd)
	if k.shown.Load() != 1 {
		t.Errorf("reported %d times after the wait from the first frame", k.shown.Load())
	}
}

// While the frame is held the person opens and closes the command menu:
// the first wait is dropped and another begins, still during the hold.
// After the first frame the dropped wait's end comes first. It doesn't
// use up the putting off: the running wait began before anything was
// drawn, and its end is put off as well.
func TestADroppedWaitDoesNotTakeThePutOffOfTheOneThatRuns(t *testing.T) {
	defer func(d time.Duration) { ackAfter = d }(ackAfter)
	ackAfter = 5 * time.Second
	for _, kept := range []bool{false, true} {
		m := alertComposer(t, 100, 40)
		top := WithOverlay(m, &Overlay{proto: ProtoITerm, needles: map[string]string{}, imgs: map[string]string{}, holding: true})
		shown := new(atomic.Int32)
		top.Update(poolsMsg{alerts: []string{narrowAlert}, shown: func([]string) { shown.Add(1) }})
		first := alertsDrawnMsg{m.ackGen}
		top.Update(key("/"))   // the menu: the alert rows are left out, the wait is dropped
		top.Update(key("esc")) // closed: the alert is drawn again, a new wait begins
		if m.ackWait == nil || m.ackGen == first.gen {
			t.Fatalf("setup: no second wait (gen %d, wait %v)", m.ackGen, m.ackWait)
		}
		running := alertsDrawnMsg{m.ackGen}
		if kept {
			// The dropped wait ends while the frame is held, and is kept.
			top.Update(first)
			top.Update(overlayRelease{})
		} else {
			top.Update(tea.CursorPositionMsg{Y: 3})
			if _, cmd := top.Update(first); cmd != nil {
				alSoon(cmd)
			}
		}
		if top.View().Content == "" {
			t.Fatal("setup: still held")
		}
		_, cmd := top.Update(running)
		if cmd == nil {
			t.Errorf("kept %v: the running wait's end right after the first frame was not put off", kept)
		}
		alSoon(cmd)
		if shown.Load() != 0 {
			t.Errorf("kept %v: reported %d time(s) right after the first frame, and the wait began while it was held", kept, shown.Load())
		}
		// With the frame on screen for the wait, the running wait reports.
		top.(*overlayModel).first = time.Now().Add(-ackAfter)
		_, cmd = top.Update(running)
		alSoon(cmd)
		time.Sleep(20 * time.Millisecond)
		if shown.Load() != 1 {
			t.Errorf("kept %v: reported %d times once the frame had been on screen", kept, shown.Load())
		}
	}
}

// alSoon runs what an update gave back and leaves the timers be: only
// the report of shown alerts comes back at once.
func alSoon(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				alSoon(c)
			}
		}
	case <-time.After(30 * time.Millisecond): // a timer
	}
}

// The Why panel and the boxes of the card draw on a terminal of any
// width, the narrowest included, without a panic.
func TestTheCardDrawsOnTheNarrowestTerminal(t *testing.T) {
	f := fixtures(t)
	th := NewTheme(true)
	for w := -1; w <= 8; w++ {
		m := cardModel(t, f, 80, false)
		_ = th.WhyLines(m.card, w)
		_ = th.top("", w, th.Dim)
		_ = th.top("route", w, th.Dim)
		_ = th.bottom(w, th.Dim)
		m.Update(tea.WindowSizeMsg{Width: w, Height: 20})
		m.Update(key("w"))
		_ = m.Render()
	}
}

// When the window has rows for some alerts only, the row that says how
// many are left out is part of what has to fit: an alert is not drawn in
// its place.
func TestTheRowThatSaysAlertsAreLeftOutAlwaysFits(t *testing.T) {
	a := []string{
		"claude: 96% of the 5-hour window used, resets in 40m (read 3h ago)",
		"codex: 85% of the weekly window used, resets in 30h (read 2h ago)",
		"grok: 82% of the weekly window used, resets in 4d 2h (read 1h ago)",
	}
	const width = 36
	th := NewTheme(true)
	rows := func(s string) int { return len(th.alertRows(s, composeAlertIndent, width)) }
	// Room for the first two alerts and one row less than the "1 more"
	// rows need.
	height := rows(a[0]) + rows(a[1]) + rows("1 more alert: a taller window shows it") - 1
	m := alertComposer(t, width, height)
	m.Update(poolsMsg{alerts: a, shown: func([]string) {}})
	shown := alVisible(m)
	if !alShows(shown, a[0]) || alShows(shown, a[2]) {
		t.Fatalf("a window of %d rows:\n%s", height, strings.Join(shown, "\n"))
	}
	if view := strings.Join(strings.Fields(strings.Join(shown, " ")), " "); !strings.Contains(view, "more alert") {
		t.Errorf("alerts are left out and nothing in the window says so:\n%s", strings.Join(shown, "\n"))
	}
	if on := m.alertsOnScreen(); len(on) != 1 {
		t.Errorf("%d alerts taken as on screen", len(on))
	}
}

// The pacing rows of the Why panel keep a word longer than the row, on
// rows of its own, as the alert lines do.
func TestPacingRowsCutNoWord(t *testing.T) {
	th := NewTheme(true)
	until := "2026-11-30T17:00:00Z"
	left := 12.0
	c := Card{Now: frameNow, Loc: time.UTC}
	r := engine.Route{Pacing: &engine.Pacing{Window: "weekly", ResetsAt: until, ElapsedPct: 50, UnusedAtResetPct: &left, RunsOut: true, RunsOutAt: &until}}
	text := engine.PaceText(r.Pacing, frameNow, time.UTC)
	if text == "" {
		t.Fatal("setup: no pace text")
	}
	for _, room := range []int{8, 9, 12, 40} {
		var got []string
		for i, l := range th.pacingRows(c, r, func(_ string, parts ...seg) line { return line(parts) }, room) {
			if i == 0 {
				continue // the effect on the score
			}
			s := ansi.Strip(l.render())
			if ansi.StringWidth(s) > room {
				t.Errorf("room %d: a row of %d cells: %q", room, ansi.StringWidth(s), s)
			}
			got = append(got, s)
		}
		want := strings.Replace(strings.Replace(text, " at this rate", "", 1), ", before it resets", ", resets", 1)
		if alNoSpace(strings.Join(got, "")) != alNoSpace(want) {
			t.Errorf("room %d: %q is not all of %q", room, got, want)
		}
	}
}

// A wait that ended while the overlay held the first frame is started
// again by the overlay itself when the frame is drawn.
func TestTheOverlayStartsAHeldWaitAgain(t *testing.T) {
	defer func(d time.Duration) { ackAfter = d }(ackAfter)
	ackAfter = time.Millisecond
	m := alertComposer(t, 100, 40)
	top := WithOverlay(m, &Overlay{proto: ProtoITerm, needles: map[string]string{}, imgs: map[string]string{}, holding: true})
	shown := 0
	top.Update(poolsMsg{alerts: []string{narrowAlert}, shown: func([]string) { shown++ }})
	top.Update(alertsDrawnMsg{m.ackGen})
	_, cmd := top.Update(overlayRelease{})
	// Run what the release asked for until the wait's end comes back.
	var again *alertsDrawnMsg
	var run func(tea.Cmd, int)
	run = func(c tea.Cmd, depth int) {
		if c == nil || depth > 3 || again != nil {
			return
		}
		got := make(chan tea.Msg, 1)
		go func() { got <- c() }()
		select {
		case msg := <-got:
			switch msg := msg.(type) {
			case alertsDrawnMsg:
				again = &msg
			case tea.BatchMsg:
				for _, c := range msg {
					run(c, depth+1)
				}
			}
		case <-time.After(200 * time.Millisecond): // another timer
		}
	}
	run(cmd, 0)
	if again == nil {
		t.Fatal("the wait that ended during the hold was never started again")
	}
	end := *again
	again = nil
	if _, cmd := top.Update(end); cmd != nil {
		run(cmd, 0) // the report itself
	}
	if shown != 1 {
		t.Errorf("reported %d times", shown)
	}
}
