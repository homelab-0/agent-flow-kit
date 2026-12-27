package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// sane checks what companion.Run asks of every view. Each number is higher than all
// before it and stands for one thing, and an offer is alone.
func (r *panelRig) sane() {
	r.t.Helper()
	r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	last, terms, offered := 0, "", 0
	for _, v := range r.seen {
		if v.ConsentID != 0 && (v.Active || v.Working || v.Approval != "" || v.State != "Ready" && v.State != "Unavailable" || v.Scope != consentTerms) {
			r.t.Errorf("offered beside something else: %+v", v)
		}
		id, now := v.ConsentID, v.State+v.Microphone
		if v.ApprovalID != 0 {
			id, now = v.ApprovalID, v.Approval
		}
		switch {
		case id == 0:
			offered = 0
		case id != last && id < last, id == last && (now != terms || offered == 0):
			r.t.Errorf("number %d after %d: %+v", id, last, v)
		default:
			last, terms, offered = id, now, id
		}
	}
}

// Without the Stop key there is no session, whatever the reason.
func TestPilotNativePanelRefusedSetup(t *testing.T) {
	const undone = "The Stop key was not set up."
	for name, tc := range map[string]struct {
		do  func(r *panelRig, v companion.View, cancel func())
		why string
	}{
		"declined":   {func(r *panelRig, v companion.View, _ func()) { r.press("decline " + strconv.Itoa(v.ApprovalID)) }, undone},
		"guard over": {func(_ *panelRig, _ companion.View, cancel func()) { cancel() }, undone},
		"allowed too late": {func(r *panelRig, v companion.View, cancel func()) {
			cancel()
			r.press("allow " + strconv.Itoa(v.ApprovalID))
		}, undone},
		"stop":  {func(r *panelRig, _ companion.View, _ func()) { r.press("stop") }, "Stopped."},
		"end":   {func(r *panelRig, _ companion.View, _ func()) { r.press("end") }, "Ended."},
		"slept": {func(r *panelRig, _ companion.View, _ func()) { r.clock.sleep(time.Hour); time.Sleep(time.Second) }, "The computer slept"},
		"slept unnoticed": {func(r *panelRig, v companion.View, _ func()) {
			r.clock.sleep(time.Hour)
			r.press("allow " + strconv.Itoa(v.ApprovalID))
		}, "The computer slept"},
		"another prompt": {func(r *panelRig, _ companion.View, _ func()) { r.last.Prompt(r.last.ctx, keyPrompt) }, "could not be set up"},
	} {
		t.Run(name, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				s := r.start()
				s.Bind(func() {}, func(bool) {})
				s.linger.Store(true)
				ctx, cancel := context.WithCancel(s.ctx)
				defer cancel()
				answer, v := r.asks(s.Prompt, ctx, keyPrompt)
				tc.do(r, v, cancel)
				if v := r.shows("Interrupted", tc.why, "Mic off."); s.ctx.Err() == nil || len(answer) != 1 || <-answer || s.Open(headset) || v.Approval != "" {
					t.Fatalf("the setup went on: %+v", v)
				}
				r.press("allow " + strconv.Itoa(v.ApprovalID))
				s.end <- s.ctx.Err()
				r.shows("Ready", tc.why, "Mic off.")
				r.start()
				r.sane()
			})
		})
	}
	elsewhere, _ := newTestGrant(t, t.Context())
	for name, ask := range map[string]func(s *panelRun) bool{
		"other grant": func(s *panelRun) bool { return s.Prompt(elsewhere, keyPrompt) },
		"no grant":    func(s *panelRun) bool { return s.Prompt(t.Context(), keyPrompt) },
		"blank":       func(s *panelRun) bool { return s.Prompt(s.ctx, " \n") },
		"too long":    func(s *panelRun) bool { return s.Prompt(s.ctx, strings.Repeat("a", 2000)) },
	} {
		t.Run(name, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				if s := r.start(); ask(s) || s.ctx.Err() == nil {
					t.Fatal("went on without the prompt")
				}
				r.shows("Ready", "could not be set up")
			})
		})
	}
}

