package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
)

// Only Pilot's own window is there, and the model opens a program by key. On
// one kind of desktop no window has the focus while a launcher is open. On the
// other Pilot's still counts as active, and only its terminal knows better.
func TestPilotDriveOpensAProgramByKey(t *testing.T) {
	for name, stays := range map[string]bool{"no window has the focus": false, "Pilot's still counts": true} {
		t.Run(name, func(t *testing.T) {
			d, desk, link := newFakeDrive(t, nil, "press super+d \"open the launcher\"", "type \"editor\"\npress enter \"start it\"", `type "hello"`)
			launcher := map[bool]string{true: "pilot"}[stays]
			desk.onPress = func(chord string) {
				if desk.to(launcher); chord == "enter" {
					desk.to("app")
				}
				d.Keyboard(chord == "enter")
			}
			if err := d.Do(t.Context(), "go"); err != nil {
				t.Fatal(err)
			}
			desk.mu.Lock()
			defer desk.mu.Unlock()
			if got := strings.TrimPrefix(desk.got[launcher], "<super+d>"); got != "editor<enter>" || desk.got["app"] != "hello" {
				t.Errorf("%q, last told %q", desk.got, link.seen()[3].Results)
			}
		})
	}
}

func TestPilotDriveKeyboardElsewhere(t *testing.T) {
	d, desk, _ := newFakeDrive(t, nil)
	ctx := t.Context()
	refused := func(why string) {
		t.Helper()
		if err := d.hands.Type(ctx, "a"); !errors.Is(err, errPilotFocus) {
			t.Error(why, err)
		}
	}
	d.Keyboard(false)
	refused("the person turned to another tab of the same window")
	opened := func() {
		t.Helper()
		d.hands.floor.until = time.Time{}
		if err := d.hands.Press(ctx, "super"); err != nil {
			t.Error(err)
		}
		d.Keyboard(false)
	}
	opened()
	if err := d.hands.Type(ctx, "a"); err != nil {
		t.Error("a launcher is open", err)
	}
	d.Keyboard(true)
	refused("the launcher is closed")
	opened()
	desk.to("app")
	refused("a program never seen")
	desk.to("pilot")
	refused("back in Pilot's window, before the terminal told")
	// The launcher closes in the middle of a word, which the terminal tells late.
	opened()
	mark, mixed := d.Heard(), 0
	d.hands.mixed = func() { mixed++ }
	desk.onType = func(string) { time.AfterFunc(pilotReportWait/3, func() { d.Keyboard(true) }) }
	if err := d.hands.Type(ctx, strings.Repeat("a", 100)); !errors.Is(err, errPilotFocus) || mixed != 1 || d.Trusted(mark) {
		t.Error("what reached Pilot's window counts as the person's", err, mixed)
	}
}

// What the model puts in Pilot's own window must not pass for the person's.
func TestPilotDriveInputInOwnWindow(t *testing.T) {
	d, desk, _ := newFakeDrive(t, nil)
	mixed := 0
	d.hands.mixed = func() { mixed++ }
	ctx := t.Context()
	desk.onClick = "pilot"
	for i, do := range []func() error{
		func() error { return d.hands.Click(ctx, 1, 1, "middle", 1) },
		func() error { return d.hands.Drag(ctx, 1, 1, 2, 2) },
		func() error { return d.hands.Press(ctx, "super+y") }, // bound to nothing, a terminal gets a y
	} {
		mark := d.Heard()
		if err := do(); err != nil || mixed != i+1 || d.Trusted(mark) {
			t.Error(i, err, mixed)
		}
	}
	if err := d.hands.Type(ctx, "a"); !errors.Is(err, errPilotFocus) {
		t.Error("a click there let keys in", err)
	}
	desk.onClick = ""
	mark := d.Heard()
	if err := d.hands.Click(ctx, 1, 1, "left", 1); err != nil || !d.Trusted(mark) {
		t.Error("a click elsewhere counts", err)
	}
	// Enter closes a program, and the focus comes back here. It was sent whole.
	desk.onPress = func(string) { desk.to("pilot") }
	if err := d.hands.Press(ctx, "enter"); err != nil || d.Trusted(mark) {
		t.Error(err)
	}
}

