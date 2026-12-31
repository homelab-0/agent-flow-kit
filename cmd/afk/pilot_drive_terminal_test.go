package main

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
)

// driveRig is a whole session with a person at a terminal of w by h.
type driveRig struct {
	*testing.T
	term      *driveTerminal
	keys      *io.PipeWriter
	desk      *fakeDesk
	link      *fakeLink
	look      *fakeLook
	ended     chan error
	mu        sync.Mutex
	out       []byte
	w, h      int
	left      atomic.Int32 // typed, but not read when a question opens
	press     func()       // afk pilot stop
	asked     func(byte) byte
	listening chan struct{}
}

func (g *driveRig) Write(p []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.out = append(g.out, p...)
	return len(p), nil
}

func newDriveRig(t *testing.T, plan drivePlan, script ...string) *driveRig {
	t.Helper()
	in, keys := io.Pipe()
	g := &driveRig{T: t, keys: keys, desk: newFakeDesk(), ended: make(chan error, 1), listening: make(chan struct{}), w: 90, h: 24}
	g.term = &driveTerminal{out: g, left: func() int { return int(g.left.Swap(0)) }, size: func() (int, int) {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.w, g.h
	}}
	plan.open = func(context.Context) (pilotDesk, error) { return g.desk, nil }
	if plan.link == nil {
		plan.link = func(_ context.Context, allow func(context.Context, pilotSight) error) pilotLink {
			g.link = &fakeLink{allow: allow, to: homeSight, script: script}
			return g.link
		}
	}
	if plan.look == nil {
		plan.look = func(_ context.Context, allow func(context.Context, pilotSight) error) pilotSecond {
			g.look = &fakeLook{allow: allow, to: homeSight}
			return g.look
		}
	}
	plan.listen = func(asked func(byte) byte) (io.Closer, error) {
		g.asked, g.press = asked, func() { asked(pilotStops) }
		close(g.listening)
		return io.NopCloser(nil), nil
	}
	go func() { g.ended <- g.term.run(t.Context(), in, plan) }()
	t.Cleanup(func() {
		keys.Close()
		for _, frame := range g.frames() {
			if strings.Count(frame, "\n") >= g.h {
				t.Error("this scrolls", frame)
			}
		}
	})
	return g
}

func (g *driveRig) frames() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return strings.Split(ansi.Strip(strings.ReplaceAll(string(g.out), "\x1b[H", "\f")), "\f")
}

func (g *driveRig) screen() string {
	all := g.frames()
	return strings.ReplaceAll(all[len(all)-1], "\r", "")
}

// see waits until the screen has all of want.
func (g *driveRig) see(want ...string) string {
	g.Helper()
	for end := time.Now().Add(25 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s := g.screen()
		if !slices.ContainsFunc(want, func(w string) bool { return !strings.Contains(s, w) }) {
			return s
		}
		if time.Now().After(end) {
			g.Fatalf("no %q on\n%s", want, s)
		}
	}
}

// settled waits until the loop has its picture of the open question.
func (g *driveRig) settled() {
	for last, since := -1, time.Now(); time.Since(since) < 500*time.Millisecond; time.Sleep(10 * time.Millisecond) {
		g.desk.mu.Lock()
		if g.desk.looks != last {
			last, since = g.desk.looks, time.Now()
		}
		g.desk.mu.Unlock()
	}
}

func (g *driveRig) now(s string) { _, _ = g.keys.Write([]byte(s)) }

// clicked waits for AFK's first click.
func (g *driveRig) clicked() {
	for log := ""; !strings.Contains(log, "click"); log, _, _, _ = g.desk.state() {
		time.Sleep(time.Millisecond)
	}
}

// thinking waits until the model has its second picture.
func (g *driveRig) thinking() {
	g.see("Clicks")
	for len(g.link.seen()) < 2 {
		time.Sleep(time.Millisecond)
	}
}

// races types s in the very moment that the next question comes up. Before that
// AFK would wait for the line.
func (g *driveRig) races(s string) {
	on := g.term.d.on
	g.term.d.on = func(e drive.Event) {
		if e.Kind == drive.Confirm && s != "" {
			g.now(s)
			s = ""
		}
		on(e)
	}
}