// The key test can't stand in for a search, nor the other way round.
func TestPilotNativePanelPromptIsNoSearch(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		s := r.listen()
		answer, v := r.asks(s.ConfirmSearch, s.ctx, "keyboards")
		if s.Prompt(s.ctx, keyPrompt) || s.ctx.Err() != nil {
			t.Fatal("a key test during a session")
		}
		if now := r.shows("Listening"); now.ApprovalID != v.ApprovalID || len(answer) != 0 {
			t.Fatalf("it replaced the search: %+v", now)
		}
		// The next search does replace it.
		next, w := r.asks(s.ConfirmSearch, s.ctx, "mice")
		r.press("allow " + strconv.Itoa(v.ApprovalID))
		if synctest.Wait(); <-answer || len(next) != 0 {
			t.Fatal("the first question still counts")
		}
		r.press("allow " + strconv.Itoa(w.ApprovalID))
		if !<-next || s.ConfirmSearch(t.Context(), "mice") || s.ConfirmSearch(s.ctx, "") {
			t.Fatal("wrong answers")
		}
		if s.ctx.Err() != nil {
			t.Fatal("it asked for another context until the session ran out")
		}
		r.sane()
	})
}

func TestPilotNativePanelStopAndMute(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		s := r.listen()
		called := func(want ...string) {
			t.Helper()
			if synctest.Wait(); !slices.Equal(s.calls, want) {
				t.Fatalf("called %q, not %q", s.calls, want)
			}
			s.calls = nil
		}
		answer, _ := r.asks(s.ConfirmSearch, s.ctx, "keyboards")
		r.press("unmute") // it is not muted
		r.press("stop")
		called("stop")
		if v := r.shows("Listening"); <-answer || s.ctx.Err() != nil || !v.Active || v.Approval != "" {
			t.Fatalf("after Stop: %+v", v)
		}

		s.Publish(live.Status{State: "Listening", Detail: "An answer."})
		r.press("mute")
		called("mute true")
		if v := r.shows("Listening", "An answer.", "still closing"); v.Muted || v.Level != 0.5 {
			t.Fatalf("muted while the microphone is on: %+v", v)
		}
		s.Mic(nativeMic{State: nativeMicStopping})
		if v := r.shows("Listening", "still closing"); v.Muted || v.Level != 0 {
			t.Fatalf("muted while the microphone closes: %+v", v)
		}
		s.Mic(nativeMic{})
		if v := r.shows("Listening"); !v.Muted || !v.Active || v.Detail != "An answer." {
			t.Fatalf("not muted: %+v", v)
		}
		r.press("unmute")
		called("mute false")
		if v := r.shows("Starting", "opening"); !v.Muted || !s.Open(headset) {
			t.Fatalf("on before a recorder runs: %+v", v)
		}
		s.Mic(nativeMic{State: nativeMicStarting})
		if v := r.shows("Starting", "opening"); v.Muted {
			t.Fatalf("still muted: %+v", v)
		}
		s.Mic(nativeMic{State: nativeMicOn, Level: 0.25})
		if v := r.shows("Listening"); v.Muted || v.Level != 0.25 || v.Detail != "An answer." {
			t.Fatalf("after Unmute: %+v", v)
		}
		r.press("mute") // every mute counts, even if it is taken back at once
		r.press("unmute")
		called("mute true", "mute false")
		s.Mic(nativeMic{State: nativeMicStopping})
		s.Mic(nativeMic{}) // of that mute
		r.shows("Starting", "opening")
		s.Mic(nativeMic{State: nativeMicOn})
		s.Mic(nativeMic{}) // of its own accord
		if v := r.shows("Listening", "The microphone is closed."); !v.Muted {
			t.Fatalf("on without a recorder: %+v", v)
		}
		if s.Open(voice.Input{}) || s.ctx.Err() == nil {
			t.Fatal("goes on without the microphone")
		}
		r.shows("Ready", "The microphone changed.")
		r.sane()
	})
}

