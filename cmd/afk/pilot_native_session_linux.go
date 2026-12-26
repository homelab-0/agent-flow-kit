package main

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/desktop"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// nativeParts are what a session is made of. Tests replace them.
type nativeParts struct {
	guard   func(ctx context.Context, prompt func(string), run func(context.Context) error) error // desktop.KeyGuard
	speech  func(context.Context) (nativeSpeech, error)                                           // openNativeSpeech
	browser func(context.Context) (nativeBrowser, func() error, error)                            // launchNativeBrowser
	lookup  func(context.Context) (voice.Input, error)                                            // voice.DefaultInput
	listen  func(voice.Input, context.Context, voice.Transcriber, func(voice.Event)) error        // voice.Input.Listen
}

// runNativeSession is one session of the panel, for nativePanelOptions.run. ctx must be
// the grant or made from it, and in the microphone that Start was pressed for.
//
// Nothing starts before the person has tested the Stop key, and that key can end
// everything after it. It returns once all work has ended, the microphone is closed, and
// the speech files and the browser are gone. The end of ctx or a press of the Stop key
// comes back as the plain error of a context, with whatever failed besides joined to it.
// All texts are fit to show, and errors.Is finds the originals.
func runNativeSession(ctx context.Context, in voice.Input, controls nativeControls) error {
	return nativeParts{guard: desktop.KeyGuard, speech: openNativeSpeech, browser: launchNativeBrowser,
		lookup: voice.DefaultInput, listen: voice.Input.Listen}.run(ctx, in, controls)
}

func (p nativeParts) run(ctx context.Context, in voice.Input, c nativeControls) error {
	g := grantOf(ctx)
	if err := g.permits(ctx); err != nil {
		if nativeEnded(ctx, err) {
			return ctx.Err()
		}
		return err
	}
	if in.ID == "" || in.Name == "" {
		return errNativeMicChanged
	}
	started, refused := false, false
	var failed error // kept apart, so that the guard returns only its own reason
	over := p.guard(ctx, func(text string) {
		// Only the answer counts. ctx can also end right after the person has allowed this.
		if refused = !c.Prompt(ctx, text); refused {
			g.end(context.Canceled) // the panel has done that already. No test may follow
		}
	}, func(guarded context.Context) error {
		started = true
		// The panel only watches the grant. Closing can take seconds, so end that as soon
		// as the Stop key is pressed or lost. This is over before the guard ends guarded
		// by itself.
		told := make(chan struct{})
		untell := context.AfterFunc(guarded, func() { defer close(told); g.end(context.Canceled) })
		failed = p.work(guarded, g, in, c)
		if !untell() {
			<-told
		}
		// The guard doesn't say this any more once the grant has ended.
		if why := context.Cause(guarded); why != nil && why != context.Canceled && why != context.Cause(ctx) {
			failed = nativeJoin(nativeKeyLost(why), failed)
		}
		return nil
	})
	switch {
	case over == nil:
	case over == context.Canceled, nativeEnded(ctx, over):
		if failed == nil {
			failed = cmp.Or(ctx.Err(), context.Canceled)
		}
	case started:
		failed = nativeJoin(nativeKeyLost(over), failed)
	case refused: // the guard complains about an early press even if there is no test any more
		failed = ctx.Err()
	default: // all texts of the guard are fixed and say what to do
		failed = nativeJoin(ctx.Err(), nativeShown{nativeSentence(over), over})
	}
	return failed
}

