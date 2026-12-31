package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/computer"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/hotkey"
)

const (
	driveClaimWait = 1600 * time.Millisecond // package hotkey may take 0.3 s more to undo a claim

	// What another afk sends to a session, and what comes back once that is done.
	pilotStops, pilotMutes, pilotDeaf = 1, 2, 3 // the last says that it has no microphone

	pilotMuteWait = 500 * time.Millisecond // less than afk pilot stop waits for its turn
)

var (
	errPilotNone    = errors.New("you have no afk pilot drive running")
	errPilotDeaf    = errors.New("this session doesn't listen, so there is no microphone to turn on or off")
	errPilotUnmuted = errors.New("Pilot did not answer, so it is not known whether the microphone is on. Look at Pilot's window")
)

// pilotAsked does what a byte from another afk asks for, and gives the answer or 0.
// An unknown one does nothing. A stop waits for nothing that hangs.
func pilotAsked(stop func(), mute func(time.Time) bool) func(byte) byte {
	return func(b byte) byte {
		switch b {
		case pilotStops:
			stop()
			return pilotStops
		case pilotMutes:
			at, done := time.Now(), make(chan byte, 1)
			go func() { done <- map[bool]byte{true: pilotMutes, false: pilotDeaf}[mute(at)] }()
			select {
			case answer := <-done:
				return answer
			case <-time.After(pilotMuteWait):
			}
		}
		return 0
	}
}

func mutePilot() error {
	switch answer, err := askPilot(pilotMutes); {
	case errors.Is(err, errPilotNone):
		return err
	case err != nil:
		return errPilotUnmuted
	case answer == pilotDeaf:
		return errPilotDeaf
	}
	return nil
}

// driveClaim is a *hotkey.Claimed. Tests have their own.
type driveClaim interface {
	Close() error
	Lost() <-chan error
}

// driveDesktop is whom a session asks for keys. Without claim it asks nobody.
type driveDesktop struct {
	taken func(context.Context, hotkey.Key) (string, error)
	claim func(context.Context, ...hotkey.Action) (driveClaim, error)
}

var pilotDesktop = driveDesktop{hotkey.Taken, func(ctx context.Context, all ...hotkey.Action) (driveClaim, error) {
	c, err := hotkey.Claim(ctx, all...)
	if err != nil {
		return nil, err // a nil *Claimed would be a driveClaim
	}
	return c, nil
}}

// driveKey is a key of the settings, and why the session doesn't have it.
type driveKey struct {
	hotkey.Action
	set, why string
	had      bool // the session has had it
}

func (k driveKey) label() string {
	if k.Key.Name == "" { // it can't be read
		return pilotPlain(k.set)
	}
	return k.Key.Label()
}

// driveKeys are the keys that work whatever window has the focus.
type driveKeys struct {
	desktop    driveDesktop
	stop, talk driveKey
	claimed    driveClaim
}

func newDriveKeys(d driveDesktop, set config.Pilot, stop, mute func()) *driveKeys {
	k := &driveKeys{desktop: d, stop: driveKey{set: set.StopKey}, talk: driveKey{set: set.TalkKey}}
	k.stop.Args, k.stop.Do, k.stop.Locked = []string{"pilot", "stop"}, stop, true
	k.talk.Args, k.talk.Do = []string{"pilot", "mute"}, mute
	for _, one := range []*driveKey{&k.stop, &k.talk} {
		if key, err := hotkey.Parse(one.set); err == nil {
			one.Key = key
		} else if one.set != "" {
			one.why = nativeSentence(err)
		}
	}
	if k.talk.Key == k.stop.Key && k.talk.Key.Name != "" {
		k.talk.Key, k.talk.why = hotkey.Key{}, "It is the key that stops AFK. Choose another in the settings."
	}
	return k
}

// refuses says why the model can't press chord, or "". The keys are the person's, also
// while the desktop doesn't give them to AFK.
func (k *driveKeys) refuses(chord string) string {
	for _, one := range []*driveKey{&k.stop, &k.talk} { // no copy, as why may be written meanwhile
		if one.Key.Name != "" && computer.Same(chord, one.Key.String()) {
			return "these keys are the person's own, to stop AFK or its microphone. Never press them"
		}
	}
	return ""
}

// claim asks the desktop for the keys, for the talk key only if it hears. All go into one
// claim, as another would replace it. So a key that is in use is left out before.
func (k *driveKeys) claim(ctx context.Context, hears bool) {
	if k.claimed = nil; k.desktop.claim == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, driveClaimWait)
	defer cancel()
	var free []*driveKey
	var actions []hotkey.Action
	for _, one := range []*driveKey{&k.stop, &k.talk} {
		if one.Key.Name == "" || one == &k.talk && !hears {
			continue
		}
		by, err := k.desktop.taken(ctx, one.Key)
		switch one.why = ""; {
		case err != nil:
			one.why = keyWhy(err)
		case by != "":
			one.why = "Your desktop already uses it for " + strings.TrimSuffix(by, ".") + "."
			if one == &k.stop {
				one.why += driveOwnShortcut
			}
		default:
			free, actions = append(free, one), append(actions, one.Action)
		}
	}
	if len(free) == 0 {
		return
	}
	claimed, err := k.desktop.claim(ctx, actions...)
	if err != nil {
		for _, one := range free {
			one.why = keyWhy(err)
		}
		return
	}
	k.claimed = claimed
	for _, one := range free {
		one.had = true
	}
}