// Mute counts right after Open too, when no recorder runs yet and none may ever start.
func TestPilotNativePanelMuteBeforeRecorder(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		s := r.start()
		if s.Open(headset) || s.ctx.Err() != nil {
			t.Fatal("opened without a way to stop, or gave up")
		}
		s.Bind(func() {}, func(bool) {})
		s.Open(headset)
		if v := r.shows("Starting"); v.Muted || !v.Active {
			t.Fatalf("after Open: %+v", v)
		}
		r.press("mute")
		if v := r.shows("Listening"); !v.Muted {
			t.Fatalf("not muted: %+v", v)
		}
		s.Mic(nativeMic{State: nativeMicStarting}) // it was just about to
		if v := r.shows("Listening", "still closing"); v.Muted {
			t.Fatalf("muted while a recorder starts: %+v", v)
		}
	})
}

// A call that hangs keeps neither End nor Quit from working, but the session has to wait
// for it, and nothing else is called after the end.
func TestPilotNativePanelSlowStop(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		s := r.start()
		hang := make(chan struct{})
		s.Bind(func() { s.calls = append(s.calls, "stop"); <-hang }, func(bool) { s.calls = append(s.calls, "mute") })
		s.Open(headset)
		r.press("stop")
		synctest.Wait()
		r.press("mute")
		r.press("end")
		if v := r.shows("Interrupted", "Ended."); s.ctx.Err() == nil || v.ConsentID != 0 {
			t.Fatalf("offered %+v", v)
		}
		r.press("quit")
		if synctest.Wait(); len(r.result) != 0 {
			t.Fatal("returned during a call")
		}
		close(hang)
		r.ended()
		if !slices.Equal(s.calls, []string{"stop"}) {
			t.Fatalf("called %q", s.calls)
		}
	})
}

// Nothing of an old session reaches the next one, nor a panel that is gone.
func TestPilotNativePanelLateCalls(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		use := func(old *panelRun) {
			t.Helper()
			old.Detail("late")
			old.Publish(live.Status{State: "Working", Detail: "late"})
			old.Mic(nativeMic{State: nativeMicOn, Level: 1})
			old.Bind(func() { t.Error("late stop") }, func(bool) { t.Error("late mute") })
			if old.Open(headset) || old.Open(voice.Input{}) || old.Prompt(old.ctx, keyPrompt) || old.ConfirmSearch(old.ctx, "late") ||
				r.last.ctx.Err() == nil && (old.Prompt(r.last.ctx, keyPrompt) || old.ConfirmSearch(r.last.ctx, "late")) {
				t.Error("an old session got permission")
			}
		}
		old := r.listen()
		_, question := r.asks(old.ConfirmSearch, old.ctx, "keyboards")
		r.press("mute")
		r.press("end")
		before := r.shows("Ready")
		use(old)
		if now := r.shows("Ready"); now != before {
			t.Fatalf("%+v became %+v", before, now)
		}
		s := r.start()
		before = r.shows("Starting")
		use(old)
		r.press("allow " + strconv.Itoa(question.ApprovalID))
		if now := r.shows("Starting"); now != before || s.ctx.Err() != nil {
			t.Fatalf("%+v became %+v", before, now)
		}
		s.Bind(func() {}, func(bool) {})
		s.Open(headset)
		if v := r.shows("Starting"); v.Muted || v.Level != 0 {
			t.Fatalf("carried over: %+v", v)
		}
		start := "start " + strconv.Itoa(r.seen[len(r.seen)-1].ConsentID)
		r.press("quit")
		r.ended()
		seen := len(r.seen)
		use(s)
		for _, word := range []string{start, "start 1", "stop", "end", "mute", "unmute", "allow 1", "shown", "quit"} {
			r.press(word)
		}
		if synctest.Wait(); r.last != s || len(r.seen) != seen {
			t.Fatal("something happened without a panel")
		}
		r.sane()
	})
}

