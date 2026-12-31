package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/computer"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
)

const (
	pilotAnswerWait = 2 * time.Minute  // no answer is a no
	pilotAllowWait  = 90 * time.Second // shorter than the loop waits for a model
	pilotStayWait   = 20 * time.Second // who turned to Pilot has begun a line by then
	pilotTypeRunes  = 16               // typed between two looks at the focus, in under 0.1 s
	pilotAliveEvery = 10 * time.Second // far shorter than the loop waits for it
	pilotOpensIn    = 3 * time.Second  // a launcher is there by then
	pilotOpenFor    = time.Minute      // it waits for its keys through a slow model's turn
	pilotQuiet      = time.Second      // who goes on after a yes or an empty line does so sooner
	pilotGoesOn     = 5 * time.Second  // the same after any other line but a no, which has pilotStayWait
	pilotFocusWait  = 3 * time.Second
	pilotMovedWait  = time.Second
	pilotFollows    = 2 * time.Second // what AFK's input opens is in a picture by then
	pilotReportWait = 30 * time.Millisecond

	// pilotAllow is an event that asks whether pictures may go to someone
	// new. Reply with Approve.
	pilotAllow = "allow"
)

// pilotDesk is a desktop to drive. What Focused returns compares with ==.
type pilotDesk interface {
	drive.Screen
	drive.Hands
	Focused(context.Context) (any, error)
	Refocus(context.Context, any) error
	SameList(a, b any) bool // or the window list was read anew between them
	DetectsLock() bool
	Close() error
}

type pilotComputer struct{ *computer.Computer }

func (c pilotComputer) Look(ctx context.Context) (drive.Frame, error) {
	f, err := c.Computer.Look(ctx)
	return drive.Frame(f), err
}

func (c pilotComputer) Focused(ctx context.Context) (any, error) {
	return pilotSame(c.Computer.Focused(ctx))
}

// pilotSame makes two answers about one window equal. Each is a pointer of its
// own, so only what they point to can be compared.
func pilotSame(w *computer.Window, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return *w, nil
}

func (c pilotComputer) Refocus(ctx context.Context, w any) error {
	window := w.(computer.Window)
	return c.Computer.Refocus(ctx, &window)
}

func (pilotComputer) SameList(a, b any) bool {
	return a.(computer.Window).SameList(b.(computer.Window))
}

// pilotLink is the model. Prepare picks who would get the pictures, which
// asks allow, and sends nothing.
type pilotLink interface {
	drive.Mind
	Prepare(context.Context) error
	Close()
}

type pilotRouted struct{ *pilotMind }

func newPilotRouted(ctx context.Context, c *core.Core, local bool, allow func(context.Context, pilotSight) error) pilotLink {
	return pilotRouted{newPilotMind(ctx, c, drive.Instructions, local, allow)}
}

func (m pilotRouted) Next(ctx context.Context, t drive.Turn, emit func(string)) error {
	return m.pilotMind.Next(ctx, pilotTurn{t.Goal, pilotFrame(t.Frame), t.Results}, emit)
}