// key types s, but not before a person can have read the question.
func (g *driveRig) key(s string) {
	g.term.mu.Lock()
	asked := g.term.asked
	g.term.mu.Unlock()
	time.Sleep(time.Until(asked.Add(driveRead)))
	g.now(s)
}

func (g *driveRig) over() error {
	g.Helper()
	select {
	case err := <-g.ended:
		return err
	case <-time.After(5 * time.Second):
		g.Fatal("did not end:\n" + g.screen())
		return nil
	}
}

const driveStart = "Type yes to start"

func TestPilotDriveTerminalConsent(t *testing.T) {
	for _, answer := range []string{"no\r", "\r", "y\r", "yes please\r", "stop\r", "\x03", "\x1b[200~yes\r\x1b[201~\x03"} {
		g := newDriveRig(t, drivePlan{goal: "tidy up"})
		g.see(driveStart, "Goal: tidy up", "cli with m1 · Home · cost: free", "your only monitor", "mouse and keyboard", "only Ctrl+C in this window, or typing stop, stops AFK")
		if s := g.screen(); strings.Contains(s, "Lock screen") || strings.Contains(s, "This terminal") {
			t.Error(s)
		}
		g.key(answer)
		if err := g.over(); err != nil {
			t.Error(answer, err)
		}
		if log, _, _, _ := g.desk.state(); strings.Trim(log, "release,") != "" || g.desk.looks != 0 || len(g.link.seen()) != 0 {
			t.Errorf("after %q: %s, %d pictures, %d turns", answer, log, g.desk.looks, len(g.link.seen()))
		}
	}
	g := newDriveRig(t, drivePlan{monitor: "DP-1", away: true})
	g.desk.noLock = true
	g.see(driveStart, "the monitor DP-1", "outside that desktop")
	g.keys.Close() // the terminal is gone
	if err := g.over(); err != nil {
		t.Error(err)
	}
	p := drivePlan{}
	if s := p.terms("", homeSight, false, ""); !strings.Contains(s, "AFK would not notice it") {
		t.Error(s)
	}
}

func TestPilotDriveTerminalGoals(t *testing.T) {
	g := newDriveRig(t, drivePlan{}, clickApp+"\nsay \"I look around\"\ntype \"a b\"", "HOLD", "confirm \"send the mail\"\npress enter at 5 5 \"send\"", `done "sent it"`)
	g.see(driveStart)
	g.key("yes\r")
	g.see("What should AFK do?", "Goal ›")
	g.key("write a mail\r")
	g.see("AFK works on: write a mail", "AFK: I look around", "· Clicks at 5 5", `· Types "a b"`)
	g.thinking()
	g.key("to Mo\x7faria\r") // while the model thinks
	g.see("AFK wants your yes for this: send the mail", "press enter", "Type yes")
	if s := g.screen(); strings.Contains(s, "I look around") || !strings.Contains(strings.Join(g.frames(), ""), "You: to Maria") {
		t.Error("the question is not all there is, or the correction was not shown", s)
	}
	g.desk.to("pilot")
	g.key("yes\r")
	g.see("AFK says it is done: sent it", "its own claim", "AFK: I look around", "What should AFK do?")
	if _, _, app, pilot := g.desk.state(); app != "a b<enter>" || pilot != "" {
		t.Errorf("app %q, own %q", app, pilot)
	}
	turns := g.link.seen()
	if last := turns[len(turns)-1].Goal; !strings.Contains(last, "to Maria") {
		t.Error(last)
	}
	g.key("and now rest\r")
	g.see("AFK says it is done: all done", "looks the same")
	turns = g.link.seen()
	if last := turns[len(turns)-1].Goal; last != "and now rest" {
		t.Error(last)
	}
	g.key("end\r")
	if err := g.over(); err != nil {
		t.Error(err)
	}
}

func TestPilotDriveTerminalQuestions(t *testing.T) {
	synctest.Test(t, testQuestions)
}

