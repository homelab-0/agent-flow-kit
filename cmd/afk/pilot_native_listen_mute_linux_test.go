package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// mutedTalk is a listener with a real session. Its recorders, which stand for the
// transcriber too, exit only when the test says so. The log of the stand-in has only
// the microphone, because the session is another one.
type mutedTalk struct {
	*nativeStandIn
	browser *inertBrowser
	session *live.Session
	approve chan bool              // answers one question, however late
	publish atomic.Pointer[func()] // runs once, under the state lock of the session
	check   atomic.Pointer[func()] // runs once, during the next permission check
}

// newMutedTalk starts one. Only a session that reads aloud hears echoes.
func newMutedTalk(t *testing.T, aloud bool) (*mutedTalk, *nativeRecording) {
	t.Helper()
	c := &mutedTalk{browser: &inertBrowser{load: make(chan struct{})}, approve: make(chan bool)}
	once := func(p *atomic.Pointer[func()]) {
		if f := p.Swap(nil); f != nil {
			(*f)()
		}
	}
	options := live.Options{
		Browser: c.browser,
		ConfirmSearch: func(_ context.Context, query string) bool {
			c.browser.note("ask " + query)
			return <-c.approve
		},
		Publish: func(live.Status) { once(&c.publish) },
	}
	if aloud {
		options.Speak = func(ctx context.Context, _ string) error {
			c.browser.note("reads")
			<-ctx.Done()
			c.browser.note("silent")
			return ctx.Err()
		}
	}
	c.session = live.New(t.Context(), options)
	c.nativeStandIn = standIn(c.session)
	c.linger = true
	r := c.start(t, turn.WithCheck(t.Context(), func() error { once(&c.check); return nil }))
	t.Cleanup(func() {
		c.newest().end <- nil
		c.session.Close()
	})
	return c, r
}

func (c *mutedTalk) say(events ...voice.Event) {
	for _, e := range events {
		c.newest().emit(e)
	}
	synctest.Wait()
}

func words(s string) voice.Event { return voice.Event{Final: s} }

// Words that a mute cuts off may be a Stop. So work ends while the recorder and the
// transcriber are still busy. A mute at a quiet moment leaves it alone. The first
// request after either counts.
func TestPilotNativeListenMuteStopsFirst(t *testing.T) {
	for name, tc := range map[string]struct {
		heard []voice.Event
		cut   bool
	}{
		"silence":       {nil, false},
		"a level":       {[]voice.Event{{Level: 0.5}}, false},
		"a noise":       {[]voice.Event{soundStarts, soundIsNoise}, false},
		"a sound":       {[]voice.Event{soundStarts}, true},
		"a joined one":  {[]voice.Event{soundStarts, soundGoesOn}, true},
		"after a noise": {[]voice.Event{soundStarts, soundIsNoise, soundStarts}, true},
	} {
		for _, back := range []bool{false, true} { // unmuted before the recorder exits
			for _, key := range []bool{false, true} { // Stop is pressed in between
				if key && !tc.cut {
					continue // that one discards the next words, as documented
				}
				t.Run(fmt.Sprint(name, ", back ", back, ", key ", key), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						c, r := newMutedTalk(t, false)
						c.say(soundStarts, words("Open Google."))
						c.browser.expect(t, "home")
						c.say(tc.heard...)
						c.logged()

						c.SetMuted(true)
						c.SetMuted(!back)
						want := ""
						if tc.cut {
							want = "cancelled"
						}
						c.browser.expect(t, want)
						c.expect(t, "stopping") // so the recorder is still there
						if key {
							c.session.Stop()
						}
						c.say(soundStarts, words("Open Google.")) // too late
						time.Sleep(time.Minute)
						c.browser.expect(t, "")
						c.expect(t, "")

						r.end <- r.ctx.Err()
						if back {
							c.expect(t, "off, lookup, starting, record")
						} else {
							c.expect(t, "off")
							c.SetMuted(false)
							c.expect(t, "lookup, starting, record")
						}
						if !tc.cut {
							c.browser.load <- struct{}{}
							c.browser.expect(t, "done")
						}
						c.say(soundStarts, words("Open Google."))
						c.browser.expect(t, "home")
						c.browser.load <- struct{}{}
						c.browser.expect(t, "done")
					})
				})
			}
		}
	}
}