func TestPilotDriveLostWindows(t *testing.T) {
	g := newDriveRig(t, drivePlan{goal: "first"}, clickApp, "HOLD", clickApp+"\ntype \"b\"")
	g.see(driveStart)
	g.key("yes\r")
	for g.see("Clicks at"); len(g.link.seen()) < 2; { // the model holds
		time.Sleep(time.Millisecond)
	}
	g.desk.mu.Lock()
	g.desk.list, g.desk.focus = 1, "pilot"
	g.desk.mu.Unlock()
	g.key("go on\r")
	g.see("Not finished", "lost track of the windows", "Goal ›")
	if _, _, app, pilot := g.desk.state(); app != "" || pilot != "" {
		t.Error(app, pilot)
	}
	g.key("second\r")
	g.see("AFK says it is done")
	if _, _, _, pilot := g.desk.state(); pilot != "" {
		t.Error("Pilot's own window got", pilot)
	}
	g.key("end\r")
	if err := g.over(); err != nil {
		t.Error(err)
	}
}

// A chord of the model closes Pilot's own window. That is a stop.
func TestPilotDriveChordClosesPilot(t *testing.T) {
	g := newDriveRig(t, drivePlan{goal: "go"}, "press super+d \"the desktop\"\n"+clickApp+"\ntype \"more\"", clickApp)
	g.desk.onPress = func(string) {
		g.keys.Close()
		time.Sleep(20 * time.Millisecond)
	}
	g.see(driveStart)
	g.key("yes\r")
	if err := g.over(); err != nil {
		t.Error(err)
	}
	if log, _, app, _ := g.desk.state(); strings.Contains(log, "click") || app != "" {
		t.Error("went on", log, app)
	}
}

// With no window of Pilot's there is no focus to give back, and what a voice
// says must not wait for a look at it.
func TestPilotDriveCorrectionWithoutAWindow(t *testing.T) {
	d, desk, _ := newFakeDrive(t, nil)
	d.hands.own, d.task = nil, drive.New(nil, nil, nil, drive.Options{}, nil)
	desk.mu.Lock() // no question about the focus would be answered
	defer desk.mu.Unlock()
	d.Say("the other one")
}

func TestPilotDriveLateReplyToAnOldGoal(t *testing.T) {
	var ids []int
	d, desk, _ := newFakeDrive(t, func(d *pilotDrive, e drive.Event) {
		if e.Kind != drive.Confirm {
			return
		}
		ids = append(ids, e.ID)
		if len(ids) == 2 && d.Approve(ids[0], true) {
			t.Error("a yes for the first goal counted for the second")
		}
		d.Approve(e.ID, false)
	}, "confirm \"a\"\n"+clickApp, `done "a"`, "confirm \"b\"\n"+clickApp)
	_, _ = d.Do(t.Context(), "one"), d.Do(t.Context(), "two")
	if log, _, _, _ := desk.state(); len(ids) != 2 || ids[0] == ids[1] || strings.Contains(log, "click") {
		t.Error(ids, log)
	}
}

// slowLink is silent for a while, asks, and is silent again.
type slowLink struct{ *fakeLink }

func (l slowLink) Next(ctx context.Context, _ drive.Turn, emit func(string)) error {
	time.Sleep(100 * time.Second)
	if err := l.allow(ctx, pilotSight{Model: "m2"}); err != nil {
		return err
	}
	time.Sleep(100 * time.Second)
	emit(`done "ok"`)
	return nil
}

func TestPilotDriveTimeToDecideIsNotSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, _, link := newFakeDrive(t, func(d *pilotDrive, e drive.Event) {
			if e.Kind == pilotAllow {
				time.AfterFunc(80*time.Second, func() { d.Approve(e.ID, true) })
			}
		})
		d.link = slowLink{link}
		if err := d.Do(t.Context(), "go"); err != nil {
			t.Error(err)
		}
	})
}

func TestPilotDriveCancelledPrepare(t *testing.T) {
	d, _, _ := newFakeDrive(t, func(_ *pilotDrive, e drive.Event) { t.Error("asked", e.Text) })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.allow(ctx, pilotSight{Model: "m3"}); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	m := &pilotMind{} // an older turn holds it
	m.mu.Lock()
	if err := (pilotRouted{m}).Prepare(ctx); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	// While a new choice is prepared, an older turn can't agree to one unasked.
	d.on = func(drive.Event) {}
	d.link = prepareLink{nil, func() {
		old, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		if d.allow(old, pilotSight{Model: "m4"}) == nil {
			t.Error("agreed unasked")
		}
	}}
	if got, err := d.Prepare(t.Context()); err != nil || got != homeSight {
		t.Error(got, err)
	}
}

type prepareLink struct {
	pilotLink
	do func()
}