func TestPilotNativePanelRetry(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		s := r.listen()
		r.find(voice.Input{}, errors.New("secret path"))
		s.end <- errors.Join(errNativeMicEnded, errors.New("secret query"))
		const why = "The session ended.\nThe microphone stopped. Check that it is connected, then start again."
		v := r.shows("Unavailable", why, "Mic off.", "found no microphone", "can't describe")
		retry := func() {
			t.Helper()
			r.press("start " + strconv.Itoa(v.ConsentID))
		}
		for name, find := range map[string]func(context.Context) (voice.Input, error){
			"too long":   func(ctx context.Context) (voice.Input, error) { <-ctx.Done(); return headset, ctx.Err() },
			"no default": func(context.Context) (voice.Input, error) { return voice.Input{Name: "Headset"}, nil },
			"Plug one in.": func(context.Context) (voice.Input, error) {
				return headset, fmt.Errorf("secret: %w", nativeShown{"Plug one in.", errClock})
			},
		} {
			r.input = find
			retry()
			if name == "too long" {
				r.shows("Starting", why, "Looking")
				time.Sleep(nativeLookTime)
			}
			next := r.shows("Unavailable", why, "Mic off.", name)
			if next.ConsentID <= v.ConsentID || next.Microphone != "" {
				t.Fatalf("%s: offered %+v", name, next)
			}
			retry() // the number before this one
			if v = next; r.shows("Unavailable", name) != v {
				t.Fatal("an old Retry counted")
			}
		}
		r.find(headset, nil)
		retry()
		if v = r.shows("Ready", why); r.last != s {
			t.Fatal("Retry started a session")
		}
		r.start() // the person has read it
		r.press("end")
		if v := r.shows("Ready", "Ended."); strings.Contains(v.Detail, "stopped") {
			t.Fatalf("an old reason: %q", v.Detail)
		}
		for _, v := range r.seen {
			if strings.Contains(fmt.Sprint(v), "secret") {
				t.Fatalf("shows %+v", v)
			}
		}
		r.sane()
		r.press("quit")
		r.ended() // without the old failure
	})
}

// Without a clock Start gives no session, and says why. The next Start can.
func TestPilotNativePanelClockAtStart(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		v := r.shows("Ready")
		r.clock.fail(errors.New("secret"))
		r.press("start " + strconv.Itoa(v.ConsentID))
		next := r.shows("Ready", "can't tell whether the computer slept", "Mic off.")
		if r.last != nil || next.ConsentID <= v.ConsentID || strings.Contains(next.Detail, "secret") {
			t.Fatalf("offered %+v", next)
		}
		r.clock.fail(nil)
		s := r.start()
		// Now it fails during the session, which reports that very error as well.
		r.clock.fail(errClock)
		s.linger.Store(true)
		time.Sleep(time.Second)
		s.end <- granted(s.ctx)
		if v := r.shows("Ready", "can't tell whether the computer slept"); strings.Contains(v.Detail, "describe") {
			t.Fatalf("said twice: %q", v.Detail)
		}
		r.sane()
		r.press("quit")
		r.ended()
	})
}

func TestPilotNativePanelTexts(t *testing.T) {
	secret, over := errors.New("secret"), errors.New("over")
	const vague = "Something failed that Pilot can't describe here."
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, ""}, {context.Canceled, ""}, {over, ""}, {errors.Join(context.Canceled, over), ""},
		{secret, vague},
		{fmt.Errorf("secret: %w", secret), vague},
		{fmt.Errorf("secret: %w", context.Canceled), vague}, // it may be of something else
		{errors.Join(secret, over, secret), vague},
		{context.DeadlineExceeded, "Something took too long."},
		{errNativeMicChanged, "The default microphone is not the one you agreed to. Check it, then start again."},
		{fmt.Errorf("%w: %w", over, browser.ErrLeftover), "The Pilot browser may have left a process or browsing data behind."},
		{errors.Join(nativeShown{"Read this.", secret}, secret), "Read this. " + vague},
	} {
		if got := strings.Join(nativeTexts(tc.err, over), " "); got != tc.want {
			t.Errorf("%v gives %q, not %q", tc.err, got, tc.want)
		}
	}
}