func testQuestions(t *testing.T) {
	long := `type at 5 5 "` + strings.Repeat("word ", 60) + `end of it"`
	g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, "THINK confirm \"one\"\npress enter at 5 5 \"send\"", "confirm \"two\"\npress enter at 5 5 \"send\"", "confirm \"three\"\n"+long, `ask "which"`, `done "ok"`)
	g.see(driveStart)
	g.races("yes") // the last word is half typed when the question opens
	g.key("yes\r")
	g.see("yes for this: one")
	before := g.term.asked.Add(-time.Nanosecond)
	g.term.take([]byte("yes\r"), before) // read before, handled after
	if s := g.screen(); strings.Contains(s, "yes_") || !strings.Contains(s, "yes for this: one") {
		t.Error("old input is still there", s)
	}
	g.key("\r") // ends the old line
	g.key("\r")
	g.see("yes for this: two")
	g.key("yes, but later\r") // no yes, but words for the model
	s := g.see("yes for this: three", "end of it", "_")
	if strings.Count(s, "word") != 60 {
		t.Error("the line is not whole", s)
	}
	g.mu.Lock()
	g.h = 7
	g.mu.Unlock()
	g.term.redraw(func() {})
	g.see("does not fit")
	g.key("yes\r")
	time.Sleep(50 * time.Millisecond)
	if _, _, app, _ := g.desk.state(); app != "" {
		t.Error("a yes to what was not shown ran", app)
	}
	g.mu.Lock()
	g.h = 24
	g.mu.Unlock()
	g.term.redraw(func() {})
	g.see("end of it")
	g.key("NO\r")
	g.see("AFK asks: which")
	g.key("\r\x1b[Athe \x1b[200~green\rone\x1b[201~\r")
	g.see("AFK says it is done: ok")
	turns := g.link.seen()
	if last := turns[len(turns)-1].Goal; !strings.Contains(last, "Correction from the person: yes, but later") || !strings.Contains(last, "answered: the green one") {
		t.Error(last)
	}
	if _, _, app, pilot := g.desk.state(); app != "" || pilot != "" {
		t.Errorf("app %q, own %q", app, pilot)
	}
}

// While the loop checks a yes, nothing in the window may change. When it holds
// one back, the person is told so, also above the next question.
func TestPilotDriveTerminalHeldBack(t *testing.T) {
	synctest.Test(t, testHeldBack)
}

func testHeldBack(t *testing.T) {
	g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, `click 5 5 "Delete message 3"`, "confirm \"delete it\"\n"+clickApp, "confirm \"again\"\n"+clickApp)
	g.see(driveStart)
	g.key("yes\r")
	const changed = "Something on the screen changed after you were asked"
	for i, want := range []string{"Delete message 3 (this may not be possible to take back", "delete it", "again"} {
		s := g.see("AFK wants your yes for this: "+want, "The one step that a yes runs:\nclick 5 5")
		if strings.Contains(s, changed) != (i > 0) {
			t.Error(i, s)
		}
		g.settled()
		g.desk.mu.Lock()
		g.desk.moved++
		g.desk.mu.Unlock()
		g.key("yes")
		typed := strings.TrimSuffix(g.see("› yes_"), "_")
		start := len(g.frames())
		g.key("\r")
		if i < 2 { // the next question. The hint alone can still be from the last one
			g.see(changed, "yes for this: "+[]string{"delete it", "again"}[i])
		} else {
			g.see("I stopped. 3 times in a row I held back a step", "Not finished", driveClick)
		}
		held := 0
		for _, frame := range g.frames()[start:] {
			if frame = strings.ReplaceAll(frame, "\r", ""); !strings.Contains(frame, "yes for this: "+want) {
				break
			}
			if held++; frame != typed {
				t.Errorf("after the yes there was\n%s\ninstead of\n%s", frame, typed)
			}
		}
		if held == 0 {
			t.Error("the question went away with the yes")
		}
	}
	if log, _, _, _ := g.desk.state(); strings.Count(log, "click") != 1 {
		t.Error("a step ran that was held back", log)
	}
}