func (l prepareLink) Prepare(context.Context) error { l.do(); return nil }

// The guess that a launcher has the keyboard is not for long, and there is none
// when the model clicked in Pilot's own window.
func TestPilotDriveLauncherGuessEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, desk, _ := newFakeDrive(t, nil)
		ctx := t.Context()
		if err := d.hands.Press(ctx, "super"); err != nil {
			t.Error(err)
		}
		d.Keyboard(false)
		time.Sleep(pilotOpenFor - time.Second)
		if err := d.hands.Type(ctx, "a"); err != nil {
			t.Error("the launcher is still open", err)
		}
		time.Sleep(time.Second)
		if err := d.hands.Type(ctx, "b"); !errors.Is(err, errPilotFocus) {
			t.Error("still a guess", err)
		}
		desk.to("app")
		desk.onClick = "pilot"
		if err := d.hands.Click(ctx, 1, 1, "left", 1); err != nil {
			t.Error(err)
		}
		d.Keyboard(false) // it was on another pane
		if err := d.hands.Type(ctx, "c"); !errors.Is(err, errPilotFocus) {
			t.Error("a click in Pilot's window let keys in", err)
		}
		if _, _, _, pilot := desk.state(); strings.Trim(pilot, "<super>") != "a" {
			t.Error(pilot)
		}
	})
}

// A CLI's own error is not to control the terminal.
func TestPilotDrivePlainReason(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	d, _, _ := newFakeDrive(t, func(_ *pilotDrive, e drive.Event) {
		if !strings.Contains(e.Text, "Why it changed: bad") || strings.ContainsAny(e.Text, "\x1b\a\r") {
			t.Errorf("%q", e.Text)
		}
		cancel()
	})
	if d.allow(ctx, pilotSight{Harness: "cli", Model: "m2", Place: "Elsewhere", Cost: "Plan", Why: "bad\x1b[2J\x1b]0;x\a\r"}) == nil {
		t.Error("nobody said yes")
	}
}

// The person types for minutes. Nothing runs out, and it goes on afterwards.
func TestPilotDriveTypingForMinutes(t *testing.T) {
	for _, script := range [][]string{{clickApp, "HOLD", `done "ok"`}, {"wait 1000\n" + clickApp, `done "ok"`}} {
		synctest.Test(t, func(t *testing.T) {
			d, desk, _ := newFakeDrive(t, nil, script...)
			typed := make(chan time.Time, 1)
			desk.onClick = "app"
			time.AfterFunc(500*time.Millisecond, func() {
				if len(script) == 3 {
					time.Sleep(20 * time.Second)
				}
				desk.to("pilot")
				if d.Typed(true); len(script) == 3 {
					d.Say("one")
				}
				for range 15 * 60 { // longer than a whole task may take
					d.Typed(true)
					time.Sleep(time.Second)
				}
				d.Finished()
				typed <- time.Now()
			})
			if err := d.Do(t.Context(), "go"); err != nil {
				t.Errorf("%q: %v", script, err)
			}
			if after := time.Since(<-typed); after < pilotQuiet || after > 10*time.Second {
				t.Error("went on", after, "after the last key")
			}
		})
	}
}

// After a yes, and before the comparison, the focus goes back to the program
// that had it in the model's picture, never to another one.
func TestPilotDriveFocusAfterYes(t *testing.T) {
	const key = `press enter at 5 5 "send"`
	for name, tc := range map[string]struct {
		line    string
		clicked string // before the question
		asked   string // has the focus in the model's picture
		raises  bool   // the screen changes when the program gets the focus
		gone    bool   // it has closed meanwhile
		backs   int
		ran     bool
	}{
		"click, program had it":        {clickApp, "app", "app", false, false, 1, true},
		"click, it comes to the front": {clickApp, "app", "app", true, false, 1, false},
		"click, it is gone":            {clickApp, "app", "app", false, true, 0, false}, // its border is not back
		"click, Pilot had it":          {clickApp, "db", "pilot", true, false, 2, true}, // before the picture and after the yes
		"scroll, Pilot had it":         {"scroll 1 1 0 1", "db", "pilot", true, false, 2, true},
		"keys, program had it":         {key, "app", "app", false, false, 1, true},
		"keys, Pilot had it":           {key, "app", "pilot", false, false, 2, true},
		"keys, other space":            {key, "db", "pilot", true, false, 2, true},
		"keys, it is gone":             {key, "app", "pilot", false, true, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var desk *fakeDesk
				asked, script := 0, []string{clickApp, "confirm \"go\"\n" + tc.line}
				ran := func() bool {
					log, _, _, _ := desk.state()
					return strings.Contains(log, "scroll") || strings.Count(log, "click") > 1 || desk.got["app"]+desk.got["db"] != ""
				}
				d, made, _ := newFakeDrive(t, func(d *pilotDrive, e drive.Event) {
					if e.Kind != drive.Confirm {
						return
					}
					asked++
					go func() {
						time.Sleep(3 * time.Second)
						desk.to("pilot")
						d.Finished()
						d.Approve(e.ID, true)
					}()
				}, script...)
				desk = made
				desk.onClick = tc.clicked
				desk.borders, desk.raises, desk.gone = true, tc.raises, tc.gone
				d.hands.pilotDesk = &afterClick{desk, tc.asked}
				if err := d.Do(t.Context(), "go"); err != nil {
					t.Fatal(err)
				}
				log, _, app, pilot := desk.state()
				if ran() != tc.ran || strings.Count(log, "back") != tc.backs || (asked == 1) == (tc.gone && tc.line == key) || pilot != "" {
					t.Error(ran(), asked, log, app, pilot)
				}
			})
		})
	}
}

