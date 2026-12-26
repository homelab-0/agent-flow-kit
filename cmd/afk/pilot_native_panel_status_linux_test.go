package main

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

const (
	micMuting     = "Muting. The microphone is still closing."
	micRestarting = "The microphone is restarting. Wait before you speak."
	micClosing    = "The microphone is closing."
	micClosed     = "The microphone is closed."
	micOpening    = "The microphone is opening."
)

var (
	micIsOff  = nativeMic{}
	micStarts = nativeMic{State: nativeMicStarting}
	micIsOn   = nativeMic{State: nativeMicOn, Level: 0.5}
	micStops  = nativeMic{State: nativeMicStopping}
)

// The panel says that it listens only while a recorder does that nothing has cut off, and
// says Muted only once none runs.
func TestPilotNativePanelMicStates(t *testing.T) {
	type step struct {
		do   []any // words, and what the listener reports, without a pause
		want companion.View
	}
	restarting := companion.View{State: "Starting", Detail: micRestarting}
	reopening := companion.View{State: "Starting", Detail: micOpening, Muted: true}
	opening := companion.View{State: "Starting", Detail: micOpening}
	for name, tc := range map[string]struct {
		state string
		steps []step
	}{
		"taken back at once": {"Listening", []step{
			{[]any{"mute", "unmute"}, companion.View{State: "Starting", Detail: micRestarting, Level: 0.5}},
			{[]any{micIsOn}, companion.View{State: "Starting", Detail: micRestarting, Level: 0.5}}, // a late level
			{[]any{micStops}, restarting},
			{[]any{micIsOff}, reopening},
			{[]any{micStarts}, opening},
			{[]any{micIsOn}, companion.View{State: "Listening", Level: 0.5}},
		}},
		"taken back while it closes": {"Hearing", []step{
			{[]any{"mute"}, companion.View{State: "Hearing", Detail: micMuting, Level: 0.5}},
			{[]any{micStops}, companion.View{State: "Hearing", Detail: micMuting}},
			{[]any{"unmute"}, restarting},
			{[]any{"mute"}, companion.View{State: "Hearing", Detail: micMuting}},
			{[]any{micIsOff}, companion.View{State: "Hearing", Muted: true}},
		}},
		"taken back while it starts": {"Listening", []step{
			{[]any{"mute", micIsOff, "unmute"}, reopening},
			{[]any{micStarts}, opening},
			{[]any{"mute", "unmute"}, opening},
			{[]any{micStops}, restarting},
			{[]any{micIsOff}, reopening},
		}},
		"during work": {"Working", []step{
			{[]any{"mute", "unmute", micStops}, companion.View{State: "Working", Working: true, Detail: micRestarting}},
			{[]any{micIsOff, micStarts, micIsOn}, companion.View{State: "Working", Working: true, Level: 0.5}},
			{[]any{micStops}, companion.View{State: "Working", Working: true, Detail: micClosing}},
		}},
		"of its own accord": {"Listening", []step{
			{[]any{micStops}, companion.View{State: "Interrupted", Detail: micClosing}},
			{[]any{micIsOff}, companion.View{State: "Listening", Detail: micClosed, Muted: true}},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				s := r.listen()
				s.Publish(live.Status{State: tc.state})
				for _, step := range tc.steps {
					for _, do := range step.do {
						switch do := do.(type) {
						case string:
							r.press(do)
						case nativeMic:
							s.Mic(do)
						}
					}
					r.shown(step.want)
				}
				r.sane()
			})
		})
	}
}

// A slow Stop holds up a Mute and an Unmute. A recorder that starts meanwhile is cut off
// by them too, so it is not the one that Unmute was pressed for.
func TestPilotNativePanelRestartBehindStop(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		s, hang := r.start(), make(chan struct{})
		free := sync.OnceFunc(func() { close(hang) })
		defer free()
		s.Bind(func() { <-hang }, func(m bool) { s.calls = append(s.calls, strconv.FormatBool(m)) })
		s.Open(headset)
		r.press("stop")
		synctest.Wait()
		r.press("mute")
		r.press("unmute")
		s.Mic(micStarts)
		r.shown(companion.View{State: "Starting", Detail: micOpening})
		free()
		if synctest.Wait(); strings.Join(s.calls, " ") != "true false" {
			t.Fatalf("called %q", s.calls)
		}
		s.Mic(micStops)
		r.shown(companion.View{State: "Starting", Detail: micRestarting})
		s.Mic(micIsOff)
		r.shown(companion.View{State: "Starting", Detail: micOpening, Muted: true})
	})
}

