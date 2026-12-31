package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/hotkey"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// fakeKeys is a desktop that gives keys.
type fakeKeys struct {
	mu   sync.Mutex
	used map[string]string // by whom
	bad  error             // it gives none
	slow bool              // it never answers
	log  []string
	lose chan error
	do   map[string]func()
}

func (f *fakeKeys) Lost() <-chan error { return f.lose }
func (f *fakeKeys) Close() error       { f.did("close"); return nil }
func (f *fakeKeys) did(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, s)
}
func (f *fakeKeys) seen() string { f.mu.Lock(); defer f.mu.Unlock(); return strings.Join(f.log, " ") }
func (f *fakeKeys) use(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.used = map[string]string{key: "exec files"}
}

var bothKeys = config.Pilot{StopKey: "shift+super+escape", TalkKey: "super+alt+v"}

func (f *fakeKeys) plan() drivePlan {
	f.lose, f.do = make(chan error, 1), map[string]func(){}
	return drivePlan{keys: bothKeys, desktop: driveDesktop{
		taken: func(ctx context.Context, k hotkey.Key) (string, error) {
			if f.slow {
				<-ctx.Done()
				return "", ctx.Err()
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.used[k.String()], f.bad
		},
		claim: func(_ context.Context, all ...hotkey.Action) (driveClaim, error) {
			for _, a := range all {
				f.did(a.Key.String() + "=" + strings.Join(a.Args, "_"))
				f.do[a.Key.String()] = a.Do
				if a.Locked != (a.Args[1] == "stop") {
					f.did("locked")
				}
			}
			return f, nil
		}}}
}

const stopClaim = "super+shift+escape=pilot_stop"

// However a session ends, the desktop has its keys back.
func TestPilotHotkeysGivenBack(t *testing.T) {
	for name, end := range map[string]func(g *driveRig, f *fakeKeys){
		"no":                         func(g *driveRig, _ *fakeKeys) { g.key("no\r") },
		"end":                        func(g *driveRig, _ *fakeKeys) { g.key("yes\r"); g.see("Goal ›"); g.key("end\r") },
		"ctrl+c":                     func(g *driveRig, _ *fakeKeys) { g.now("\x03") },
		"the terminal":               func(g *driveRig, _ *fakeKeys) { g.keys.Close() },
		"a signal":                   func(g *driveRig, _ *fakeKeys) { g.term.end() },
		"its key":                    func(g *driveRig, _ *fakeKeys) { g.press() },
		"its key, where AFK is told": func(_ *driveRig, f *fakeKeys) { f.do["super+shift+escape"]() },
	} {
		f := &fakeKeys{}
		g := newDriveRig(t, f.plan())
		if s := strings.Join(strings.Fields(g.see(driveStart)), " "); !strings.Contains(s, hotkeyLabel("super+shift+escape")+" stops AFK from anywhere.") || strings.Contains(s, "doesn't work") {
			t.Error(s)
		}
		end(g, f)
		if err := g.over(); err != nil || f.seen() != stopClaim+" close" {
			t.Error(name, err, f.seen())
		}
	}
	// An error on the first screen, and a panic.
	for _, panics := range []bool{false, true} {
		f := &fakeKeys{}
		p := f.plan()
		p.link = func(context.Context, func(context.Context, pilotSight) error) pilotLink { return badLink{panics} }
		p.look = func(context.Context, func(context.Context, pilotSight) error) pilotSecond { return &fakeLook{} }
		p.open = func(context.Context) (pilotDesk, error) { return newFakeDesk(), nil }
		p.listen = func(func(byte) byte) (io.Closer, error) { return io.NopCloser(nil), nil }
		in, keys := io.Pipe()
		term := &driveTerminal{out: io.Discard, left: func() int { return 0 }, size: func() (int, int) { return 80, 24 }}
		func() {
			defer func() { _ = recover() }()
			if err := term.run(t.Context(), in, p); err == nil {
				t.Error("no error")
			}
		}()
		keys.Close()
		if f.seen() != stopClaim+" close" {
			t.Error(panics, f.seen())
		}
	}
}

type badLink struct{ panics bool }

func (l badLink) Prepare(context.Context) error {
	if l.panics {
		panic("test")
	}
	return errors.New("no model")
}
func (badLink) Next(context.Context, drive.Turn, func(string)) error { return nil }
func (badLink) Close()                                               {}

func hotkeyLabel(s string) string { k, _ := hotkey.Parse(s); return k.Label() }

// A key that can't be had is told before the yes, and the session goes on.
func TestPilotHotkeysRefused(t *testing.T) {
	stop := hotkeyLabel("super+shift+escape")
	for name, c := range map[string]struct {
		f    *fakeKeys
		set  config.Pilot
		want string
	}{
		"in use":      {&fakeKeys{used: map[string]string{"super+shift+escape": "exec files"}}, bothKeys, "Stop: " + stop + " can't be AFK's. Your desktop already uses it for exec files. If that is your own shortcut for afk pilot stop, it still stops AFK. Otherwise only Ctrl+C in this window"},
		"unknown":     {&fakeKeys{bad: fmt.Errorf("%w: no", hotkey.ErrUnknown)}, bothKeys, stop + " doesn't work. AFK can't tell which keys this desktop uses: no. Only Ctrl+C"},
		"no answer":   {&fakeKeys{slow: true}, bothKeys, stop + " doesn't work. Your desktop didn't answer."},
		"not a key":   {&fakeKeys{}, config.Pilot{StopKey: "a\x1b"}, "Stop: a doesn't work. AFK doesn't know the key"},
		"none is set": {&fakeKeys{}, config.Pilot{}, "Stop: only Ctrl+C in this window, or typing stop, stops AFK."},
	} {
		p, began := c.f.plan(), time.Now()
		p.keys, p.note = c.set, "It wasn't saved."
		g := newDriveRig(t, p)
		if s := strings.Join(strings.Fields(g.see(driveStart)), " "); !strings.Contains(s, c.want) || !strings.Contains(s, "stops AFK. It wasn't saved.") && !strings.Contains(s, "stop, does. It wasn't saved.") || time.Since(began) > 2*time.Second {
			t.Error(name, time.Since(began), s)
		}
		g.key("yes\r")
		g.see("Goal ›")
		g.key("end\r")
		if err := g.over(); err != nil || c.f.seen() != "" {
			t.Error(name, err, c.f.seen())
		}
	}
}

// The person is told at once, and it stays in view, but no picture shows the change.
func TestPilotHotkeysLost(t *testing.T) {
	f := &fakeKeys{}
	p := f.plan()
	p.goal = "go"
	g := newDriveRig(t, p, `ask "which"`)
	g.see(driveStart)
	g.key("yes\r")
	g.see("AFK asks: which")
	f.lose <- errors.New("a reload")
	for f.seen() != stopClaim+" close "+stopClaim {
		time.Sleep(time.Millisecond)
	}
	f.use("super+shift+escape")
	g.term.mu.Lock()
	g.term.still = true
	g.term.mu.Unlock()
	f.lose <- errors.New("another reload")
	time.Sleep(300 * time.Millisecond)
	gone := hotkeyLabel("super+shift+escape") + " is no longer AFK's."
	if s := g.screen(); strings.Contains(s, "no longer") {
		t.Error("a picture would show it", s)
	}
	g.term.redraw(func() { g.term.still = false })
	g.see(gone, "exec files", "AFK asks: which")
	size := func(w, h int) {
		g.mu.Lock()
		g.w, g.h = w, h
		g.mu.Unlock()
		g.term.redraw(func() {})
	}
	size(60, 8) // where the question doesn't fit any more
	if s := g.see(gone, "does not fit in this window"); strings.Contains(s, "which") {
		t.Error(s)
	}
	size(90, 24)
	g.key("this\r")
	g.see(gone, "AFK says it is done")
	g.key("end\r")
	if err := g.over(); err != nil || f.seen() != stopClaim+" close "+stopClaim+" close" {
		t.Error(err, f.seen())
	}
}

// What is lost before the yes is not still promised below the warning. A Stop key that the
// session never had is not lost, and what is said aloud on loudspeakers names no key.
func TestPilotHotkeysLostEarly(t *testing.T) {
	stop, talk := hotkeyLabel("super+shift+escape"), hotkeyLabel("super+alt+v")
	for _, had := range []bool{true, false} {
		f := &fakeKeys{}
		p := f.plan()
		if p.keys = (config.Pilot{}); !had {
			f.use("super+shift+escape")
		}
		g := newDriveRig(t, p)
		g.see(driveStart)
		release := g.term.holds(t.Context(), newDriveKeys(p.desktop, bothKeys, nil, nil), true)
		if s := strings.Join(strings.Fields(g.screen()), " "); strings.Contains(s, stop+" stops AFK from anywhere") != had || !strings.Contains(s, talk+" turns the microphone") {
			t.Error(had, s)
		}
		f.mu.Lock()
		f.used = map[string]string{"super+shift+escape": "exec files", map[bool]string{false: "super+alt+v"}[had]: "exec files"}
		f.mu.Unlock()
		f.lose <- errors.New("a reload")
		s := strings.Join(strings.Fields(g.see(map[bool]string{true: stop + " is no longer AFK's", false: talk + " no longer turns"}[had])), " ")
		g.term.mu.Lock()
		warned := g.term.warned
		g.term.mu.Unlock()
		if strings.Contains(s, "from anywhere") || !strings.Contains(s, "Stop: "+stop+" can't be AFK's.") || strings.Contains(s, stop+" is no longer AFK's") != had || warned != had {
			t.Error(had, warned, s)
		}
		if had { // and is back before the yes
			f.use("")
			f.lose <- errors.New("another reload")
			g.see(stop + " stops AFK from anywhere")
			if g.term.redraw(func() { warned = g.term.warns || g.term.warned }); warned {
				t.Error("it would still say that the key is lost")
			}
		}
		release()
		g.key("no\r")
		if err := g.over(); err != nil {
			t.Error(err)
		}
	}
	if strings.Contains(showLoud, "key") || !strings.Contains(showLoud, "type stop") {
		t.Error(showLoud)
	}
}

// No spelling gets the model to a key of the person's, not even with a yes.
func TestPilotHotkeysModel(t *testing.T) {
	f := &fakeKeys{}
	p := f.plan()
	p.goal = "go"
	g := newDriveRig(t, p, clickApp+"\npress shift+super+esc \"go on\"", "confirm \"go on\"\npress alt+super+V \"go on\"")
	g.see(driveStart)
	g.key("yes\r")
	s := g.see("AFK says it is done")
	log, _, _, _ := g.desk.state()
	turns := g.link.seen()
	if strings.Contains(s, "Presses") || strings.Contains(log, "press") || len(turns) != 3 || !strings.Contains(strings.Join(turns[1].Results, ""), "person's own") || !strings.Contains(strings.Join(turns[2].Results, ""), "person's own") {
		t.Error(log, turns)
	}
	if strings.Contains(strings.Join(g.frames(), ""), "wants your yes") {
		t.Error("it asked")
	}
	g.keys.Close()
	_ = g.over()
}

// The claim can change what is known of a key while the model asks for one.
func TestPilotHotkeysRace(t *testing.T) {
	f := &fakeKeys{}
	k := newDriveKeys(f.plan().desktop, bothKeys, func() {}, func() {})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			k.claim(t.Context(), true)
		}
	}()
	for range 100 {
		if k.refuses("super+shift+escape") == "" {
			t.Error("the model may press it")
		}
	}
	<-done
}