// afterClick lets another window have the focus once the model has looked.
type afterClick struct {
	*fakeDesk
	asked string
}

func (d *afterClick) Click(ctx context.Context, x, y int, b string, n int) error {
	err := d.fakeDesk.Click(ctx, x, y, b, n)
	if d.asked != "" {
		asked := d.asked
		time.AfterFunc(20*time.Millisecond, func() { d.to(asked) })
		d.asked = ""
	}
	return err
}

// How long the person has the floor after each order of events. 0 is not at
// all, and an hour is until they do something.
func TestPilotDriveFloor(t *testing.T) {
	const none, open = time.Duration(0), time.Hour
	type does = func(*pilotDrive, *fakeDesk)
	to := func(w string) does { return func(_ *pilotDrive, desk *fakeDesk) { desk.to(w) } }
	told := func(here bool) does { return func(d *pilotDrive, _ *fakeDesk) { d.Keyboard(here) } }
	typed := func(begun bool) does { return func(d *pilotDrive, _ *fakeDesk) { d.Typed(begun) } }
	line := func(d *pilotDrive, _ *fakeDesk) { d.Finished() }
	away := func(d *pilotDrive, _ *fakeDesk) { d.hands.own = nil }
	drives := func(d *pilotDrive, _ *fakeDesk) { _ = d.hands.Click(context.Background(), 1, 1, "left", 1) }
	looks := func(d *pilotDrive, _ *fakeDesk) { _, _ = d.hands.Look(context.Background()) }
	back := func(d *pilotDrive, _ *fakeDesk) { d.hands.Return(context.Background()) }
	invited := func(d *pilotDrive, desk *fakeDesk) {
		_, was, _, _ := desk.state()
		d.hands.Invite(context.Background())
		if _, focus, _, _ := desk.state(); (focus == "pilot") != (was == "app" || was == "dialog") {
			t.Error("the question found the focus in", was, "and left it in", focus)
		}
	}
	opens := func(late time.Duration) does { // a dialog
		return func(d *pilotDrive, desk *fakeDesk) {
			drives(d, desk)
			time.Sleep(late * time.Millisecond)
			desk.to("dialog")
			looks(d, desk)
			invited(d, desk)
		}
	}
	hits := func(d *pilotDrive, desk *fakeDesk) {
		desk.onClick = "pilot"
		_ = d.hands.Click(context.Background(), 1, 1, "left", 1)
	}
	closes := func(d *pilotDrive, desk *fakeDesk) {
		desk.onPress = func(string) { desk.to("pilot"); d.Keyboard(true) }
		_ = d.hands.Press(context.Background(), "super+q")
	}
	for name, tc := range map[string]struct {
		do   []does // a second apart
		want time.Duration
	}{
		"start of a task":             {nil, none},
		"AFK asks":                    {[]does{drives, invited}, none},
		"AFK asks, line begun":        {[]does{drives, typed(true), to("app"), invited}, open},
		"AFK asks, they went away":    {[]does{drives, to("mail"), invited}, none},
		"AFK asks, they write there":  {[]does{drives, to("mail"), looks, invited}, none},
		"AFK asks, it gave that back": {[]does{drives, to("mail"), looks, to("pilot"), line, back, back, invited}, none},
		"AFK opened it":               {[]does{opens(60), opens(300), opens(800)}, none},
		"they turn to it":             {[]does{to("app"), to("pilot")}, pilotStayWait},
		"its terminal tells as well":  {[]does{to("app"), to("pilot"), told(true)}, pilotStayWait - time.Second},
		"they leave":                  {[]does{to("app"), to("pilot"), to("app")}, none},
		"AFK clicks there":            {[]does{to("app"), hits}, none},
		"AFK closes the program":      {[]does{to("app"), closes}, none},
		"begun":                       {[]does{typed(true)}, open},
		"begun, left":                 {[]does{typed(true), to("app")}, none},
		"begun, left, back":           {[]does{typed(true), to("app"), to("pilot")}, open},
		"erased":                      {[]does{typed(true), typed(false)}, pilotStayWait},
		"finished":                    {[]does{typed(true), line}, pilotQuiet},
		"finished, goes on":           {[]does{line, typed(true)}, open},
		"another part of the window":  {[]does{typed(true), told(false)}, none},
		"from outside, begun":         {[]does{away, typed(true)}, open},
		"from outside, left":          {[]does{away, typed(true), told(false)}, none},
		"speaks from elsewhere":       {[]does{to("app"), func(d *pilotDrive, _ *fakeDesk) { d.Hold() }}, open},
		"spoke":                       {[]does{to("app"), func(d *pilotDrive, _ *fakeDesk) { d.Hold()() }}, none},
	} {
		synctest.Test(t, func(t *testing.T) {
			d, desk, _ := newFakeDrive(t, nil)
			taken := false
			for _, do := range tc.do {
				time.Sleep(time.Second)
				do(d, desk)
				taken, _ = d.hands.Floor(context.Background())
			}
			start := time.Now()
			for taken && time.Since(start) < open {
				time.Sleep(100 * time.Millisecond)
				taken, _ = d.hands.Floor(context.Background())
			}
			if took := time.Since(start); took != tc.want {
				t.Errorf("%s: %v, not %v", name, took, tc.want)
			}
		})
	}
}