func (m pilotRouted) Prepare(ctx context.Context) error {
	for !m.mu.TryLock() { // an older turn may still hold it
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer m.mu.Unlock()
	return m.choose(ctx)
}

var (
	errPilotFocus = errors.New("the keys were not sent, or not all of them, because the window that has the focus is not one you clicked in or saw with the focus; click the program you want first")
	errPilotAfter = fmt.Errorf("%w (it changed meanwhile)", errPilotFocus)
	errPilotAim   = errors.New("the program that the keys are for has closed or is not known; click the right one first")
	errPilotFloor = errors.New("the keys were not sent, or not all of them, because the person began to tell you something")
	errPilotLost  = errors.New("AFK lost track of the windows on this desktop and can no longer tell which one is its own. Type the next goal in Pilot's window to go on")
)

// pilotFloor is the one rule for when the person has the floor. AFK then does
// nothing on their desktop. They have it from when Pilot's window gets the
// keyboard, unless AFK brought that there, or a line begins. It ends when they
// leave the window, or some time after they finished a line, which depends on what
// it was. Before a line has anything of theirs it also ends by itself, after
// pilotStayWait.
type pilotFloor struct {
	here  bool      // Pilot's window has the keyboard
	aside bool      // it is the active one, but its terminal says that something else has the keyboard
	line  bool      // something of theirs is in the line
	until time.Time // how long they have the floor without that
	again bool      // they did something since they last finished a line
	holds int       // lines that are being acted on, wherever the keyboard is

	sounds int       // that are being heard or acted on, a reason of their own
	spoke  time.Time // they have the floor until then, after words that were used
}

func (f *pilotFloor) taken() bool {
	return f.holds > 0 || f.speech() || f.here && (f.line || time.Now().Before(f.until))
}

func (f *pilotFloor) speech() bool { return f.sounds > 0 || time.Now().Before(f.spoke) }

// keyboard says whether Pilot's window has it now, and whether AFK did that.
func (f *pilotFloor) keyboard(here, byAFK bool) {
	if here && !f.here && !byAFK {
		f.until, f.again = time.Now().Add(pilotStayWait), true
	}
	f.here = here
}

// pilotHands keeps the model's keys out of the window the person talks to
// Pilot in, and knows which window to give the focus back to. It is the
// drive.Front of the task: the loop decides when to wait and when to do that.
type pilotHands struct {
	pilotDesk
	mixed func() // the model's input may have reached Pilot's own window
	lost  func() // the window list was read anew
	turns func() // Pilot's window got or lost the keyboard

	windowed bool // launchers are windows like any other here, so there is nothing to guess
	told     bool // the terminal last said that it has the keyboard, guarded by mu

	asking  sync.Mutex // held from asking for the focus until note has the answer, or an old one could come last
	mu      sync.Mutex // never held while asking
	floor   pilotFloor
	moves   bool          // AFK is doing what can bring the focus to another window
	own     any           // Pilot's own window, nil if it isn't on this desktop
	program any           // the one that had the focus after the model's latest input or in a picture since
	driven  any           // the one that had the focus after AFK's latest input, nil for own. Only from this may a question take it
	acts    time.Time     // when that input ended. What has it in a picture soon after counts as well
	shown   any           // the one that has it in the latest picture, nil for own
	clicked any           // the one the model last clicked in or saw with the focus. Only this may get keys
	busy    chan struct{} // closed when the input being sent has been
	mark    uint64        // counts the times input may have reached own

	opened   time.Time // when the model last did what may open a launcher
	launcher time.Time // until when that counts as having opened one, which has the
	// keyboard although own counts as active. Only the terminal tells, and it says
	// the same when the person or a click went to another part of its window
}

// note remembers the window that has the focus. It reports whether that may
// get keys, and whether it is Pilot's own.
func (h *pilotHands) note(ctx context.Context) (w any, known, own bool, err error) {
	w, moved, err := h.front(ctx)
	defer h.asking.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	defer func(here bool) {
		if h.floor.here != here && h.turns != nil {
			go h.turns()
		}
	}(h.floor.here)
	if err != nil { // keys can go to a launcher, which is no window
		if h.launcher = (time.Time{}); h.own != nil && errors.Is(err, computer.ErrNoFocus) {
			h.floor.keyboard(false, false)
		}
		return nil, h.own == nil || errors.Is(err, computer.ErrNoFocus) && !h.windowed, false, err
	}
	if moved || h.own != nil && !h.SameList(w, h.own) {
		if h.lost != nil {
			go h.lost() // it stops the task, which waits for this action
		}
		return nil, false, false, errPilotLost
	}
	if own = h.own != nil && w == h.own; own {
		if !h.floor.aside {
			h.floor.keyboard(true, h.moves)
		}
		return w, time.Now().Before(h.launcher), true, nil
	}
	if h.launcher = (time.Time{}); h.own != nil {
		h.floor.aside = false
		h.floor.keyboard(false, false)
	}
	return w, h.own == nil || w == h.clicked, false, nil
}

// front is the window that has the focus. If the terminal says that it has the keyboard
// while another window is in front, Pilot moved to that one, as when its tab was pulled
// out on Windows. The terminal tells of a change a little late, so it is given time, and
// nobody else has to wait for that. front returns with asking locked, for note.
func (h *pilotHands) front(ctx context.Context) (w any, moved bool, err error) {
	for end := time.Now().Add(pilotMovedWait); ; time.Sleep(20 * time.Millisecond) {
		h.asking.Lock()
		w, err = h.Focused(ctx)
		h.mu.Lock()
		odd := err == nil && h.windowed && h.told && h.own != nil && w != h.own
		h.mu.Unlock()
		if !odd || ctx.Err() != nil {
			return w, false, err
		} else if time.Now().After(end) {
			return w, true, nil
		}
		h.asking.Unlock()
	}
}

// Look remembers which window has the focus in the picture.
func (h *pilotHands) Look(ctx context.Context) (drive.Frame, error) {
	before, _, _, _ := h.note(ctx)
	f, err := h.pilotDesk.Look(ctx)
	if err != nil {
		return f, err
	}
	after, _, own, err := h.note(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.shown = nil; !own {
		if before == after {
			h.shown = after
		}
		if h.program = h.shown; h.shown != nil && time.Since(h.acts) < pilotFollows {
			h.driven = h.shown // such as a dialog
		}
	}
	return f, pilotLost(err, nil)
}

// saw says that the model now gets the latest picture. The loop also looks for
// itself, after a yes, and what comes up then the model knows nothing of.
func (h *pilotHands) saw() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.shown != nil {
		h.clicked = h.shown
	}
}

// sending begins input that may reach Pilot's own window. The caller ends it
// with whether it may have.
func (h *pilotHands) sending(opens bool) (sent func(leaked bool)) {
	busy := make(chan struct{})
	h.mu.Lock()
	defer h.mu.Unlock()
	h.busy = busy
	if opens {
		h.opened = time.Now()
	}
	return func(leaked bool) {
		h.mu.Lock()
		if leaked {
			h.mark++
		}
		h.mu.Unlock()
		close(busy)
		if leaked && h.mixed != nil {
			h.mixed()
		}
	}
}

// click acts with a mouse button. The window that ends in may get keys. Which
// that is can't be known before, as the desktop doesn't tell where windows lie.
// In Pilot's own one it may have pasted something, so there it counts like keys.
func (h *pilotHands) click(ctx context.Context, do func() error) error {
	defer h.moving()()
	_, _, was, wasErr := h.note(ctx)
	sent := h.sending(true)
	err := do()
	w, _, own, focusErr := h.note(ctx)
	h.acted(w, own)
	h.mu.Lock()
	if err == nil && !own && focusErr == nil {
		h.clicked = w
	}
	if own && !was && (wasErr == nil || errors.Is(wasErr, computer.ErrNoFocus)) {
		h.launcher, h.opened = time.Time{}, time.Time{} // it clicked in Pilot's window
	}
	h.mu.Unlock()
	sent(own || focusErr != nil && !errors.Is(focusErr, computer.ErrNoFocus))
	return pilotLost(focusErr, err)
}

// moving marks input that can bring the focus to another window. If it comes to
// Pilot's meanwhile, that was AFK.
func (h *pilotHands) moving() (done func()) {
	set := func(moves bool) { h.mu.Lock(); defer h.mu.Unlock(); h.moves = moves }
	set(true)
	return func() { set(false) }
}

// acted remembers the window that has the focus after some input.
func (h *pilotHands) acted(w any, own bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.program = w; own {
		h.program = nil
	}
	h.driven, h.acts = h.program, time.Now()
}

func (h *pilotHands) Click(ctx context.Context, x, y int, button string, count int) error {
	return h.click(ctx, func() error { return h.pilotDesk.Click(ctx, x, y, button, count) })
}
func (h *pilotHands) Drag(ctx context.Context, x1, y1, x2, y2 int) error {
	return h.click(ctx, func() error { return h.pilotDesk.Drag(ctx, x1, y1, x2, y2) })
}

// pilotLost is err, unless focusErr says that the windows were lost.
func pilotLost(focusErr, err error) error {
	if errors.Is(focusErr, errPilotLost) {
		return focusErr
	}
	return err
}

// Press lets the desktop's own keys through from any window, or nothing could
// be opened by key while only Pilot's is there.
func (h *pilotHands) Press(ctx context.Context, chord string) error {
	defer h.moving()()
	err := h.keys(ctx, pilotDesktopKeys(chord), func() error { return h.pilotDesk.Press(ctx, chord) })
	if errors.Is(err, errPilotAfter) {
		return nil // all of it went out before the focus came here
	}
	return err
}

func pilotDesktopKeys(chord string) bool {
	return chord == "super" || strings.HasPrefix(chord, "super+")
}

// Type goes in pieces, so that it ends soon after the person turns to Pilot.
func (h *pilotHands) Type(ctx context.Context, text string) error {
	for rest := []rune(text); len(rest) > 0; {
		piece := rest[:min(len(rest), pilotTypeRunes)]
		rest = rest[len(piece):]
		if err := h.keys(ctx, false, func() error { return h.pilotDesk.Type(ctx, string(piece)) }); err != nil {
			return err
		} else if len(rest) == 0 {
			break
		} else if err := h.unheard(ctx); err != nil {
			return err
		}
	}
	return nil
}

// keys sends keys only where the model may type, except those for the desktop.
func (h *pilotHands) keys(ctx context.Context, desktop bool, send func() error) error {
	_, known, _, err := h.note(ctx)
	if err != nil && !errors.Is(err, computer.ErrNoFocus) {
		return err
	} else if !known && !desktop {
		return errPilotFocus
	} else if h.taken() { // in the middle of a text
		return errPilotFloor
	}
	sent := h.sending(desktop)
	err = send()
	w, known, own, focusErr := h.note(ctx)
	if own && known { // whether the launcher is still there is told a little late
		time.Sleep(pilotReportWait)
		w, known, own, focusErr = h.note(ctx)
	}
	h.acted(w, own)
	sent(own && !known || focusErr != nil && !errors.Is(focusErr, computer.ErrNoFocus))
	if err == nil && own && !known {
		return errPilotAfter
	}
	return pilotLost(focusErr, err)
}

// unheard waits in the middle of a text until a sound is over. That may have been a
// cough. It gives up in time for the loop not to take the hands for stuck.
func (h *pilotHands) unheard(ctx context.Context) error {
	for {
		h.mu.Lock()
		speech := h.floor.speech()
		h.mu.Unlock()
		if !speech {
			return ctx.Err()
		} else if end, ok := ctx.Deadline(); ok && time.Until(end) < pilotStayWait {
			return errPilotFloor
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (h *pilotHands) taken() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.floor.taken()
}

// Floor is part of drive.Front.
func (h *pilotHands) Floor(ctx context.Context) (taken, again bool) {
	h.mu.Lock()
	own := h.own
	h.mu.Unlock()
	if own != nil {
		_, _, _, _ = h.note(ctx)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.floor.taken(), h.floor.again
}

// give gives a window the focus. Nothing else moves it, and never while the
// person has the floor.
func (h *pilotHands) give(ctx context.Context, window any) error {
	if h.taken() {
		return errPilotFloor
	}
	defer h.moving()()
	err := h.Refocus(ctx, window)
	_, _, _, _ = h.note(ctx)
	if !errors.Is(err, computer.ErrWindowGone) {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.program == window {
		h.program = nil
	}
	if h.clicked == window {
		h.clicked = nil
	}
	return errPilotAim
}

// Return is part of drive.Front. Should it fail, keys are still refused while
// Pilot's window has the focus.
func (h *pilotHands) Return(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, pilotFocusWait)
	defer cancel()
	_, _, own, _ := h.note(ctx)
	h.mu.Lock()
	program, here := h.program, h.floor.here // or they are in another part of its window
	h.mu.Unlock()
	if own && here && program != nil {
		_ = h.give(ctx, program)
	}
}

// Invite is part of drive.Front. If any other window has the focus, the person
// went there themselves and may be writing. A later picture may show that window, and
// Return may have given it back, so neither makes it one that AFK drives.
func (h *pilotHands) Invite(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, pilotFocusWait)
	defer cancel()
	w, _, _, _ := h.note(ctx)
	h.mu.Lock()
	own, driven := h.own, w != nil && w == h.driven
	h.mu.Unlock()
	if own != nil && driven {
		_ = h.give(ctx, own)
	}
}

// Aim is part of drive.Front. Pilot's window has the focus here only
// when AFK itself brought it there, or it could not be given back.
func (h *pilotHands) Aim(ctx context.Context, chord string) (ready bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, pilotFocusWait)
	defer cancel()
	_, known, own, err := h.note(ctx)
	if known {
		return true, nil // also a launcher, which is no window
	}
	h.mu.Lock()
	program, here := h.clicked, h.floor.here
	h.mu.Unlock()
	switch {
	case err != nil:
		return false, err
	case own && program == nil && pilotDesktopKeys(chord):
		return true, nil // they may open the first one
	case !own || !here || program == nil:
		return false, errPilotAim
	}
	return false, h.give(ctx, program)
}

// pilotDrive joins the desktop, the loop and the model for one person. How
// they are heard and shown things is not its concern: a front end passes on
// what they say and gets events, from more than one goroutine.
type pilotDrive struct {
	hands *pilotHands
	link  pilotLink
	look  pilotSecond
	on    func(drive.Event)

	refuses func(chord string) string // why the model may not press that, or ""

	mu     sync.Mutex
	task   *drive.Session
	goals  int
	agreed pilotSight // who may get pictures
	second pilotSight // who may get them for the second look, besides that one
	why    error      // why the session itself stopped the task
	asked  int        // counts down, so that no id is one of the loop's
	open   int        // the open pilotAllow question
	reply  chan bool
}

// pilotIDs is more questions than one goal can have. The loop numbers them anew
// for each goal, and a late reply must not fit a question of the next one.
const pilotIDs = 1 << 16

// What a call to the model link carries to allow.
type (
	pilotPreparing struct{}
	pilotAlive     struct{}
)

// pilotSeen is the model link as the loop calls it.
type pilotSeen struct{ *pilotDrive }

func (d pilotSeen) Next(ctx context.Context, t drive.Turn, emit func(string)) error {
	d.hands.saw()
	ctx = context.WithValue(ctx, pilotAlive{}, emit)
	if d.look.Prepare(ctx) == nil { // else its looks fail, which asks
		d.look.Begin()
	}
	return d.link.Next(ctx, t, emit)
}

// Prepare says who would get the pictures. Going on after it agrees to that.
func (d *pilotDrive) Prepare(ctx context.Context) (pilotSight, error) {
	ctx = context.WithValue(ctx, pilotPreparing{}, true)
	err := d.link.Prepare(ctx)
	if err == nil {
		if err = d.look.Prepare(ctx); err != nil {
			err = fmt.Errorf("No model can take the second look at each step: %w", err)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.agreed, err
}

// allow is what the model link asks before pictures go to someone.
func (d *pilotDrive) allow(ctx context.Context, s pilotSight) error {
	return d.allowTo(ctx, s, &d.agreed, "")
}

// allowSecond is that for the second look. Who gets all pictures may also get
// them for this. Between the steps of a turn is no time to ask.
func (d *pilotDrive) allowSecond(ctx context.Context, s pilotSight) error {
	return d.allowTo(ctx, s, &d.second, "for the second look at each step, ")
}

func (d *pilotDrive) allowTo(ctx context.Context, s pilotSight, who *pilotSight, use string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	why := s.Why
	s.Why = ""
	d.mu.Lock()
	if ctx.Value(pilotPreparing{}) != nil {
		*who = s
	}
	if s == *who || use != "" && s == d.agreed {
		*who = s
		d.mu.Unlock()
		return nil
	}
	alive, _ := ctx.Value(pilotAlive{}).(func(string))
	if use != "" && alive == nil {
		d.mu.Unlock()
		return errPilotMoved
	}
	d.asked--
	id, reply := d.asked, make(chan bool, 1)
	d.open, d.reply = id, reply
	d.mu.Unlock()
	text := use + "send pictures of your screen to " + s.String()
	if why != "" {
		text += "\nWhy it changed: " + pilotPlain(why)
	}
	d.hands.Invite(ctx)
	d.on(drive.Event{Kind: pilotAllow, Text: text, ID: id})
	// The person's time to think is not the model's silence: an empty line does
	// nothing but show the loop that the model is there.
	if alive == nil {
		alive = func(string) {}
	}
	yes, end := false, time.After(pilotAllowWait)
	for waits := true; waits; {
		alive("")
		waits = false
		select {
		case yes = <-reply:
		case <-end:
			if taken, _ := d.hands.Floor(ctx); taken {
				end, waits = time.After(time.Second), true
			}
		case <-ctx.Done():
		case <-time.After(pilotAliveEvery):
			waits = true
		}
	}
	alive("")
	d.mu.Lock()
	d.open = 0
	err := ctx.Err()
	if err == nil && yes {
		*who = s
	} else if err == nil {
		err = errors.New("You did not allow pictures to go to " + s.String() + ".")
	}
	d.mu.Unlock()
	if err != nil && ctx.Err() == nil {
		d.fail(err)
	}
	return err
}

// fail stops the running task for a reason of the session's own.
func (d *pilotDrive) fail(why error) {
	d.mu.Lock()
	if d.why == nil {
		d.why = why
	}
	d.mu.Unlock()
	d.Stop()
}

func (s pilotSight) String() string {
	cost := map[string]string{"Plan": "uses your plan's allowance", "Gateway plan": "uses your gateway plan's allowance", "Local": "free"}[s.Cost]
	if cost == "" {
		cost = s.Cost
	}
	return fmt.Sprintf("%s with %s · %s · cost: %s", s.Harness, s.Model, s.Place, cost)
}

// Do carries out one goal. It returns nil when the model says it is done.
func (d *pilotDrive) Do(ctx context.Context, goal string) error {
	d.mu.Lock()
	d.goals++
	base := d.goals * pilotIDs
	task := drive.New(d.hands, d.hands, pilotSeen{d}, drive.Options{AnswerWait: pilotAnswerWait, CallWait: 2 * time.Minute, Check: d.look, Refuse: d.refuses}, func(e drive.Event) {
		if e.ID > 0 {
			e.ID += base
		}
		d.on(e)
	})
	d.task, d.why = task, nil
	d.hands.mu.Lock()
	d.hands.program, d.hands.driven = nil, nil
	d.hands.lost = func() { d.fail(errPilotLost) }
	d.hands.mu.Unlock()
	d.mu.Unlock()
	err := task.Run(ctx, goal)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.task = nil
	if d.why != nil {
		return d.why
	}
	return err
}

func (d *pilotDrive) running() *drive.Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.task
}

// Stop ends the running task at once. It reports whether there was one.
func (d *pilotDrive) Stop() bool {
	task := d.running()
	if task != nil {
		task.Stop()
	}
	return task != nil
}

// Say corrects the running task. It reports whether that took it.
func (d *pilotDrive) Say(text string) bool {
	task := d.running()
	return task != nil && task.Say(text)
}

// Answer replies to a drive.Ask event.
func (d *pilotDrive) Answer(id int, text string) bool {
	d.mu.Lock()
	task, base := d.task, d.goals*pilotIDs
	d.mu.Unlock()
	return task != nil && task.Answer(id-base, text)
}

// Approve replies to a drive.Confirm or pilotAllow event.
func (d *pilotDrive) Approve(id int, yes bool) bool {
	d.mu.Lock()
	task, base, open := d.task, d.goals*pilotIDs, d.open == id
	d.mu.Unlock()
	if id >= 0 || !open || task == nil {
		return id >= 0 && task != nil && task.Approve(id-base, yes)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.open != id {
		return false
	}
	d.open = 0
	d.reply <- yes
	return true
}

// Typed says that a key was typed in Pilot's window. begun is whether something
// of the person's is in it now, and not only what may be AFK's own keys.
func (d *pilotDrive) Typed(begun bool) { d.typed(begun, pilotStayWait, true) }

// Finished says that the person finished a line.
func (d *pilotDrive) Finished() { d.typed(false, pilotQuiet, false) }

func (d *pilotDrive) typed(begun bool, wait time.Duration, again bool) {
	d.hands.mu.Lock()
	defer d.hands.mu.Unlock()
	f := &d.hands.floor
	f.here, f.aside = true, false // or no key would have come
	f.line, f.until, f.again = begun, time.Now().Add(wait), again
}

// Sound gives the person the floor from the beginning of a sound until over is
// called. It changes nothing about a line, and a line nothing about it.
func (d *pilotDrive) Sound() (over func()) {
	add := func(n int, again bool) {
		d.hands.mu.Lock()
		defer d.hands.mu.Unlock()
		f := &d.hands.floor
		f.sounds, f.again = f.sounds+n, f.again || again
	}
	add(1, true)
	return sync.OnceFunc(func() { add(-1, false) })
}

// hearing reports whether somebody is being heard.
func (d *pilotDrive) hearing() bool {
	d.hands.mu.Lock()
	defer d.hands.mu.Unlock()
	return d.hands.floor.sounds > 0
}

// elsewhere reports whether Pilot's window is known not to have the keyboard.
func (h *pilotHands) elsewhere() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.own != nil && !h.floor.here
}

// Spoken says that what they said is being used. It is like a finished line.
func (d *pilotDrive) Spoken() {
	d.hands.mu.Lock()
	defer d.hands.mu.Unlock()
	d.hands.floor.spoke, d.hands.floor.again = time.Now().Add(pilotQuiet), false
}

// stay is how long they keep it after spoken words while Pilot's window has the keyboard.
func (d *pilotDrive) stay(wait time.Duration) {
	d.hands.mu.Lock()
	d.hands.floor.until = time.Now().Add(wait)
	d.hands.mu.Unlock()
}

// Hold gives the person the floor until release, while a line is acted on.
func (d *pilotDrive) Hold() (release func()) {
	add := func(n int) { d.hands.mu.Lock(); defer d.hands.mu.Unlock(); d.hands.floor.holds += n }
	add(1)
	return sync.OnceFunc(func() { add(-1) })
}

// Keyboard says whether the front end's window has the keyboard, if that can
// tell. A launcher takes it although some desktops go on calling the window
// behind it active. Only what comes right after the model may have opened one
// counts, and not for long: the person can also turn to another part of the
// same window.
func (d *pilotDrive) Keyboard(here bool) {
	d.hands.mu.Lock()
	defer d.hands.mu.Unlock()
	f := &d.hands.floor
	f.aside = !here && (f.here || f.aside) // elsewhere the window list tells
	f.keyboard(here, d.hands.moves)
	d.hands.launcher, d.hands.told = time.Time{}, here
	if !here && !d.hands.windowed && time.Since(d.hands.opened) < pilotOpensIn {
		d.hands.launcher = time.Now().Add(pilotOpenFor)
	}
}

// Heard marks the moment a typed line ended. Trusted then says whether it can
// only be the person's: no input of the model reached Pilot's window since.
func (d *pilotDrive) Heard() uint64 {
	d.hands.mu.Lock()
	defer d.hands.mu.Unlock()
	return d.hands.mark
}

func (d *pilotDrive) Trusted(mark uint64) bool {
	d.hands.mu.Lock()
	busy, own := d.hands.busy, d.hands.own
	d.hands.mu.Unlock()
	if busy != nil && own != nil {
		select {
		case <-busy:
		case <-time.After(3 * time.Second):
			return false
		}
	}
	return d.Heard() == mark
}

// Own takes the window that has the focus as the one the person talks to
// Pilot in. away means that they do so from outside this desktop.
func (d *pilotDrive) Own(ctx context.Context, away bool) error {
	w, err := d.hands.Focused(ctx)
	if err != nil && !(away && errors.Is(err, computer.ErrNoFocus)) {
		return fmt.Errorf("Pilot has to know which window is its own, to keep the model's keys out of it: %w", err)
	}
	d.hands.mu.Lock()
	defer d.hands.mu.Unlock()
	d.hands.program, d.hands.clicked, d.hands.launcher = nil, nil, time.Time{}
	d.hands.floor.here, d.hands.floor.aside = true, false
	if !away {
		d.hands.own = w
	}
	return nil
}