// A Mute that is pressed while a Stop still waits its turn is not lost, and comes after it.
func TestPilotNativePanelMuteBehindStop(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		s, f, hang := r.start(), standIn(nil), make(chan struct{})
		free := sync.OnceFunc(func() { close(hang) })
		defer free()
		f.in, f.show = s.in, s.Mic
		f.lookup = func(context.Context) (voice.Input, error) { s.Open(headset); return headset, nil }
		s.Bind(func() { f.Stop(); <-hang }, func(m bool) { f.note("mute " + strconv.FormatBool(m)); f.SetMuted(m) })
		go func() { s.end <- f.Run(s.ctx) }()
		r.shown(companion.View{State: "Starting", Detail: micOpening})
		recorder := f.newest()
		recorder.emit(voice.Event{Level: 0.5})
		r.press("stop")
		synctest.Wait()
		r.press("stop") // now both wait for the first one
		r.press("mute")
		r.shown(companion.View{State: "Listening", Detail: micMuting, Level: 0.5})
		if recorder.ctx.Err() != nil {
			t.Fatal("cut off during a Stop")
		}
		free()
		r.shown(companion.View{State: "Listening", Muted: true})
		if log := f.logged(); log != "record, stop, stop, mute true" || recorder.ctx.Err() == nil {
			t.Fatalf("called %s", log)
		}
	})
}

// What Stop and Mute do is settled once the microphone may be open.
func TestPilotNativePanelBindsOnce(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		s := r.listen()
		s.Bind(func() { t.Error("another Stop") }, func(bool) { t.Error("another Mute") })
		r.press("stop")
		r.press("mute")
		r.press("unmute")
		if synctest.Wait(); strings.Join(s.calls, ", ") != "stop, mute true, mute false" {
			t.Fatalf("called %q", s.calls)
		}
	})
}

// The real listener, with a recorder that takes long to exit, and then a slow lookup.
func TestPilotNativePanelLateRecorder(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		s := r.start()
		s.linger.Store(true)
		f, found := standIn(nil), make(chan struct{})
		f.in, f.show, f.linger = s.in, s.Mic, true
		defer func() { // also after a failure
			for _, run := range f.runs {
				select {
				case run.end <- context.Canceled:
				default:
				}
			}
		}()
		f.lookup = func(ctx context.Context) (voice.Input, error) {
			select {
			case <-found:
			case <-ctx.Done():
				return voice.Input{}, ctx.Err()
			}
			if !s.Open(headset) {
				return voice.Input{}, errNativeMicChanged
			}
			return headset, nil
		}
		s.Bind(f.Stop, f.SetMuted)
		go func() { s.end <- f.Run(s.ctx) }()
		record := func() *nativeRecording {
			t.Helper()
			found <- struct{}{}
			r.shown(companion.View{State: "Starting", Detail: micOpening})
			return f.newest()
		}
		old := record()
		old.emit(voice.Event{Level: 0.5})
		r.shown(companion.View{State: "Listening", Level: 0.5})
		r.press("mute")
		r.press("unmute")
		time.Sleep(2 * time.Second)
		r.shown(companion.View{State: "Starting", Detail: micRestarting})
		f.logged()
		old.emit(soundStarts)
		old.emit(voice.Event{Final: "search for keyboards"})
		if log := f.logged(); log != "" {
			t.Fatalf("the old recorder still counts: %s", log)
		}
		r.shown(companion.View{State: "Starting", Detail: micRestarting})
		old.end <- context.Canceled
		reopening := companion.View{State: "Starting", Detail: micOpening, Muted: true}
		r.shown(reopening)

		// The button still says Unmute, and no press of that stands for Mute. The word mute
		// would cut off the lookup.
		r.press("unmute")
		r.shown(reopening)
		r.press("mute")
		r.shown(companion.View{State: "Listening", Muted: true})
		select {
		case found <- struct{}{}:
			t.Fatal("looks for the microphone while muted")
		default:
		}
		r.press("unmute")
		r.shown(reopening)
		next := record()
		next.emit(voice.Event{Level: 0.25})
		if r.shown(companion.View{State: "Listening", Level: 0.25}); next == old {
			t.Fatal("no new recorder")
		}
		r.press("stop")
		if synctest.Wait(); f.logged() != "record, stop" {
			t.Fatal("Stop did not reach the session")
		}
		r.press("end")
		if v := r.shows("Interrupted", "Ended.", "still closing"); v.Muted {
			t.Fatalf("muted while a recorder runs: %+v", v)
		}
		next.end <- context.Canceled
		r.shows("Ready", "Ended.\nMic off.")
		for _, v := range r.seen {
			if v.Active && (v.State == "Listening" || v.State == "Hearing") && !v.Muted && v.Level == 0 && v.Detail == "" {
				t.Errorf("claims to listen: %+v", v)
			}
		}
		r.sane()
	})
}