// What people do after a line: say why, think about it, stop, or go back to work.
func TestPilotDriveAfterALine(t *testing.T) {
	const stays = time.Hour
	stop := func(g *driveRig) { g.press() }
	types := func(s string) func(*driveRig) { return func(g *driveRig) { g.now(s) } }
	for name, tc := range map[string]struct {
		line  string
		does  func(*driveRig) // 0.6 seconds later
		shows string
		want  time.Duration // until AFK goes on
	}{
		"yes":              {"yes\r", nil, "Type yes", pilotQuiet - 600*time.Millisecond},
		"nothing":          {"\r", nil, "stop › _", pilotQuiet - 600*time.Millisecond},
		"no":               {"no\r", nil, driveSayWhy, pilotStayWait - 600*time.Millisecond},
		"no thanks":        {"no thanks\r", nil, driveSayWhy, pilotStayWait - 600*time.Millisecond},
		"no, Enter":        {"no\r", types("\r"), driveSayWhy, pilotQuiet},
		"no, back to work": {"no\r", func(g *driveRig) { g.desk.to("app") }, "", 0},
		"no, why":          {"no\r", types("the red one\r"), driveSayWhy, pilotStayWait},
		"why, why":         {"no\rthe red one\r", types("the big one\r"), "You: the big one", pilotStayWait},
		"why, Enter":       {"no\rthe red one\r", types("\r"), "You: the red one", pilotQuiet},
		"no, half a line":  {"no\r", types("the re"), "stop › the re_", stays},
		"no, stop":         {"no\r", types("stop\r"), "You stopped it", stays},
		"no, Stop key":     {"no\r", stop, "You stopped it", stays},
		"why, stop":        {"no\rthe red one\r", types("stop\r"), "You stopped it", stays},
		"why, Stop key":    {"no\rthe red one\r", stop, "You stopped it", stays},
		"half, Stop key":   {"no\rthe re", stop, "You stopped it", stays},
		"half, stop":       {"no\rthe re", types("\x15stop\r"), "You stopped it", stays},
	} {
		synctest.Test(t, func(t *testing.T) {
			g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, askEnter, "wait 60000", "wait 60000", "wait 60000")
			defer func() { _ = g.keys.Close(); time.Sleep(5 * time.Second) }()
			g.see(driveStart)
			g.key("yes\r")
			g.see("yes for this: send")
			g.key(tc.line)
			time.Sleep(600 * time.Millisecond)
			if tc.does != nil {
				tc.does(g)
			}
			start, looks := time.Now(), func() int { g.desk.mu.Lock(); defer g.desk.mu.Unlock(); return g.desk.looks }
			time.Sleep(20 * time.Millisecond)
			if !strings.Contains(g.screen(), tc.shows) {
				t.Errorf("%s: no %q on\n%s", name, tc.shows, g.screen())
			}
			for before := looks(); looks() == before && time.Since(start) < 30*time.Second; {
				time.Sleep(10 * time.Millisecond)
			}
			if took := time.Since(start); took < min(tc.want, 30*time.Second) || tc.want < stays && took > tc.want+200*time.Millisecond {
				t.Errorf("%s: went on after %v, not %v", name, took, tc.want)
			}
		})
	}
}