func TestPilotHotkeysTalk(t *testing.T) {
	f := &fakeKeys{}
	plan := f.plan()
	plan.goal, f.lose = "go", nil // a channel from outside would stop the test's clock
	talkRun(t, "", plan, []string{clickApp, talkSend}, func(g *driveRig, s *soundTest) {
		if all := strings.Join(strings.Fields(strings.Join(g.frames(), " ")), " "); !strings.Contains(all, hotkeyLabel("super+alt+v")+" turns the microphone on and off.") || !strings.Contains(f.seen(), "super+alt+v=pilot_mute") {
			t.Error(f.seen(), all)
		}
		g.see("yes for this: send")
		press := func(answer byte, see string) {
			t.Helper()
			if got := g.asked(pilotMutes); got != answer {
				t.Error("answered", got)
			}
			g.see(see)
		}
		s.got()
		time.Sleep(driveRead)
		g.now("ye")
		press(pilotMutes, "Microphone: muted.")
		press(pilotMutes, "Microphone: muted.") // held down
		if _, said := s.got(); said != sayMicOff {
			t.Errorf("said %q", said)
		}
		press(pilotMutes, "Microphone: listening.")
		if _, said := s.got(); said != sayMicOn {
			t.Errorf("said %q", said)
		}
		f.do["super+alt+v"]()
		g.see("Microphone: muted.", "yes for this: send", "ye_") // which has no answer yet
		time.Sleep(2 * time.Second)
		g.term.talk(time.Now().Add(-time.Second)) // comes through late, so it must not turn it on
		synctest.Wait()
		g.see("Microphone: muted.")
		g.now("s\r")
		g.see("AFK says it is done")
	})
	talkRun(t, "a word is cut off", plan, []string{clickApp, "HOLD"}, func(g *driveRig, s *soundTest) {
		g.thinking()
		s.got()
		s.emit(voice.Event{Onset: true})
		g.asked(pilotMutes)
		g.see("You stopped it", "Microphone: muted.")
		if _, said := s.got(); !strings.HasPrefix(said, sayMissed) || !strings.HasSuffix(said, sayMicOff) {
			t.Errorf("said %q", said)
		}
	})
	lost := &fakeKeys{}
	plan = lost.plan()
	plan.goal, lost.lose = "go", nil
	claims := plan.desktop.claim
	plan.desktop.claim = func(ctx context.Context, all ...hotkey.Action) (driveClaim, error) {
		if lost.lose != nil {
			return nil, errors.New("gone")
		}
		lost.lose = make(chan error, 1) // inside of the test's clock
		return claims(ctx, all...)
	}
	talkRun(t, "lost", plan, []string{clickApp, "HOLD"}, func(g *driveRig, s *soundTest) {
		g.thinking()
		s.got()
		s.emit(voice.Event{Onset: true}) // somebody talks, so it waits
		lost.lose <- errors.New("a reload")
		synctest.Wait()
		s.driveVoice.mu.Lock()
		s.driveVoice.hush() // which drops all but this
		s.driveVoice.unlock()
		s.emit(voice.Event{Dropped: true})
		g.see("no longer stops AFK", "AFK works on: go")
		if _, said := s.got(); strings.Count(said, sayKeyLost) != 1 {
			t.Errorf("said %q", said)
		}
	})
	talkRun(t, "closing", drivePlan{}, nil, func(g *driveRig, s *soundTest) {
		s.slow = 5 * time.Second
		g.asked(pilotMutes)
		g.see("still on, but closing")
		time.Sleep(2 * time.Second)
		g.asked(pilotMutes) // to be sure
		time.Sleep(10 * time.Second)
		g.see("Microphone: muted.")
	})
	order := &fakeKeys{}
	plan = order.plan()
	order.lose = nil
	talkRun(t, "end", plan, nil, func(g *driveRig, s *soundTest) {
		s.slow = time.Second
		g.key("end\r")
		time.Sleep(500 * time.Millisecond)
		if strings.Contains(order.seen(), "close") || g.asked(pilotStops) != pilotStops {
			t.Error("no Stop key while the microphone was open", order.seen())
		}
		time.Sleep(time.Second)
		if !strings.HasSuffix(order.seen(), " close") {
			t.Error("the keys were kept", order.seen())
		}
	})
	talkRun(t, "hangs", drivePlan{}, nil, func(g *driveRig, s *soundTest) {
		s.hangs.Store(true)
		g.asked(pilotMutes)
		g.see("Microphone: may still be on.")
		time.Sleep(2 * time.Second)
		g.asked(pilotMutes)
		if _, said := s.got(); strings.Contains(said, sayMicOff) || strings.Contains(said, sayMicOn) {
			t.Errorf("said %q", said)
		}
	})
	soundRun(t, "before the yes", func(s *soundTest) {
		plan := drivePlan{sound: func(ctx context.Context) *pilotSound { s.sound = s.parts.find(ctx); return s.sound }}
		g := newDriveRig(s.t, plan)
		g.see(driveStart)
		for _, want := range []string{"Microphone: muted.", "Type yes"} {
			g.asked(pilotMutes)
			g.see(want)
			time.Sleep(2 * time.Second)
		}
		if g.key("no\r"); g.over() != nil || len(s.opened) != 0 {
			t.Error("opened", s.opened)
		}
	})
	g := newDriveRig(t, drivePlan{})
	if g.see(driveStart); g.asked(pilotMutes) != pilotDeaf || g.asked(7) != 0 {
		t.Error("it did something without a microphone, or for an unknown byte")
	}
	g.keys.Close()
	_ = g.over()
}