// work sets the session up, listens and takes everything down again. guarded ends with
// the grant g and with the Stop key.
func (p nativeParts) work(guarded context.Context, g *grant, in voice.Input, c nativeControls) (err error) {
	ctx, end := context.WithCancelCause(guarded)
	var undo []func() error // in reverse
	defer func() {
		err = nativeWhy(ctx, g, err) // before end, which would pass for a reason
		end(nil)
		for _, f := range slices.Backward(undo) {
			err = nativeJoin(err, f())
		}
	}()
	if err := g.permits(ctx); err != nil {
		return err
	}

	// This also takes the instructions for the key test off the screen.
	const stopKey = "The Stop key works. Press it again at any time to end the session.\n"
	c.Detail(stopKey + "Opening speech recognition.")
	speech, err := p.speech(ctx)
	if err != nil {
		return nativeSay(ctx, err, "Pilot could not open speech recognition on this computer.",
			errNoSpeechModel, errBadSpeechModel, errLostSpeechModel, errNoSpeechFolder, errOtherSpeech)
	}
	undo = append(undo, func() error { speech.close(); return nil })
	if err := g.permits(ctx); err != nil {
		return err
	}

	label := "Speech: " + speech.label + "."
	c.Detail(stopKey + label + "\nOpening the Pilot browser.")
	pages, cleanup, err := p.browser(ctx)
	if err != nil {
		if errors.Is(err, browser.ErrLeftover) {
			undo = append(undo, func() error { return browser.ErrLeftover })
		}
		return nativeSay(ctx, err, "The Pilot browser did not open. It needs Chromium, and Hyprland or Sway. Check them, then press Start.",
			browser.ErrNoChromium, browser.ErrHidden, browser.ErrNoVisibility, browser.ErrFocus, browser.ErrFocusRule, browser.ErrNoSandbox, browser.ErrSlow)
	}
	undo = append(undo, func() error {
		left := cleanup()
		if left != nil && left != browser.ErrLeftover {
			left = nativeShown{"The Pilot browser may not have closed completely.", left}
		}
		return left
	})
	// The browser also closes when ctx ends. Then this changes nothing.
	lost := func() {
		if end(browser.ErrClosed); context.Cause(ctx) == browser.ErrClosed {
			g.end(context.Canceled) // for the panel, as above
		}
	}
	var watching sync.WaitGroup
	watching.Go(func() {
		select {
		case <-pages.Done():
			lost()
		case <-ctx.Done():
		}
	})
	undo = append(undo, func() error { watching.Wait(); return nil })
	if err := g.permits(ctx); err != nil {
		return err
	}

	// The panel drops the remarks of the setup once the microphone opens. The label stays
	// until there is a reply, and never replaces one.
	publish := func(now live.Status) {
		now.Detail = cmp.Or(now.Detail, label)
		c.Publish(now)
	}
	var asking sync.WaitGroup // Close doesn't wait for questions
	var mu sync.Mutex         // for asking.Add, which is over once Close has ended all requests
	talk := live.New(ctx, live.Options{Browser: pages, Publish: publish, Speak: speech.speak,
		ConfirmSearch: func(ctx context.Context, query string) bool {
			mu.Lock()
			may := g.permits(ctx) == nil
			if may {
				asking.Add(1)
				defer asking.Done()
			}
			mu.Unlock()
			return may && c.ConfirmSearch(ctx, query)
		}})
	undo = append(undo, func() error {
		talk.Close()
		mu.Lock()
		defer mu.Unlock()
		asking.Wait()
		return nil
	})

	l := newNativeListener(in, speech.transcribe, talk, c.Mic)
	l.listen = func(ctx context.Context, t voice.Transcriber, emit func(voice.Event)) error {
		return p.listen(in, ctx, t, emit)
	}
	var unfound error // the last lookup failed. The listener doesn't say this once Open has ended the grant
	l.lookup = func(rec context.Context) (voice.Input, error) {
		found, err := p.lookup(rec)
		select {
		case <-pages.Done():
			lost()
		default:
		}
		if over := g.permits(ctx); over != nil {
			return voice.Input{}, over
		}
		if rec.Err() != nil && (err != nil || found == in) {
			return voice.Input{}, rec.Err() // cut off by a mute. The next lookup decides
		}
		if err != nil {
			found = voice.Input{}
			unfound = nativeSay(ctx, err, "Pilot can't tell which microphone is the default. Check your sound settings and that PipeWire is running, then press Start.")
		}
		if !c.Open(found) || found != in {
			return voice.Input{}, errNativeMicChanged
		}
		return found, nil
	}
	// This is the first to be undone, once nativeWhy has the reason. No recorder runs any
	// more, but the rest can take seconds, and the panel would offer to mute and unmute.
	undo = append(undo, func() error {
		g.look() // it may know a better reason
		g.end(context.Canceled)
		return nil
	})
	c.Bind(talk.Stop, l.SetMuted)
	publish(live.Status{State: "Listening"}) // before anything is heard, so it hides no reply
	if err := l.Run(ctx); unfound == nil {
		return nativeSay(ctx, err, "Pilot could not go on listening. Check your microphone, PipeWire and the speech model, then press Start.",
			errNativeMicChanged, errNativeMicEnded, voice.ErrNoRecorder)
	}
	return unfound
}