// What the person has to be told, and lines of theirs that must not get lost.
func TestPilotDriveFloorTells(t *testing.T) {
	leaks := func(g *driveRig) { g.term.d.hands.sending(false)(true) }
	for name, tc := range map[string]struct {
		script string
		does   func(*driveRig)
		want   string
	}{
		"waits": {"THINK wait 900", func(g *driveRig) {
			g.desk.to("pilot")
			time.Sleep(3 * time.Second)
			g.see("AFK waits while you are in this window. Press Enter to let it go on.")
			if _, focus, _, _ := g.desk.state(); focus != "pilot" {
				t.Error("taken from them")
			}
			g.now("\r")
		}, "AFK says it is done"},
		"stop with letters that AFK did not know of yet": {"HOLD", func(g *driveRig) {
			sent := g.term.d.hands.sending(false)
			g.now("zzstop\r")
			time.Sleep(50 * time.Millisecond)
			sent(true)
		}, "You stopped it"},
		"letters of AFK's that were taken for theirs": {"wait 100", func(g *driveRig) {
			g.desk.to("pilot")
			sent := g.term.d.hands.sending(false)
			g.now("zz")
			time.Sleep(50 * time.Millisecond)
			sent(true)
		}, "AFK says it is done"},
		"AFK's letters, and a later goal": {`done "ok"`, func(g *driveRig) {
			leaks(g)
			g.see(driveClick)
			g.key("play, then stop\r")
		}, "AFK works on: play, then stop"},
		"a yes to a key that is refused": {askEnter, func(g *driveRig) {
			g.see("yes for this: send")
			g.term.d.hands.mu.Lock()
			g.term.d.hands.clicked = nil
			g.term.d.hands.mu.Unlock()
			g.key("yes\r")
		}, "You said yes, but that step did not work"},
		"a program that closed": {"THINK " + askEnter, func(g *driveRig) {
			g.desk.mu.Lock()
			g.desk.gone, g.desk.focus = true, "pilot"
			g.desk.mu.Unlock()
		}, "because the program that the keys are for has closed or is not known"},
	} {
		synctest.Test(t, func(t *testing.T) {
			g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, tc.script, tc.script, tc.script)
			g.see(driveStart)
			g.key("yes\r")
			g.clicked()
			tc.does(g)
			time.Sleep(pilotStayWait + 5*time.Second)
			if all := strings.Join(strings.Fields(strings.Join(g.frames(), "")), " "); !strings.Contains(all, tc.want) {
				t.Errorf("%s: no %q, at last\n%s", name, tc.want, g.screen())
			}
		})
	}
}

const askEnter = "confirm \"send\"\npress enter at 5 5 \"send\""

// A question that they can't answer yet says so, but in no picture, nor if AFK can't tell.
func TestPilotDriveClickFirst(t *testing.T) {
	for i, question := range []string{"confirm \"send\"\n" + clickApp, `ask "which"`, "confirm \"send\"\n" + clickApp} {
		away := i == 2
		synctest.Test(t, func(t *testing.T) {
			g := newDriveRig(t, drivePlan{goal: "go", away: away}, clickApp, "THINK "+question)
			g.see(driveStart)
			g.key("yes\r")
			g.clicked()
			pictures := map[string]bool{}
			g.desk.mu.Lock()
			g.desk.focus, g.desk.onLook = "mail", func() { pictures[g.screen()] = true }
			g.desk.mu.Unlock()
			for _, to := range []string{"mail", "pilot", "app", "pilot"} {
				g.see([]string{"yes for this: send", "AFK asks: which"}[i%2])
				g.desk.to(to)
				time.Sleep(300 * time.Millisecond)
				if s, first := g.screen(), to != "pilot" && !away; strings.Contains(s, driveClick+" › _") != first || strings.Contains(s, []string{"refuse", "answer"}[i%2]+" › _") == first {
					t.Errorf("in %s, away %v:\n%s", to, away, s)
				}
			}
			g.key("yes\r")
			g.see("AFK says it is done")
			if log, _, _, _ := g.desk.state(); strings.Count(log, "click") != 2-i%2 || len(pictures) != 1 {
				t.Error(away, log, pictures)
			}
			for _, to := range []string{"mail", "pilot"} {
				g.desk.to(to)
				g.see(map[bool]string{true: driveClick, false: "Goal"}[to == "mail" && !away] + " › _")
			}
		})
	}
}

