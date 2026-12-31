package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/computer"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
)

type deskWindow struct {
	name string
	list int
}

// fakeDesk has an "app" and Pilot's own "pilot" window. Keys go where the
// focus is, and a click always goes to the app.
type fakeDesk struct {
	mu       sync.Mutex
	focus    string // "" for none
	focusErr error
	got      map[string]string // keys by window
	log      []string
	looks    int
	raises   bool // giving the focus back brings something to the front
	gone     bool // the window to give it back to has closed
	borders  bool // the picture shows whether Pilot's window has the focus
	moved    int  // how much of the picture is something new
	noLock   bool
	list     int                // grows when the window list is lost and read anew
	onLook   func()             // while a picture is taken
	onType   func(piece string) // while a piece is being typed
	onPress  func(chord string) // which can move the focus
	onClick  string             // the window a click ends in, "app" if empty
}

func newFakeDesk() *fakeDesk { return &fakeDesk{focus: "pilot", got: map[string]string{}} }

func (d *fakeDesk) do(ctx context.Context, what string, change func()) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.log = append(d.log, what)
	if change != nil {
		change()
	}
	return nil
}

func (d *fakeDesk) to(window string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.focus = window
}

func (d *fakeDesk) state() (log, focus, app, pilot string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.log, ","), d.focus, d.got["app"], d.got["pilot"]
}

func (d *fakeDesk) Look(ctx context.Context) (drive.Frame, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.onLook != nil {
		d.onLook()
	}
	d.looks++
	img := image.NewGray(image.Rect(0, 0, 100, 100))
	img.Set(len(d.log)%100, 99, color.White) // every action shows a little
	if d.borders && d.focus == "pilot" {
		draw.Draw(img, image.Rect(0, 10, 1, 90), image.White, image.Point{}, draw.Src)
	}
	for i := range d.moved * 100 {
		img.Set(i%100, i/100, color.White)
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return drive.Frame{PNG: b.Bytes(), Width: 100, Height: 100}, ctx.Err()
}
func (d *fakeDesk) Move(ctx context.Context, _, _ int) error { return d.do(ctx, "move", nil) }
func (d *fakeDesk) Click(ctx context.Context, _, _ int, _ string, _ int) error {
	return d.do(ctx, "click", func() { d.focus = cmp.Or(d.onClick, "app") })
}
func (d *fakeDesk) Drag(ctx context.Context, _, _, _, _ int) error   { return d.do(ctx, "drag", nil) }
func (d *fakeDesk) Scroll(ctx context.Context, _, _, _, _ int) error { return d.do(ctx, "scroll", nil) }
func (d *fakeDesk) Type(ctx context.Context, s string) error {
	if d.onType != nil {
		d.onType(s)
	}
	return d.do(ctx, "type", func() { d.got[d.focus] += s })
}
func (d *fakeDesk) Press(ctx context.Context, s string) error {
	err := d.do(ctx, "press", func() { d.got[d.focus] += "<" + s + ">" })
	if d.onPress != nil {
		d.onPress(s)
	}
	return err
}
func (d *fakeDesk) Focused(ctx context.Context) (any, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.focusErr != nil {
		return nil, d.focusErr
	}
	if d.focus == "" {
		return nil, computer.ErrNoFocus
	}
	return deskWindow{d.focus, d.list}, ctx.Err()
}
func (d *fakeDesk) Refocus(ctx context.Context, w any) error {
	name := w.(deskWindow).name
	if name == "pilot" {
		return d.do(ctx, "invite", func() { d.focus = name })
	}
	d.mu.Lock()
	gone := d.gone
	d.mu.Unlock()
	if gone {
		return computer.ErrWindowGone
	}
	return d.do(ctx, "back", func() {
		if d.focus = name; d.raises {
			d.moved = 5
		}
	})
}
func (d *fakeDesk) SameList(a, b any) bool { return a.(deskWindow).list == b.(deskWindow).list }
func (d *fakeDesk) Release() error         { return d.do(context.Background(), "release", nil) }
func (d *fakeDesk) DetectsLock() bool      { return !d.noLock }
func (d *fakeDesk) Close() error           { return nil }

// fakeLink writes one script entry a turn. An entry can also be a hang, or a
// change of who gets the pictures.
type fakeLink struct {
	allow  func(context.Context, pilotSight) error
	to     pilotSight
	mu     sync.Mutex
	script []string
	turns  []drive.Turn
}

func (l *fakeLink) Prepare(ctx context.Context) error { return l.allow(ctx, l.to) }
func (l *fakeLink) Close()                            {}
func (l *fakeLink) Next(ctx context.Context, t drive.Turn, emit func(string)) error {
	l.mu.Lock()
	say := `done "all done"`
	if len(l.script) > 0 {
		say, l.script = l.script[0], l.script[1:]
	}
	l.turns = append(l.turns, t)
	l.mu.Unlock()
	if model, ok := strings.CutPrefix(say, "MOVE "); ok {
		if err := l.allow(ctx, pilotSight{Harness: "cli", Model: model, Place: "Elsewhere", Cost: "Plan", Why: "limit"}); err != nil {
			return err
		}
		say = `done "moved"`
	} else if rest, ok := strings.CutPrefix(say, "THINK "); ok {
		time.Sleep(600 * time.Millisecond)
		say = rest
	} else if say == "HOLD" { // until the person has said something
		if !strings.Contains(t.Goal, "Correction") {
			<-ctx.Done()
		}
		return ctx.Err()
	} else if say == "HANG" { // even a cancel does not end it soon
		time.Sleep(3 * time.Second)
		return ctx.Err()
	}
	for _, line := range pilotLines(say) {
		emit(line)
	}
	return nil
}

func (l *fakeLink) seen() (turns []drive.Turn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.turns)
}