// What a session failed with is returned if nobody can have dealt with it.
func TestPilotNativePanelReturns(t *testing.T) {
	secret, lost := errors.New("secret"), errors.New("lost")
	for name, tc := range map[string]struct {
		do   func(*panelRig)
		want []error
	}{
		"quit":      {func(r *panelRig) { r.press("quit") }, []error{secret}},
		"lost":      {func(r *panelRig) { r.lose <- lost }, []error{secret, lost}},
		"cancelled": {func(r *panelRig) { r.cancel() }, []error{secret}},
		"during the lookup": {func(r *panelRig) {
			r.input = func(ctx context.Context) (voice.Input, error) { <-ctx.Done(); return headset, ctx.Err() }
			r.start().end <- lost
			r.shows("Starting", "Looking")
			r.press("quit")
		}, []error{lost}},
	} {
		t.Run(name, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				r.start().end <- secret
				r.shows("Ready", "can't describe")
				tc.do(r)
				synctest.Wait()
				err := <-r.result
				r.result <- err
				if r.ended(tc.want...); strings.Contains(err.Error(), "secret") {
					t.Fatalf("returned the text %q", err)
				}
			})
		})
	}
	opts := nativePanelOptions{scope: consentTerms,
		panel: func(context.Context, <-chan companion.View, func(string)) error { return nil },
		input: func(ctx context.Context) (voice.Input, error) { <-ctx.Done(); return voice.Input{}, ctx.Err() },
		run:   func(context.Context, voice.Input, nativeControls) error { return nil }}
	if err := runNativePanel(t.Context(), opts); err == nil {
		t.Error("the panel closed by itself without an error")
	}
	opts.panel = func(context.Context, <-chan companion.View, func(string)) error { return lost }
	if err := runNativePanel(t.Context(), opts); !errors.Is(err, lost) {
		t.Error("returned", err)
	}
	opts.scope = " \n"
	if err := runNativePanel(t.Context(), opts); err == nil || errors.Is(err, lost) {
		t.Error("opened without terms:", err)
	}
}

// panelBrowser searches nothing.
type panelBrowser struct{ searched chan string }

func (b panelBrowser) Home(context.Context) error      { return nil }
func (b panelBrowser) Open(context.Context, int) error { return nil }
func (b panelBrowser) Search(ctx context.Context, query string) ([]string, error) {
	b.searched <- query
	<-ctx.Done()
	return nil, ctx.Err()
}