// Lost words may have been a Stop, also if they were perhaps an echo. So nothing can
// refer to the search before them.
func TestPilotNativeListenMuteForgetsSearch(t *testing.T) {
	const second, wireless = "Open the second result.", "Actually, focus on wireless ones."
	for _, tc := range []struct {
		name       string
		echo, cut  bool
		next, want string // it only reads that it needs a new search
	}{
		{"quiet", false, false, second, "open"},
		{"quiet, correction", false, false, wireless, "ask wireless mechanical keyboards"},
		{"sound", false, true, second, ""},
		{"sound, correction", false, true, wireless, ""},
		{"echo", true, true, second, "reads"},
		{"echo, correction", true, true, wireless, "reads"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, r := newMutedTalk(t, tc.echo)
				c.say(soundStarts, words("Search for mechanical keyboards."))
				c.browser.expect(t, "ask mechanical keyboards")
				c.approve <- true
				c.browser.expect(t, "search mechanical keyboards")
				c.browser.load <- struct{}{}
				if tc.echo {
					c.browser.expect(t, "done, reads")
				} else {
					c.browser.expect(t, "done")
				}
				if tc.cut {
					c.say(soundStarts)
				}
				c.SetMuted(true)
				if tc.echo {
					c.browser.expect(t, "silent") // before the recorder exits
				}
				r.end <- r.ctx.Err()
				synctest.Wait()
				c.SetMuted(false)
				synctest.Wait()
				c.say(soundStarts, words(tc.next))
				c.browser.expect(t, tc.want)
				if strings.HasPrefix(tc.want, "ask") {
					c.approve <- false
					c.browser.expect(t, "")
				}
			})
		})
	}
}

// A question that a cut-off sound may have answered with a Stop is off the table.
func TestPilotNativeListenMuteEndsApproval(t *testing.T) {
	for _, cut := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c, r := newMutedTalk(t, false)
			c.say(soundStarts, words("Search for mechanical keyboards."))
			c.browser.expect(t, "ask mechanical keyboards")
			if cut {
				c.say(soundStarts)
			}
			c.SetMuted(true)
			synctest.Wait()
			c.approve <- true // the recorder is still there
			if !cut {
				c.browser.expect(t, "search mechanical keyboards")
				c.browser.load <- struct{}{}
				c.browser.expect(t, "done")
			}
			r.end <- r.ctx.Err()
			c.SetMuted(false)
			c.browser.expect(t, "")
			c.say(soundStarts, words("Search for radios."))
			c.browser.expect(t, "ask radios") // every search asks
			c.approve <- false
			c.browser.expect(t, "")
		})
	}
}