// clickApp is a line that clicks in the app.
const clickApp = `click 5 5 "the app"`

var homeSight = pilotSight{Harness: "cli", Model: "m1", Place: "Home", Cost: "Local"}

// newFakeDrive is a session whose events reach on, or answer if that is nil.
func newFakeDrive(t *testing.T, on func(*pilotDrive, drive.Event), script ...string) (*pilotDrive, *fakeDesk, *fakeLink) {
	t.Helper()
	desk := newFakeDesk()
	d := &pilotDrive{hands: &pilotHands{pilotDesk: desk}}
	d.on = func(e drive.Event) {
		if on != nil {
			on(d, e)
		}
	}
	link := &fakeLink{allow: d.allow, to: homeSight, script: script}
	d.link, d.look = link, &fakeLook{allow: d.allowSecond, to: homeSight}
	if err := d.Own(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got, err := d.Prepare(t.Context()); err != nil || got != homeSight {
		t.Fatal(got, err)
	}
	return d, desk, link
}

func TestPilotDriveOwnWindow(t *testing.T) {
	d, desk, link := newFakeDrive(t, nil, `press enter "next line"`, `type "x"`, clickApp+"\ntype \"hello\"\npress enter \"next line\"")
	if err := d.Do(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if _, _, app, pilot := desk.state(); app != "hello<enter>" || pilot != "" {
		t.Errorf("app got %q, Pilot's own window %q", app, pilot)
	}
	turns := link.seen()
	for _, turn := range turns[1:3] {
		if len(turn.Results) == 0 || !strings.Contains(turn.Results[0], "click the program you want first") {
			t.Error("the model was told", turn.Results)
		}
	}
	// Real answers are new pointers each time.
	a, errA := pilotSame(&computer.Window{}, nil)
	b, errB := pilotSame(&computer.Window{}, nil)
	if a != b || errA != nil || errB != nil {
		t.Error("two answers about one window differ")
	}
	if _, err := pilotSame(nil, computer.ErrLocked); !errors.Is(err, computer.ErrLocked) || errors.Is(err, computer.ErrNoFocus) {
		t.Error(err)
	}
}

func TestPilotDriveKeysNeedToKnowTheFocus(t *testing.T) {
	d, desk, _ := newFakeDrive(t, nil)
	ctx := t.Context()
	for err, sent := range map[error]bool{computer.ErrNoFocus: true, computer.ErrLocked: false, computer.ErrNoFocusControl: false} {
		desk.focusErr, desk.log = err, nil
		got := d.hands.Press(ctx, "a")
		if log, _, _, _ := desk.state(); (got == nil) != sent || strings.Contains(log, "press") != sent {
			t.Error(err, got, log)
		}
	}
	desk.focusErr = nil
	for _, window := range []string{"pilot", "app", "another"} {
		if desk.to(window); !errors.Is(d.hands.Type(ctx, "a"), errPilotFocus) {
			t.Error("typed in", window)
		}
	}
	if _ = d.hands.Click(ctx, 1, 1, "left", 1); d.hands.Type(ctx, "a") != nil {
		t.Error("a click did not settle it")
	}
	if desk.to("popup"); !errors.Is(d.hands.Press(ctx, "a"), errPilotFocus) {
		t.Error("typed in a window that came up by itself")
	}
	// It may once the model got a picture of that window with the focus.
	_, _ = d.hands.Look(ctx)
	if !errors.Is(d.hands.Press(ctx, "a"), errPilotFocus) {
		t.Error("typed in a window that only the loop saw")
	}
	if d.hands.saw(); d.hands.Press(ctx, "a") != nil {
		t.Error("the model saw it and may not type there")
	}
	desk.to("pilot")
	_, _ = d.hands.Look(ctx)
	if d.hands.saw(); !errors.Is(d.hands.Press(ctx, "a"), errPilotFocus) {
		t.Error("typed in Pilot's own window")
	}
	// Where the person is elsewhere, no window here is Pilot's own.
	d.hands.own, d.hands.floor = nil, pilotFloor{}
	if err := d.Own(ctx, true); err != nil || d.hands.own != nil || d.hands.Press(ctx, "a") != nil {
		t.Error(err)
	}
	desk.focusErr = computer.ErrNoFocus
	if d.Own(ctx, true) != nil || !errors.Is(d.Own(ctx, false), computer.ErrNoFocus) {
		t.Error("no window has the focus")
	}
	desk.focusErr = computer.ErrNoFocusControl
	if !errors.Is(d.Own(ctx, true), computer.ErrNoFocusControl) || !errors.Is(d.Own(ctx, false), computer.ErrNoFocusControl) {
		t.Error("started without focus control")
	}
}

// The person turns to Pilot's window in the middle of a long text.
func TestPilotDriveFocusMovesWhileTyping(t *testing.T) {
	d, desk, _ := newFakeDrive(t, nil)
	_ = d.hands.Click(t.Context(), 1, 1, "left", 1)
	pieces, mixed := 0, 0
	d.hands.mixed = func() { mixed++ }
	var mark uint64
	desk.onType = func(string) {
		if pieces++; pieces == 2 {
			mark = d.Heard()
			desk.to("pilot")
		}
	}
	err := d.hands.Type(t.Context(), strings.Repeat("é", 10*pilotTypeRunes))
	if _, _, app, pilot := desk.state(); !errors.Is(err, errPilotFocus) || len([]rune(app)) != pilotTypeRunes || len([]rune(pilot)) != pilotTypeRunes {
		t.Error(err, len(app), len(pilot))
	}
	if mixed != 1 || d.Trusted(mark) || !d.Trusted(d.Heard()) {
		t.Error("what the model typed there counts as the person's", mixed)
	}
	// Once they type, the task waits, and a moment longer.
	d.Typed(true)
	d.Finished()
	if taken, _ := d.hands.Floor(t.Context()); !taken {
		t.Error("does not wait")
	}
}

func TestPilotDriveGivesTheFocusBack(t *testing.T) {
	for name, one := range map[string]struct {
		script []string
		reply  func(*pilotDrive, int) bool
		want   string
	}{
		"yes":        {[]string{clickApp, "confirm \"send it\"\npress enter at 5 5 \"send\""}, func(d *pilotDrive, id int) bool { return d.Approve(id, true) }, "<enter>"},
		"no":         {[]string{clickApp, "confirm \"send it\"\npress enter at 5 5 \"send\""}, func(d *pilotDrive, id int) bool { return d.Approve(id, false) }, ""},
		"answer":     {[]string{clickApp, `ask "which"`, `type "blue"`}, func(d *pilotDrive, id int) bool { return d.Answer(id, "the blue one") }, "blue"},
		"correction": {[]string{clickApp, `ask "which"`, `type "red"`}, func(d *pilotDrive, _ int) bool { return d.Say("take red") }, "red"},
	} {
		t.Run(name, func(t *testing.T) {
			var desk *fakeDesk
			d, made, link := newFakeDrive(t, func(d *pilotDrive, e drive.Event) {
				if e.Kind == drive.Ask || e.Kind == drive.Confirm {
					desk.to("pilot") // where they type the reply
					d.Finished()
					if !one.reply(d, e.ID) {
						t.Error("the reply was late")
					}
				}
			}, one.script...)
			desk = made
			if err := d.Do(t.Context(), "go"); err != nil {
				t.Fatal(err)
			}
			log, focus, app, pilot := desk.state()
			if app != one.want || pilot != "" || focus != "app" || strings.Count(log, "back") != 1 {
				t.Errorf("app %q, own %q, focus on %s, %s", app, pilot, focus, log)
			}
			goal := link.seen()[len(link.seen())-1].Goal
			if name == "answer" != strings.Contains(goal, "the blue one") || name == "correction" != strings.Contains(goal, "take red") {
				t.Error(goal)
			}
		})
	}
}

// The person turns to Pilot's window when the question opens, which shows. Their
// yes counts the first time, because the program gets the focus back.
func TestPilotDriveYesFromPilotsWindow(t *testing.T) {
	for _, line := range []string{`press enter at 5 5 "send"`, clickApp} {
		asked := 0
		var desk *fakeDesk
		d, made, _ := newFakeDrive(t, func(d *pilotDrive, e drive.Event) {
			if e.Kind == drive.Confirm {
				asked++
				desk.to("pilot")
				go func() {
					time.Sleep(2 * time.Second) // by then the loop has its picture
					d.Finished()
					d.Approve(e.ID, true)
				}()
			}
		}, clickApp, "confirm \"send\"\n"+line)
		desk = made
		desk.borders = true
		if err := d.Do(t.Context(), "go"); err != nil {
			t.Fatal(err)
		}
		log, focus, app, pilot := desk.state()
		if asked != 1 || focus != "app" || pilot != "" || strings.Count(log, "back") != 1 || line != clickApp && app != "<enter>" {
			t.Error(line, asked, log, focus, app, pilot)
		}
	}
}

func TestPilotDriveNewProvider(t *testing.T) {
	for _, yes := range []bool{true, false} {
		asked := 0
		d, _, link := newFakeDrive(t, func(d *pilotDrive, e drive.Event) {
			if e.Kind == pilotAllow {
				if asked++; !strings.Contains(e.Text, "m2 · Elsewhere") || !strings.Contains(e.Text, "limit") {
					t.Error(e.Text)
				}
				if d.Approve(e.ID-1, true) || !d.Approve(e.ID, yes) || d.Approve(e.ID, true) {
					t.Error("the wrong reply counted")
				}
			}
		}, "MOVE m2", "MOVE m2")
		err := d.Do(t.Context(), "go")
		if (err == nil) != yes || asked != 1 || len(link.seen()) != 1 || !yes && !strings.Contains(err.Error(), "did not allow") {
			t.Error(yes, err, asked, len(link.seen()))
		}
		// A yes lasts for the next goal, and a no does not.
		if _ = d.Do(t.Context(), "again"); yes != (asked == 1) {
			t.Error(yes, asked)
		}
	}
	// A turn that was cancelled can't agree to anything later.
	d, _, _ := newFakeDrive(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.allow(ctx, pilotSight{Model: "m3"}); err == nil || d.agreed != homeSight {
		t.Error("agreed to", d.agreed, err)
	}
}

func TestPilotDriveStops(t *testing.T) {
	for name, one := range map[string]struct{ script, at string }{
		"while the model hangs":  {"HANG", drive.Thinking},
		"while a question waits": {`ask "which"`, drive.Ask},
		"while a yes is awaited": {"confirm \"send\"\npress enter at 5 5 \"send\"", drive.Confirm},
		"while a provider waits": {"MOVE m2", pilotAllow},
		"while it acts":          {`type "` + strings.Repeat("z", 400) + `"`, drive.Action},
		"while it looks":         {clickApp, drive.Looking},
	} {
		t.Run(name, func(t *testing.T) {
			var stopped time.Time
			var once sync.Once
			d, desk, _ := newFakeDrive(t, func(d *pilotDrive, e drive.Event) {
				if e.Kind == one.at {
					once.Do(func() {
						time.AfterFunc(30*time.Millisecond, func() { stopped = time.Now(); d.Stop() })
					})
				}
			}, one.script, one.script, one.script)
			_ = d.hands.Click(t.Context(), 1, 1, "left", 1)
			desk.onType = func(string) { time.Sleep(20 * time.Millisecond) }
			err := d.Do(t.Context(), "go")
			if !errors.Is(err, drive.ErrStopped) || time.Since(stopped) > time.Second {
				t.Fatal(err, time.Since(stopped))
			}
			before, _, app, _ := desk.state()
			time.Sleep(50 * time.Millisecond)
			if after, _, _, _ := desk.state(); after != before || !strings.HasSuffix(before, "release") || len(app) >= 400 {
				t.Error("after Stop:", before, after)
			}
			if d.Stop() || d.Say("x") || d.Answer(1, "x") || d.Approve(1, true) {
				t.Error("there is still a task")
			}
		})
	}
}

// The real link takes the start screen's choice into the first turn.
func TestPilotDriveRouted(t *testing.T) {
	g := newMindRig(t, `end 'done \"d\"'`, "")
	link := pilotRouted{g.pilotMind}
	if err := link.Prepare(t.Context()); err != nil || len(g.shown) != 1 || len(g.lines("claude.in")) != 0 {
		t.Fatal(err, g.shown)
	}
	var got []string
	err := link.Next(t.Context(), drive.Turn{Goal: "go", Frame: drive.Frame{PNG: []byte(mindPNG), Width: 5, Height: 6}, Results: []string{"hit"}}, func(s string) { got = append(got, s) })
	if in := strings.Join(g.lines("claude.in"), ""); err != nil || !slices.Equal(got, []string{`done "d"`}) || len(g.shown) != 1 || !strings.Contains(in, "5 by 6") || !strings.Contains(in, "hit") {
		t.Error(got, err, g.shown)
	}
}

func TestPilotDriveCommand(t *testing.T) {
	for args, want := range map[string]int{"--help": 0, "-h": 0, "help": 0, "--nope": 2, "--monitor": 2} {
		var out, errs bytes.Buffer
		if code := pilotCmd([]string{"drive", args}, &out, &errs); code != want || !strings.Contains(out.String()+errs.String(), "afk pilot drive [--monitor NAME]") {
			t.Error(args, code, out.String(), errs.String())
		}
	}
	for err, want := range map[error]string{
		drive.ErrStopped: "You stopped it.", drive.ErrTurns: "all the steps", drive.ErrTime: "all the time",
		errors.Join(drive.ErrStopped, drive.ErrStuck): "could not get any further", errors.New("odd\x1b"): "odd ",
		fmt.Errorf("look: %w", computer.ErrLocked): "The screen is locked.", fmt.Errorf("look: %w", computer.ErrAway): "is locked, or Windows is asking for an administrator's permission",
	} {
		if got := driveWhy(err); !strings.Contains(got, want) || strings.Contains(got, "\x1b") {
			t.Errorf("%v: %q", err, got)
		}
	}
}