// The real session publishes with its lock held and the real listener reports from its
// own goroutine, while the panel stops, mutes and ends them.
func TestPilotNativePanelRealSession(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		s := r.start()
		s.linger.Store(true)
		b := panelBrowser{make(chan string, 9)}
		talk := live.New(s.ctx, live.Options{Browser: b, Publish: s.Publish, ConfirmSearch: s.ConfirmSearch})
		l := newNativeListener(s.in, nil, talk, s.Mic)
		l.lookup = func(context.Context) (voice.Input, error) {
			if !s.Open(headset) {
				return headset, errNativeMicChanged
			}
			return headset, nil
		}
		hear := make(chan voice.Event)
		l.listen = func(ctx context.Context, _ voice.Transcriber, emit func(voice.Event)) error {
			for {
				select {
				case e := <-hear:
					emit(e)
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		s.Bind(talk.Stop, l.SetMuted)
		go func() {
			err := l.Run(s.ctx)
			talk.Close()
			s.end <- err
		}()
		say := func(text string) {
			hear <- voice.Event{Onset: true}
			hear <- voice.Event{Final: text}
			synctest.Wait()
		}
		synctest.Wait()
		hear <- voice.Event{Level: 0.5}
		if v := r.shows("Listening"); v.Level != 0.5 {
			t.Fatalf("shows %+v", v)
		}
		for i := range 2 {
			say("search for keyboards")
			v := r.shows("Thinking")
			if !strings.HasSuffix(v.Approval, "\nkeyboards") || len(b.searched) != 0 {
				t.Fatalf("asks %+v", v)
			}
			r.press("allow " + strconv.Itoa(v.ApprovalID))
			if r.shows("Working"); <-b.searched != "keyboards" {
				t.Fatal("another search")
			}
			if i == 0 {
				r.press("stop")
				r.shows("Interrupted", "Stopped.")
				hear <- soundStarts // what comes after a Stop is ignored once
				hear <- soundIsNoise
				continue
			}
			r.press("mute")
			if v := r.shows("Working"); !v.Muted {
				t.Fatalf("not muted: %+v", v)
			}
			r.press("unmute")
			synctest.Wait()
			hear <- voice.Event{Level: 0.25}
			if v := r.shows("Working"); v.Muted || v.Level != 0.25 {
				t.Fatalf("still muted: %+v", v)
			}
		}
		r.press("end")
		r.shows("Ready", "Ended.\nMic off.")
		r.sane()
		r.press("quit")
		r.ended()
	})
}

func (r *panelRig) shown(want companion.View) {
	r.t.Helper()
	got := r.now()
	want.Scope, want.Microphone, want.Active = consentTerms, headset.Name, true
	if got != want {
		r.t.Fatalf("shows %+v, not %+v", got, want)
	}
}

// What was shown for the setup is gone after the first Open that succeeds, and not before.
// What is shown later stays when the microphone opens again.
func TestPilotNativePanelFirstOpen(t *testing.T) {
	const opening = "The microphone is opening."
	keyTest := func(r *panelRig) {
		answer, v := r.asks(r.last.Prompt, r.last.ctx, keyPrompt)
		if r.press("allow " + strconv.Itoa(v.ApprovalID)); !<-answer {
			r.t.Fatal("not allowed")
		}
		r.shows("Starting", keyPrompt)
	}
	note := func(r *panelRig) { r.last.Detail("Press the key now. Mic off.") }
	for name, tc := range map[string]struct {
		setup []func(*panelRig)
		end   func(*panelRig)
		why   string
	}{
		"nothing":   {nil, func(r *panelRig) { r.press("end") }, "Ended."},
		"key test":  {[]func(*panelRig){keyTest}, func(*panelRig) { time.Sleep(grantTime) }, "The time for this session is up."},
		"note":      {[]func(*panelRig){note}, func(r *panelRig) { r.last.end <- browser.ErrClosed }, "The session ended.\nThe Pilot browser is closed."},
		"note last": {[]func(*panelRig){keyTest, note}, func(r *panelRig) { r.last.end <- context.Canceled }, "Stopped."},
	} {
		t.Run(name, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				s := r.start()
				for _, step := range tc.setup {
					step(r)
				}
				if before := r.now(); s.Open(headset) || r.now() != before {
					t.Fatalf("%+v became %+v without a way to stop", before, r.now())
				}
				s.Bind(func() {}, func(bool) {})
				s.Open(headset)
				r.shown(companion.View{State: "Starting", Detail: opening})
				s.Mic(nativeMic{State: nativeMicOn, Level: 0.5})
				r.shown(companion.View{State: "Listening", Level: 0.5})
				s.Detail("A remark.")
				r.press("mute")
				s.Mic(nativeMic{})
				r.shown(companion.View{State: "Listening", Detail: "A remark.", Muted: true})
				r.press("unmute")
				s.Open(headset)
				r.shown(companion.View{State: "Starting", Detail: "A remark.\n" + opening, Muted: true})
				s.Mic(nativeMic{State: nativeMicOn})
				s.Publish(live.Status{State: "Speaking", Transcript: "why", Detail: "An answer.", Route: "local"})
				s.Open(headset)
				r.shown(companion.View{State: "Speaking", Transcript: "why", Detail: "An answer.", Route: "local"})
				tc.end(r)
				if v := r.shows("Ready"); v.Detail != tc.why+"\nMic off." {
					t.Fatalf("ended with %q", v.Detail)
				}
			})
		})
	}
}