// The person mutes while a callback runs. Until it gives the event to the session, the
// words are lost. After that they count. The mute returns at once in both cases, also
// while the session has its lock.
func TestPilotNativeListenMuteDuringCallback(t *testing.T) {
	type events = []voice.Event
	for _, tc := range []struct {
		name   string
		before events // while the browser opens Google
		event  voice.Event
		inside bool   // the session already has it
		want   string // from the browser, before the recorder exits
	}{
		{"checked, level", nil, voice.Event{Level: 1}, false, ""},
		{"checked, level during a sound", events{soundStarts}, voice.Event{Level: 1}, false, "cancelled"},
		{"checked, onset", nil, soundStarts, false, "cancelled"},
		{"checked, joined", events{soundStarts}, soundGoesOn, false, "cancelled"},
		{"checked, words", events{soundStarts}, words("Open Google."), false, "cancelled"},
		{"checked, noise", events{soundStarts}, soundIsNoise, false, "cancelled"},
		{"checked, too long", events{soundStarts}, soundTooLong, false, "cancelled"},
		{"inside, onset", nil, soundStarts, true, "cancelled"},
		{"inside, joined", events{soundStarts}, soundGoesOn, true, "cancelled"},
		{"inside, words", events{soundStarts}, words("Open Google."), true, "cancelled, home"},
		{"inside, noise", events{soundStarts}, soundIsNoise, true, ""},
		{"inside, too long", events{soundStarts}, soundTooLong, true, "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, r := newMutedTalk(t, false)
				c.say(soundStarts, words("Open Google."))
				c.browser.expect(t, "home")
				c.say(tc.before...)
				mute, during := func() { c.SetMuted(true) }, &c.check
				if tc.inside {
					during = &c.publish
				}
				during.Store(&mute)
				c.say(tc.event)
				if during.Load() != nil || r.ctx.Err() == nil {
					t.Fatal("not muted")
				}
				c.browser.expect(t, tc.want)
				if log := c.logged(); strings.Contains(log, "off") {
					t.Fatal(log)
				}
				r.end <- r.ctx.Err()
				c.expect(t, "off")
				if tc.want == "" || strings.HasSuffix(tc.want, "home") {
					c.browser.load <- struct{}{} // that work goes on
					c.browser.expect(t, "done")
				}
				c.SetMuted(false)
				synctest.Wait()
				c.say(soundStarts, words("Open Google."))
				c.browser.expect(t, "home")
			})
			if tc.inside {
				return
			}
			synctest.Test(t, func(t *testing.T) { // the session gets a Stop instead of the event
				f, mute := standIn(nil), atomic.Bool{}
				f.linger = true
				r := f.start(t, turn.WithCheck(t.Context(), func() error {
					if mute.Load() {
						f.SetMuted(true)
					}
					return nil
				}))
				for _, e := range tc.before {
					r.emit(e)
				}
				synctest.Wait()
				f.logged()
				mute.Store(true)
				r.emit(tc.event)
				if tc.want == "" {
					f.expect(t, "stopping")
				} else {
					f.expect(t, "stop, stopping")
				}
				mute.Store(false)
				r.end <- r.ctx.Err()
				f.SetMuted(false)
				synctest.Wait()
				f.logged()
				f.SetMuted(true)
				f.expect(t, "stopping") // the lost sound counts only once
				f.newest().end <- nil
			})
		})
	}
}

// Of all that can come together while a recorder exits, Run returns the first of a
// refusal that a callback has seen, the end of ctx, a refusal, and a failure of the
// microphone. A mute hides none of them.
func TestPilotNativeListenPrecedence(t *testing.T) {
	refusal, broken := errors.New("permission ended"), errors.New("unplugged")
	for _, tc := range []struct {
		name                      string
		seen, end, refused, fails bool
		want                      error
	}{
		{"seen refusal", true, false, false, false, refusal}, // permission has returned
		{"seen refusal, failure", true, false, false, true, refusal},
		{"seen refusal, end, failure", true, true, false, true, refusal},
		{"end, failure", false, true, false, true, context.Canceled},
		{"end, refusal, failure", false, true, true, true, context.Canceled},
		{"refusal, failure", false, false, true, true, refusal},
		{"failure", false, false, false, true, broken},
	} {
		for _, mute := range []bool{false, true} {
			t.Run(fmt.Sprint(tc.name, ", muted ", mute), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					var refused atomic.Bool
					f := standIn(nil)
					f.linger = true
					r := f.start(t, turn.WithCheck(ctx, func() error {
						if refused.Load() {
							return refusal
						}
						return nil
					}))
					r.emit(soundStarts)
					if tc.seen {
						refused.Store(true)
						r.emit(voice.Event{Level: 1})
						refused.Store(false)
					}
					if mute {
						f.SetMuted(true)
						synctest.Wait()
					}
					if tc.end {
						cancel()
					}
					refused.Store(tc.refused)
					synctest.Wait()
					err := r.ctx.Err()
					if tc.fails {
						err = broken
					}
					r.end <- err
					f.ended(t, tc.want)
					if log := f.logged(); !strings.HasSuffix(log, "off, stop, final <>") {
						t.Fatal(log)
					}
				})
			})
		}
	}
}