func keyWhy(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return "Your desktop didn't answer."
	}
	return nativeSentence(err)
}

// Older guides had people make this shortcut themselves.
const driveOwnShortcut = " If that is your own shortcut for afk pilot stop, it still stops AFK."

// driveTerms stands for the terms on the first screen, as they can change while it is open.
const driveTerms = "\x00"

// terms are for the first screen.
func (k *driveKeys) terms(hears bool) string {
	text := "Stop: only Ctrl+C in this window, or typing stop, stops AFK."
	if strings.HasSuffix(k.stop.why, driveOwnShortcut) {
		text = "Stop: " + k.stop.label() + " can't be AFK's. " + k.stop.why + " Otherwise only Ctrl+C in this window, or typing stop, does."
	} else if k.stop.why != "" {
		text = "Stop: " + k.stop.label() + " doesn't work. " + k.stop.why + " Only Ctrl+C in this window, or typing stop, stops AFK."
	} else if k.claimed != nil && k.stop.set != "" {
		text = "Stop: " + k.stop.label() + " stops AFK from anywhere. In this window, Ctrl+C or typing stop does too."
	}
	if hears && k.talk.why != "" {
		text += "\n" + k.talk.label() + " doesn't work. " + k.talk.why + " Use Ctrl+T in this window."
	} else if hears && k.claimed != nil && k.talk.set != "" {
		text += " " + k.talk.label() + " turns the microphone on and off."
	}
	return text
}

// lost says which keys the session had and has no more, "" if there are none.
func (k *driveKeys) lost(hears bool) string {
	var all []string
	if k.stop.had && k.stop.why != "" {
		gone := " no longer stops AFK. "
		if strings.HasSuffix(k.stop.why, driveOwnShortcut) {
			gone = " is no longer AFK's. "
		}
		all = append(all, k.stop.label()+gone+k.stop.why+" Ctrl+C in this window works.")
	}
	if hears && k.talk.had && k.talk.why != "" {
		all = append(all, k.talk.label()+" no longer turns the microphone on and off. "+k.talk.why+" Use Ctrl+T in this window.")
	}
	return strings.Join(all, "\n")
}

// holds claims the keys until release is called. If they are lost, it tries once more, as
// perhaps only one of them is in use now.
func (t *driveTerminal) holds(ctx context.Context, k *driveKeys, hears bool) (release func()) {
	k.claim(ctx, hears)
	t.redraw(func() { t.terms = k.terms(hears) })
	ctx, stop := context.WithCancel(ctx)
	over := make(chan struct{})
	first := k.claimed
	go func() {
		defer close(over)
		for first != nil {
			select {
			case <-first.Lost():
				_ = first.Close()
				k.claim(ctx, hears)
				first = k.claimed
				t.redraw(func() {
					t.terms = k.terms(hears)
					t.alert = k.lost(hears)
					if gone := k.stop.had && k.stop.why != ""; gone != t.warned { // or it is back
						t.warns, t.warned = gone, gone
					}
				})
				t.listen()
			case <-ctx.Done():
				return
			}
		}
	}()
	return func() {
		stop()
		<-over
		if k.claimed != nil {
			t.kept = k.claimed.Close()
		}
	}
}

// toggles is a press of a key to mute, at that time. It reports whether the microphone is
// to be turned on. A press soon after another, as from a key held down, only turns it off,
// and so does one before it was on or while it still closes. The caller holds mu.
func (t *driveTerminal) toggles(at time.Time) (on bool) {
	held := at.Sub(t.press) < driveHeld
	if t.press = at; t.sound == nil || !t.sound.Hears() {
		return false
	}
	s := t.sound.State()
	closes := s.State != pilotMicMuted && s.State != pilotMicOff && s.State != pilotMicUnsure
	if t.opens = s.Muted && !closes && !t.opens && !held; !t.opens {
		t.sound.SetMuted(true)
	}
	return t.opens
}

// talk is the Talk key, or any program of this person that runs afk pilot mute. It is no
// answer to anything. The person may not see this window, so AFK also says what it did.
func (t *driveTerminal) talk(at time.Time) (hears bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sound == nil || !t.sound.Hears() {
		return false
	}
	if time.Since(at) >= pilotMuteWait { // they were told that it didn't work, so it only mutes
		t.press = at
	}
	before := t.sound.State().Muted
	if t.toggles(at) {
		t.sound.SetMuted(false)
		t.opens = false
	}
	t.tells = t.agreed && (t.tells || t.sound.State().Muted != before)
	t.draw()
	return true
}

// listen wakes listens.
func (t *driveTerminal) listen() {
	select {
	case t.heard <- struct{}{}:
	default:
	}
}

// told is what to say of the microphone after the Talk key, once it is on or off. The
// caller holds mu.
func (t *driveTerminal) told() string {
	if !t.tells {
		return ""
	}
	switch s := t.sound.State(); {
	case s.State == pilotMicMuted:
		t.tells = false
		return sayMicOff
	case s.State == pilotMicListening && !s.Muted:
		t.tells = false
		return sayMicOn
	}
	return ""
}

// Aside has AFK say text after what it has to say for itself. It isn't shown.
func (v *driveVoice) Aside(text string) {
	v.mu.Lock()
	defer v.unlock()
	v.own = strings.TrimSpace(v.own + " " + text)
}

// Warn has AFK say text before all else. Nothing that comes up meanwhile drops it.
func (v *driveVoice) Warn(text string) {
	v.mu.Lock()
	defer v.unlock()
	v.warn = text
}