// nativeWhy adds the first reason for the end of ctx to what failed, if it has ended. It
// leaves out a lost Stop key, which run adds.
func nativeWhy(ctx context.Context, g *grant, failed error) error {
	if nativeEnded(ctx, failed) {
		failed = nil
	}
	switch why := context.Cause(ctx); why {
	case browser.ErrClosed:
		return nativeJoin(why, failed)
	case context.Canceled, context.Cause(g):
		return nativeJoin(ctx.Err(), failed) // nil if ctx goes on
	}
	return failed
}

// nativeEnded reports whether err says no more than that ctx has ended. Something left
// behind is reported apart from that. What nativeSay has found to be a failure stays one,
// even if it wraps the end of some context.
func nativeEnded(ctx context.Context, err error) bool {
	if _, failed := err.(nativeShown); failed || ctx.Err() == nil || err == nil {
		return false
	}
	if several, ok := err.(interface{ Unwrap() []error }); ok {
		return !slices.ContainsFunc(several.Unwrap(), func(e error) bool { return !nativeEnded(ctx, e) })
	}
	return err == browser.ErrLeftover || errors.Is(err, context.Canceled) || errors.Is(err, ctx.Err()) || errors.Is(err, context.Cause(ctx))
}

// nativeWords are for known errors whose own text says too little for the panel, or something
// that doesn't fit there.
var nativeWords = map[error]string{
	browser.ErrNoVisibility: "This Hyprland doesn't report whether a window is visible, and Pilot needs that. Try another version of Hyprland, or Sway.",
	browser.ErrFocus:        "The Pilot browser took the keyboard focus, so Pilot did not use it. Check your desktop's window rules, then press Start.",
	browser.ErrFocusRule:    "The desktop did not accept the rule that keeps the Pilot browser from taking the keyboard focus, so Pilot did not open it. Try another version of Hyprland or Sway.",
	browser.ErrNoSandbox:    "Chromium's sandbox is unavailable on this computer, and Pilot needs it. Check your Chromium installation, then press Start.",
	browser.ErrSlow:         "The Pilot browser did not open in time. Press Start to try again.",
	voice.ErrNoRecorder:     "Pilot can't find pw-record, which it needs to hear you. Install PipeWire's tools so that pw-record is on your PATH, then press Start.",
}

// nativeSay makes err fit to show, with text or else that of the one in known that it is.
// The end of ctx is no failure and comes back as it is.
func nativeSay(ctx context.Context, err error, text string, known ...error) error {
	if nativeEnded(ctx, err) {
		return ctx.Err()
	}
	if i := slices.IndexFunc(known, func(k error) bool { return errors.Is(err, k) }); i >= 0 {
		text = cmp.Or(nativeWords[known[i]], nativeSentence(known[i]))
	}
	return nativeShown{text, err}
}

func nativeKeyLost(err error) error {
	return nativeShown{"The Stop key stopped working, so the session ended. Press Start to test it again.", err}
}

func nativeSentence(err error) string {
	text := err.Error()
	return strings.ToUpper(text[:1]) + strings.TrimSuffix(text[1:], ".") + "."
}

// nativeJoin is errors.Join, but leaves a single error as it is.
func nativeJoin(a, b error) error {
	switch {
	case a == nil || a == b:
		return b
	case b == nil:
		return a
	}
	return errors.Join(a, b)
}