// A mute also ends the question for the default input. That is no failure, and no
// words are lost.
func TestPilotNativeListenMuteEndsLookup(t *testing.T) {
	for _, back := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			f := standIn(nil)
			answers := f.lookup
			var asked atomic.Int32
			f.lookup = func(ctx context.Context) (voice.Input, error) {
				if asked.Add(1) > 1 {
					return answers(ctx)
				}
				f.note("asks")
				<-ctx.Done()
				f.note("gives up")
				return voice.Input{}, ctx.Err()
			}
			ctx, cancel := context.WithCancel(t.Context())
			go func() { f.result <- f.Run(ctx) }()
			f.expect(t, "asks")
			f.SetMuted(true)
			if !back {
				f.expect(t, "gives up")
				time.Sleep(time.Hour)
				f.expect(t, "")
			}
			f.SetMuted(false)
			synctest.Wait()
			if log := strings.TrimPrefix(f.logged(), "gives up, "); log != "lookup, starting, record" {
				t.Fatal(log)
			}
			cancel()
			f.ended(t, context.Canceled)
		})
	}
}

// Whatever a storm of mutes cuts off, no search runs, no two recorders overlap, each
// is shown as closed, and the first request after it counts.
func TestPilotNativeListenMuteStorm(t *testing.T) {
	for range 20 {
		synctest.Test(t, func(t *testing.T) {
			c, first := newMutedTalk(t, false)
			calm := c.listen
			var over atomic.Bool
			var open atomic.Int32
			close(c.browser.load)
			close(c.approve) // which denies
			c.listen = func(ctx context.Context, tr voice.Transcriber, emit func(voice.Event)) error {
				if open.Add(1) != 1 {
					t.Error("two recorders")
				}
				defer open.Add(-1)
				if over.Load() {
					return calm(ctx, tr, emit)
				}
				for i := 0; ctx.Err() == nil; i++ {
					emit([]voice.Event{soundStarts, {Partial: "Open"}, words("Open Google."), soundStarts, soundGoesOn,
						words("Search for radios."), {Level: 0.5}, soundStarts, soundIsNoise}[i%9])
					time.Sleep(100 * time.Microsecond) // or the clock of the test stands still
				}
				return ctx.Err()
			}
			c.SetMuted(true)
			first.end <- first.ctx.Err()
			var wg sync.WaitGroup
			for range 2 {
				wg.Go(func() {
					for i := range 60 {
						c.SetMuted(i%2 == 1)
						if i%8 == 0 {
							time.Sleep(time.Millisecond) // lets a recorder start
						}
					}
				})
			}
			wg.Wait()
			c.SetMuted(true)
			time.Sleep(time.Second) // for a recorder between two events
			synctest.Wait()
			c.browser.mu.Lock()
			did := strings.Join(c.browser.log, ", ")
			c.browser.log = nil
			c.browser.mu.Unlock()
			if strings.Contains(did, "search") {
				t.Error("searched without approval")
			}
			shown := "off" // newMutedTalk has already taken the first "starting"
			for _, s := range strings.Split("starting, "+c.logged(), ", ") {
				if s != "starting" && s != "off" {
					continue
				}
				if s == shown {
					t.Error("shown twice:", s)
				}
				shown = s
			}
			if shown != "off" || open.Load() != 0 {
				t.Error("not closed")
			}
			over.Store(true)
			c.SetMuted(false)
			synctest.Wait()
			c.say(soundStarts, words("Open Google."))
			c.browser.expect(t, "home, done")
		})
	}
}