// What was under way when the question opened is no answer, and a stop in it is
// still a stop.
func TestPilotDriveTerminalHalfLine(t *testing.T) {
	for name, c := range map[string]struct {
		before, after string
		unread        int32
		want          string
	}{
		"typed":           {"if she asks, say ", "yes\r", 0, "so that line is no answer"},
		"typed, two":      {"if she asks", "\x15yes\x7f\x7f\x7fyes\r", 0, "so that line is no answer"},
		"pasted":          {"\x1b[200~yes\ryes", "yes\r\x1b[201~\r", 0, "so that line is no answer"},
		"paste begins":    {"\x1b[20", "0~yes\x1b[201~\r", 0, "so that line is no answer"},
		"unread":          {"", "yes\r", 1, "so that line is no answer"},
		"all unread":      {"", "yes\r", 4, "so that line is no answer"},
		"half unread":     {"", "no\ryes\r", 4, "so that line is no answer"},
		"pasted after it": {"", "\x1b[200~yes\x1b[201~\r", 0, "A pasted yes does not count"},
		"stop":            {"st", "op\r", 0, ""},
		"stop after all":  {"yes, but", " stop\r", 0, ""},
		"stop, AFK typed": {"zz", "zzstop\r", 0, ""},
		"stop, unread":    {"s", "top\r", 2, ""},
		"stop at once":    {"", "stop\ryes\r", 7, ""},
	} {
		synctest.Test(t, func(t *testing.T) {
			t.Log(name)
			g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, "THINK confirm \"send\"\npress enter at 5 5 \"send\"")
			g.see(driveStart)
			g.races(c.before)
			g.key("yes\r")
			g.thinking()
			g.left.Store(c.unread)
			g.see("yes for this: send")
			g.key(c.after)
			if c.want == "" {
				g.see("You stopped it", "What should AFK do?")
			} else {
				g.see(c.want, "yes for this: send", "refuse › _")
			}
			if _, _, app, _ := g.desk.state(); app != "" {
				t.Fatalf("app got %q", app)
			}
			if c.want != "" {
				g.settled()
				g.key("yes\r")
				g.see("AFK says it is done")
				if _, _, app, _ := g.desk.state(); app != "<enter>" {
					t.Errorf("after a new yes app got %q", app)
				}
			}
		})
	}
}

// A yes that came while AFK's own input may have reached the window is none.
func TestPilotDriveTerminalUntrustedYes(t *testing.T) {
	synctest.Test(t, testUntrustedYes)
}

func testUntrustedYes(t *testing.T) {
	g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, "confirm \"send\"\npress enter at 5 5 \"send\"")
	g.see(driveStart)
	g.key("yes\r")
	g.see("yes for this: send")
	sent := g.term.d.hands.sending(false)
	g.key("yes\r")
	synctest.Wait() // it was read
	sent(true)
	g.see("so your answer was not used", "refuse › _")
	if _, _, app, _ := g.desk.state(); app != "" {
		t.Error("app got", app)
	}
	g.settled()
	g.key("yes\r")
	g.see("AFK says it is done")
}

func TestPilotDriveTerminalEscapeThenStop(t *testing.T) {
	for _, keys := range [][]string{{"\x1b", "stop\r"}, {"\x1bstop\r"}, {"go on", "\x1b", "stop\r"}, {"\x1b", "\x1b", "stop\r"}, {"\x1b", "[I", "stop\r"}} {
		t.Run(strings.Join(keys, "+"), func(t *testing.T) {
			t.Parallel()
			g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, "HOLD")
			g.see(driveStart)
			g.key("yes\r")
			g.see("Clicks")
			for _, key := range keys {
				g.key(key)
			}
			g.see("You stopped it", "What should AFK do?")
		})
	}
}

// The person goes straight on with a second line, which must not go to the
// program. The focus goes back once they have stopped, and the hands wait.
func TestPilotDriveTerminalSecondLine(t *testing.T) {
	synctest.Test(t, testSecondLine)
}