// A line that they began and left is in no picture, or its end would be a change.
func TestPilotDriveLineIsInNoPicture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, "THINK wait 900", "HOLD")
		g.see(driveStart)
		g.key("yes\r")
		g.clicked()
		g.desk.to("pilot")
		g.now("wa")
		g.see("stop › wa_")
		looks := 0
		g.desk.mu.Lock()
		g.desk.focus, g.desk.onLook = "app", func() {
			if looks++; !strings.HasSuffix(g.screen(), "stop › _") {
				t.Errorf("a picture shows\n%s", g.screen())
			}
		}
		g.desk.mu.Unlock()
		time.Sleep(3 * time.Second)
		g.desk.mu.Lock()
		defer g.desk.mu.Unlock()
		if looks < 2 {
			t.Error("pictures:", looks)
		}
		g.see("stop › wa_") // it is still there
	})
}

// A person goes from window to window and types, in any order. While they have
// the floor by the rule, the focus stays with them and nothing happens. A key
// that needs a yes gets a whole one with nothing after it. And AFK does not wait
// without a word.
func TestPilotDriveFloorOrders(t *testing.T) {
	ran := 0
	for seed := range int64(60) {
		synctest.Test(t, func(t *testing.T) {
			rnd, script := rand.New(rand.NewSource(seed)), []string{clickApp}
			for range 60 {
				script = append(script, []string{askEnter, "THINK " + askEnter, "wait 700", clickApp + "\ntype \"zz\"", `ask "which"`}[rnd.Intn(5)])
			}
			g := newDriveRig(t, drivePlan{goal: "go"}, script...)
			defer func() { // all of it ends, also after a failure
				_ = g.keys.Close()
				time.Sleep(5 * time.Second)
			}()
			g.desk.borders = seed%2 == 0
			g.see(driveStart)
			g.look.takes = time.Duration(seed%5) * 200 * time.Millisecond
			g.key("yes\r")
			g.clicked()
			at, line, yes, history := "app", "", false, ""
			var until, moved, spoke time.Time
			var over func()                 // ends a sound
			did := func() (n, enters int) { // what AFK did so far
				g.desk.mu.Lock()
				defer g.desk.mu.Unlock()
				return g.desk.looks + len(g.desk.log), strings.Count(g.desk.got["app"], "<enter>")
			}
			last, enters := did()
			live := func(d time.Duration) {
				for end := time.Now().Add(d); ; time.Sleep(20 * time.Millisecond) {
					synctest.Wait()
					n, e := did()
					_, focus, _, _ := g.desk.state()
					if at == "pilot" && (line != "" || time.Now().Before(until)) && (n != last || focus != at) {
						t.Fatalf("seed %d: AFK acted while they had the floor for %v, focus %s:%s", seed, time.Until(until), focus, history)
					}
					if n != last && (over != nil || time.Now().Before(spoke)) {
						t.Fatalf("seed %d: AFK acted while they spoke:%s", seed, history)
					}
					if e != enters && !yes {
						t.Fatalf("seed %d: a key without a yes:%s", seed, history)
					}
					g.term.mu.Lock()
					told := g.term.ask != nil && !g.term.ask.taken || g.term.waits != "" || g.term.d.running() == nil
					g.term.mu.Unlock()
					if n != last || told || moved.IsZero() {
						moved = time.Now()
					} else if time.Since(moved) > 5*time.Second {
						t.Fatalf("seed %d: AFK waits without a word:%s\n%s", seed, history, g.screen())
					}
					ran, yes, last, enters, at = ran+e-enters, yes && e == enters, n, e, focus
					if !time.Now().Before(end) {
						return
					}
				}
			}
			for range 25 {
				live(0)
				if to := []string{"app", "pilot", at, at}[rnd.Intn(4)]; to != at {
					at, history, until = to, history+" >"+to, time.Time{}
					if to == "pilot" {
						yes, until = false, time.Now().Add(pilotStayWait)
					}
					g.desk.to(to)
					if seed%3 > 0 { // not every terminal tells
						g.now(map[bool]string{true: "\x1b[I", false: "\x1b[O"}[to == "pilot"])
					}
					synctest.Wait()
					last, _ = did()
				}
				for _, r := range []string{"yes\r", "yes\r", "no\r", "take red\r", "wa", "\x15", "\r", "yes\rwa", ""}[rnd.Intn(9)] {
					if live(0); at != "pilot" {
						break // it went back by the rule
					}
					history += fmt.Sprintf(" %q", r)
					until = time.Now().Add(pilotStayWait)
					g.term.mu.Lock()
					q, busy := g.term.ask, g.term.d.running() != nil
					no := g.term.why || q != nil && q.step && !q.taken
					g.term.mu.Unlock()
					switch g.now(string(r)); r {
					case '\r':
						if line == "" || line == "yes" || !busy {
							until = time.Now().Add(pilotQuiet)
						} else if !no {
							until = time.Now().Add(pilotGoesOn)
						}
						yes, line = yes || line == "yes", ""
						moved = time.Now() // the screen shows what they said
					case '\x15':
						yes, line = false, ""
					default:
						yes, line = false, line+string(r)
					}
					synctest.Wait()
					last, _ = did()
					live(time.Duration(rnd.Intn(300)) * time.Millisecond)
				}
				live(time.Duration(rnd.Intn(4000)) * time.Millisecond)
				switch d := g.term.d; {
				case over == nil && rnd.Intn(4) == 0:
					over, yes, history = d.Sound(), false, history+" (sound"
				case over != nil && rnd.Intn(2) == 0:
					if rnd.Intn(2) == 0 { // of words, not a cough
						d.Spoken()
						yes, spoke, moved, history = false, time.Now().Add(pilotQuiet), time.Now(), history+" take blue"
						d.Say("take blue")
					}
					over()
					over, history = nil, history+")"
				}
				synctest.Wait()
				last, _ = did()
				if rnd.Intn(4) == 0 {
					live(25 * time.Second)
				}
			}
		})
	}
	if ran < 20 {
		t.Error("only", ran, "approved keys")
	}
}