// The real session publishes nothing before the first sound. A driver that wants a label
// to stay adds it to every status without a detail, and publishes one itself at first.
func TestPilotNativePanelBeforeFirstSound(t *testing.T) {
	for _, label := range []string{"", "Speech: small model, on this computer."} {
		panelTest(t, func(t *testing.T, r *panelRig) {
			s := r.start()
			publish := func(now live.Status) {
				if now.Detail == "" {
					now.Detail = label
				}
				s.Publish(now)
			}
			talk := live.New(s.ctx, live.Options{Browser: panelBrowser{}, Publish: publish})
			defer talk.Close()
			s.Bind(talk.Stop, func(bool) {})
			if label != "" {
				publish(live.Status{State: "Listening"})
			}
			r.shows("Starting", "Starting. Mic off.")
			s.Detail("Press the key now. Mic off.")
			r.shows("Starting", "Press the key")
			s.Open(headset)
			s.Mic(nativeMic{State: nativeMicOn})
			r.shown(companion.View{State: "Listening", Detail: label})
			talk.Onset()
			r.shown(companion.View{State: "Hearing", Detail: label})
			talk.Final("") // only a noise
			r.shown(companion.View{State: "Listening", Detail: label})
			talk.Onset()
			talk.Final("Scroll down")
			const reply = "I can search Google and open a result."
			s.Open(headset)
			r.shown(companion.View{State: "Listening", Transcript: "Scroll down", Detail: reply})
			r.press("stop")
			r.shows("Interrupted", "Stopped. ")
		})
	}
}

// With the real session and listener: Mute, Stop and another microphone before anybody
// has spoken. No view says that the microphone is off, or asks for the key, while it may be on.
func TestPilotNativePanelQuietStart(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		const opening = "The microphone is opening."
		s := r.start()
		s.linger.Store(true)
		answer, v := r.asks(s.Prompt, s.ctx, keyPrompt)
		if r.press("allow " + strconv.Itoa(v.ApprovalID)); !<-answer {
			t.Fatal("not allowed")
		}
		talk := live.New(s.ctx, live.Options{Browser: panelBrowser{}, Publish: s.Publish})
		l, found, hear := newNativeListener(s.in, nil, talk, s.Mic), headset, make(chan float64)
		l.lookup = func(context.Context) (voice.Input, error) {
			if !s.Open(found) {
				return found, errNativeMicChanged
			}
			return found, nil
		}
		l.listen = func(ctx context.Context, _ voice.Transcriber, emit func(voice.Event)) error {
			for {
				select {
				case level := <-hear:
					emit(voice.Event{Level: level})
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		s.Bind(talk.Stop, l.SetMuted)
		go func() {
			err := l.Run(s.ctx)
			talk.Close()
			s.end <- err
		}()
		r.shown(companion.View{State: "Starting", Detail: opening})
		r.press("mute") // before the first level
		r.shown(companion.View{State: "Listening", Muted: true})
		r.press("unmute")
		r.shown(companion.View{State: "Starting", Detail: opening})
		hear <- 0.5
		r.shown(companion.View{State: "Listening", Level: 0.5})
		r.press("stop")
		const stopped = "Stopped. A submitted search can't be recalled."
		r.shown(companion.View{State: "Interrupted", Detail: stopped, Level: 0.5})
		r.press("mute")
		r.shown(companion.View{State: "Interrupted", Detail: stopped, Muted: true})
		found = voice.Input{ID: "twin", Name: headset.Name}
		r.find(found, nil)
		r.press("unmute")
		if v = r.shows("Ready", "The microphone changed.", "Mic off."); strings.Contains(v.Detail, "Stopped.") {
			t.Fatalf("ended with %q", v.Detail)
		}
		for _, v := range r.seen {
			if v.Active && (strings.Contains(v.Detail, keyPrompt) || strings.Contains(v.Detail, "Mic off") && !v.Muted) {
				t.Errorf("an active session shows %+v", v)
			}
		}
		r.sane()
	})
}

// Why a session ended stays through every new look and offer, until the next Start.
func TestPilotNativePanelMicChangeReason(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		const why = "The microphone changed. Check it before you start again.\n"
		twin := voice.Input{ID: "twin", Name: headset.Name}
		s := r.listen()
		r.find(voice.Input{}, nil)
		s.Open(twin)
		v := r.shows("Unavailable", why, "Mic off.\nThere is no default microphone.")
		r.find(twin, nil)
		r.press("start " + strconv.Itoa(v.ConsentID))
		if v = r.shows("Ready"); v.Detail != why+"Mic off." || r.last != s {
			t.Fatalf("offers %+v", v)
		}
		r.press("start " + strconv.Itoa(v.ConsentID))
		if v = r.shows("Starting"); r.last.in != twin || strings.Contains(v.Detail, "changed") {
			t.Fatalf("started with %+v", v)
		}
	})
}