func testSecondLine(t *testing.T) {
	g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, "HOLD", clickApp+"\ntype \"x\"")
	g.see(driveStart)
	g.key("yes\r")
	g.see("Clicks")
	g.desk.to("pilot")
	g.key("the blue one\r")
	for _, r := range "no, the red one" {
		time.Sleep(100 * time.Millisecond)
		if log, focus, _, _ := g.desk.state(); focus != "pilot" || strings.Count(log, "click") != 1 {
			t.Fatalf("before %q the focus was in %q: %s", r, focus, log)
		}
		g.key(string(r))
	}
	time.Sleep(pilotQuiet + 200*time.Millisecond) // they think, in the middle of the line
	if _, focus, _, _ := g.desk.state(); focus != "pilot" {
		t.Error("the focus went away from half a line")
	}
	g.key("\r")
	g.see("AFK says it is done")
	log, focus, app, pilot := g.desk.state()
	if focus != "app" || app != "x" || pilot != "" || strings.Count(log, "back") != 1 {
		t.Error(log, focus, app, pilot)
	}
	turns := g.link.seen()
	if last := turns[len(turns)-1].Goal; !strings.Contains(last, "the blue one") || !strings.Contains(last, "no, the red one") {
		t.Error(last)
	}
}

// Nobody can have read a question that has just come up.
func TestPilotDriveTerminalTooSoon(t *testing.T) {
	for _, keys := range []string{"yes\r", "y", "stop\r"} {
		t.Run(keys, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, "confirm \"send\"\npress enter at 5 5 \"send\"")
				g.see(driveStart)
				g.key("yes\r")
				g.see("yes for this: send")
				g.now(keys)
				if keys == "stop\r" {
					g.see("You stopped it", "What should AFK do?")
					return
				}
				g.see("so that line is no answer", "yes for this: send")
				if keys == "y" {
					g.key("es\r") // the rest comes later
				}
				g.see("refuse › _")
				g.settled()
				if _, _, app, _ := g.desk.state(); app != "" {
					t.Fatal("app got", app)
				}
				g.key("yes\r")
				g.see("AFK says it is done")
			})
		})
	}
}

// They type on after the yes. That may be a second thought, so the step is off.
func TestPilotDriveTerminalTypesOn(t *testing.T) {
	synctest.Test(t, testTypesOn)
}

func testTypesOn(t *testing.T) {
	g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, "confirm \"send\"\n"+clickApp, "confirm \"again\"\n"+clickApp)
	g.see(driveStart)
	g.key("yes\r")
	g.see("yes for this: send")
	g.settled()
	g.desk.to("pilot")
	g.key("yes\rwait")
	g.see("You went on after your yes, so AFK did not do that step", "stop › wait_")
	time.Sleep(pilotQuiet + 200*time.Millisecond)
	if log, _, _, _ := g.desk.state(); strings.Count(log, "click") != 1 || len(g.link.seen()) != 2 {
		t.Error("it went on in the middle of their line", log, len(g.link.seen()))
	}
	g.key("\x15\r") // they clear it
	g.see("You went on after your yes", "yes for this: again")
	g.settled()
	g.key("yes\r")
	g.see("AFK says it is done")
	if log, _, _, _ := g.desk.state(); strings.Count(log, "click") != 2 {
		t.Error(log)
	}
}

// Letters of the model that come in after AFK had looked at the line.
func TestPilotDriveTerminalStopWithMore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, "HOLD")
		g.see(driveStart)
		g.key("yes\r")
		g.see("Clicks")
		g.term.d.hands.sending(false)(true)
		g.key("zzstop\r")
		g.see("You stopped it")
	})
}

// An action that waits for the person's line must not begin at its Enter, but
// when the stop or the correction has reached the task.
func TestPilotDriveTerminalWaitsForTheLine(t *testing.T) {
	d, _, _ := newFakeDrive(t, nil)
	g := &driveRig{T: t, w: 90, h: 24}
	busy := make(chan bool, 1)
	held := func() bool { d.hands.mu.Lock(); defer d.hands.mu.Unlock(); return d.hands.floor.holds > 0 }
	term := &driveTerminal{out: g, d: d, work: make(chan func(), 1), size: func() (int, int) { return 90, 24 }}
	term.end = func() {
		time.Sleep(20 * time.Millisecond)
		busy <- held()
	}
	term.take([]byte("stop\r"), time.Now())
	if !<-busy {
		t.Error("the task went on before the stop")
	}
	term.take([]byte("go on\r"), time.Now())
	if !held() {
		t.Error("the task went on before the correction")
	}
	(<-term.work)()
	if held() {
		t.Error("the task waits after the correction")
	}
}