// lateDesk tells the first time only some time after it has looked which window has the focus.
type lateDesk struct {
	*fakeDesk
	told   atomic.Bool
	looked chan struct{}
}

func (d *lateDesk) Focused(ctx context.Context) (any, error) {
	w, err := d.fakeDesk.Focused(ctx)
	if !d.told.Swap(true) {
		close(d.looked)
		time.Sleep(100 * time.Millisecond)
	}
	return w, err
}

// What was seen before AFK moved the focus must not count after it, or the person would
// seem to have come to Pilot's window. In real time, as a lock stops a test's clock.
func TestPilotDriveOldFocus(t *testing.T) {
	for name, move := range map[string]func(*pilotHands, context.Context){"question": (*pilotHands).Invite, "yes": (*pilotHands).Return} {
		d, desk, _ := newFakeDrive(t, nil)
		_ = d.hands.Click(t.Context(), 5, 5, "left", 1)
		if name == "yes" {
			d.hands.Invite(t.Context())
			d.Finished()
			time.Sleep(pilotQuiet + 10*time.Millisecond)
		}
		late := &lateDesk{fakeDesk: desk, looked: make(chan struct{})}
		d.hands.pilotDesk = late
		var look sync.WaitGroup
		look.Go(func() { d.hands.Floor(t.Context()) })
		<-late.looked
		move(d.hands, t.Context())
		look.Wait()
		if taken, again := d.hands.Floor(t.Context()); taken || again {
			t.Error(name, "nobody did anything", taken, again)
		}
	}
}

// While one look waits for the terminal, a stop still ends another at once.
func TestPilotDriveStopWhileTheTerminalIsLate(t *testing.T) {
	d, _, _ := newFakeDrive(t, nil)
	_ = d.hands.Click(t.Context(), 5, 5, "left", 1)
	d.hands.windowed = true
	d.Keyboard(true)
	var look sync.WaitGroup
	defer look.Wait()
	look.Go(func() { d.hands.Floor(t.Context()) })
	time.Sleep(50 * time.Millisecond)
	ctx, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	began := time.Now()
	d.hands.Floor(ctx)
	if took := time.Since(began); took > pilotMovedWait/2 {
		t.Error("it took", took)
	}
}