// What ended the permission before or during the key test is what the panel says, whoever
// notices it first. But what the person pressed before that stays the reason.
func TestPilotNativePanelPromptReason(t *testing.T) {
	const (
		slept  = "The computer slept, so the session ended."
		unsure = "Pilot can't tell whether the computer slept, so there is no session."
		up     = "The time for this session is up."
		undone = "The Stop key was not set up."
	)
	sleep := func(r *panelRig) { r.clock.sleep(time.Hour) }
	fail := func(r *panelRig) { r.clock.fail(errClock) }
	// Too short a sleep to end the session, but the time is up now, and no timer knows.
	expire := func(r *panelRig) { time.Sleep(grantTime - 500*ms); synctest.Wait(); r.clock.sleep(900 * ms) }
	for name, tc := range map[string]struct {
		do  []any // events, words and "" for the end of the key test itself, without a pause
		why string
	}{
		"slept":                {[]any{sleep, ""}, slept},
		"no clock":             {[]any{fail, ""}, unsure},
		"expired":              {[]any{expire, ""}, up},
		"slept, then declined": {[]any{sleep, "decline"}, slept},
		"allowed, then slept":  {[]any{"allow", sleep}, slept},
		"declined, then slept": {[]any{"decline", sleep}, undone},
		"declined, no clock":   {[]any{"decline", fail}, undone},
		"stopped, then slept":  {[]any{"stop", sleep}, "Stopped."},
		"slept, then stopped":  {[]any{sleep, "stop"}, "Stopped."},
		"ended, then slept":    {[]any{"end", sleep}, "Ended."},
	} {
		t.Run(name, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				s := r.start()
				s.Bind(func() {}, func(bool) {})
				ctx, cancel := context.WithCancel(s.ctx)
				defer cancel()
				_, v := r.asks(s.Prompt, ctx, keyPrompt)
				for _, do := range tc.do {
					switch do := do.(type) {
					case func(*panelRig):
						do(r)
					case string:
						switch do {
						case "":
							cancel()
						case "allow", "decline":
							r.press(do + " " + strconv.Itoa(v.ApprovalID))
						default:
							r.press(do)
						}
					}
				}
				time.Sleep(time.Second)
				if v := r.shows("Ready"); v.Detail != tc.why+"\nMic off." || s.ctx.Err() == nil || s.Open(headset) {
					t.Fatalf("ended with %q", v.Detail)
				}
				r.sane()
			})
		})
	}
	for name, tc := range map[string]struct {
		do  func(*panelRig)
		why string
	}{"slept before": {sleep, slept}, "no clock before": {fail, unsure}, "expired before": {expire, up}} {
		t.Run(name, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				s := r.start()
				if tc.do(r); s.Prompt(s.ctx, keyPrompt) {
					t.Fatal("allowed")
				}
				if v := r.shows("Ready"); v.Detail != tc.why+"\nMic off." {
					t.Fatalf("ended with %q", v.Detail)
				}
			})
		})
	}
	// Here the key test and the watch of the grant wake up at the same moment.
	for range 30 {
		panelTest(t, func(t *testing.T, r *panelRig) {
			s := r.start()
			answer, _ := r.asks(s.Prompt, s.ctx, keyPrompt)
			time.Sleep(grantTime)
			if v := r.shows("Ready"); v.Detail != up+"\nMic off." || <-answer {
				t.Fatalf("ended with %q", v.Detail)
			}
		})
	}
}

// The panel cuts off a long text and shows only the start of one without scrolling, so the
// note comes first then.
func TestPilotNativePanelLongAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		answer string
		first  bool
	}{
		"short":      {"An answer.\nIn two lines.", false},
		"cut off":    {strings.Repeat("word ", 1300) + "end", true},
		"longest":    {strings.Repeat("é", 32<<10), true},
		"many lines": {strings.Repeat("a\n", 40) + "end", true},
	} {
		t.Run(name, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				with := func(note string) string {
					if tc.first {
						return note + "\n" + tc.answer
					}
					return tc.answer + "\n" + note
				}
				// Not with r.shown, which would print all of it.
				check := func(state, detail string, level float64, muted bool) {
					t.Helper()
					if v := r.now(); v.State != state || v.Detail != detail || v.Level != level || v.Muted != muted {
						t.Fatalf("shows %s, muted %v, level %v, and %.60q … %.60q", v.State, v.Muted, v.Level, v.Detail, v.Detail[max(0, len(v.Detail)-60):])
					}
				}
				s := r.listen()
				s.Publish(live.Status{State: "Listening", Detail: tc.answer})
				check("Listening", tc.answer, 0.5, false)
				r.press("mute")
				check("Listening", with(micMuting), 0.5, false)
				s.Mic(micStops)
				r.press("unmute")
				check("Starting", with(micRestarting), 0, false)
				s.Mic(micIsOff)
				check("Starting", with(micOpening), 0, true)
				r.press("mute")
				check("Listening", tc.answer, 0, true)
				r.press("unmute")
				check("Starting", with(micOpening), 0, true)
				s.Mic(micIsOn)
				check("Listening", tc.answer, 0.5, false)
				s.Mic(micIsOff)
				check("Listening", with(micClosed), 0, true)
			})
		})
	}
}