// A line typed while a yes is checked is a correction, and the step is off.
func TestPilotDriveTerminalSecondThoughts(t *testing.T) {
	synctest.Test(t, testSecondThoughts)
}

func testSecondThoughts(t *testing.T) {
	g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, "confirm \"send\"\npress enter at 5 5 \"send\"")
	g.see(driveStart)
	g.key("yes\r")
	g.see("yes for this: send")
	g.key("yes\rno, wait\r")
	g.see("AFK says it is done")
	if _, _, app, _ := g.desk.state(); app != "" || strings.Contains(strings.Join(g.frames(), ""), "Something on the screen") {
		t.Error("app got", app)
	}
	if turns := g.link.seen(); !strings.Contains(turns[len(turns)-1].Goal, "no, wait") {
		t.Error(turns[len(turns)-1].Goal)
	}
}

func TestPilotDriveTerminalStops(t *testing.T) {
	for name, stop := range map[string]func(*driveRig){
		"typed":         func(g *driveRig) { g.key("stop\r") },
		"ctrl+c":        func(g *driveRig) { g.key("\x03") },
		"from anywhere": func(g *driveRig) { g.press() },
	} {
		for at, script := range map[string]string{"AFK works on": "HANG", "yes for this": "confirm \"send\"\npress enter at 5 5 \"send\"", "to Elsewhere": "MOVE to", "Types": `type "` + strings.Repeat("z", 400) + `"`} {
			t.Run(name+" "+at, func(t *testing.T) {
				t.Parallel()
				g := newDriveRig(t, drivePlan{goal: "go"}, clickApp, script)
				g.desk.onType = func(string) { time.Sleep(30 * time.Millisecond) }
				g.see(driveStart)
				g.key("yes\r")
				if at == "to Elsewhere" {
					at = "AFK wants to send pictures"
				}
				g.see(at)
				for script == "HANG" && len(g.link.seen()) < 2 {
					time.Sleep(time.Millisecond)
				}
				began := time.Now()
				stop(g)
				g.see("Not finished. You stopped it.", "What should AFK do?")
				if took := time.Since(began); took > time.Second {
					t.Error(name, at, took)
				}
				if _, _, app, _ := g.desk.state(); len(app) >= 400 || strings.Contains(app, "enter") {
					t.Error(name, at, len(app))
				}
				if script == "HANG" {
					g.key("end\r")
				} else {
					stop(g) // the same stop once more
					g.see("AFK has stopped already.")
					g.term.stopped.Add(-driveSameStop.Milliseconds())
					stop(g) // with nothing to stop, it ends the session
				}
				if err := g.over(); err != nil {
					t.Error(name, at, err)
				}
			})
		}
	}
	// The router hangs before anything was asked.
	g := newDriveRig(t, drivePlan{link: func(context.Context, func(context.Context, pilotSight) error) pilotLink { return hungLink{} }})
	g.see("getting ready")
	<-g.listening
	g.press()
	if err := g.over(); err != nil || g.desk.looks != 0 {
		t.Error(err)
	}
}

type hungLink struct{ drive.Mind }

func (hungLink) Prepare(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
func (hungLink) Close()                            {}

func TestPilotDriveCloseDoesNotHang(t *testing.T) {
	t.Parallel()
	d, desk, _ := newFakeDrive(t, nil)
	d.link = stuckLink{d.link}
	began := time.Now()
	d.Close()
	if took := time.Since(began); took < pilotCloseWait || took > pilotCloseWait+time.Second {
		t.Error(took)
	}
	if log, _, _, _ := desk.state(); log != "" {
		t.Error(log)
	}
}

type stuckLink struct{ pilotLink }

func (stuckLink) Close() { select {} }