// Everything at once, in real time. At most one session runs, and all of them return. After
// enough of them the first real leftover is the end of it, although Start is still pressed.
func TestPilotNativePanelRace(t *testing.T) {
	const enough = 60
	var running, sessions atomic.Int32
	var left atomic.Bool
	var stray sync.WaitGroup // calls that go on after their session
	run := func(ctx context.Context, in voice.Input, c nativeControls) error {
		if running.Add(1) != 1 {
			t.Error("two sessions at once")
		}
		defer running.Add(-1)
		if left.Load() {
			t.Error("a session after the leftover")
		}
		n := sessions.Add(1)
		var busy sync.Mutex // as in live.Session
		c.Bind(func() { busy.Lock(); defer busy.Unlock(); c.Publish(live.Status{State: "Interrupted"}) },
			func(m bool) { c.Mic(nativeMic{}) })
		if n%3 == 0 && !c.Prompt(ctx, keyPrompt) {
			return ctx.Err()
		}
		c.Open(headset)
		for range 2 {
			stray.Go(func() {
				for i := range 20 {
					busy.Lock()
					c.Publish(live.Status{State: "Working", Detail: strconv.Itoa(i)})
					busy.Unlock()
					c.Mic(nativeMic{State: nativeMicOn, Level: 0.1})
					if q := fmt.Sprint("q", i); i%5 == 0 {
						c.ConfirmSearch(ctx, q)
					}
				}
			})
		}
		if n%2 == 0 && n >= enough {
			left.Store(true)
			return errors.Join(context.Canceled, browser.ErrLeftover)
		}
		if n%2 == 0 {
			return errors.Join(context.Canceled, browser.ErrClosed)
		}
		<-ctx.Done()
		return turn.Check(ctx)
	}
	window := func(ctx context.Context, views <-chan companion.View, action func(string)) error {
		limit, last := time.After(30*time.Second), 0
		for i := 0; ; i++ {
			select {
			case v := <-views:
				last = max(last, v.ConsentID, v.ApprovalID)
				switch {
				case v.State == "Unavailable":
					for id := range last + 20 { // some numbers were never on screen
						action("start " + strconv.Itoa(id))
					}
					action("quit")
				case v.ConsentID != 0:
					go action("start " + strconv.Itoa(v.ConsentID))
					action("start " + strconv.Itoa(v.ConsentID))
				case v.ApprovalID != 0:
					action([]string{"allow ", "decline "}[i%2] + strconv.Itoa(v.ApprovalID))
				case v.Active:
					action([]string{"mute", "stop", "unmute", "end"}[i%4])
				}
			case <-limit:
				return errors.New("stuck")
			case <-ctx.Done():
				return nil
			}
		}
	}
	err := runNativePanel(t.Context(), nativePanelOptions{scope: consentTerms, panel: window, run: run,
		input: func(context.Context) (voice.Input, error) { return headset, nil }})
	if !errors.Is(err, browser.ErrLeftover) || strings.Contains(err.Error(), "stuck") || running.Load() != 0 {
		t.Errorf("returned %v with %d sessions", err, running.Load())
	}
	stray.Wait()
	if n := sessions.Load(); n < enough {
		t.Error("only", n, "sessions")
	}
}
