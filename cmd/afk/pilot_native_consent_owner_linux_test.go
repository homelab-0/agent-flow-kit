package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

func TestPilotNativeConsentRefusedGrant(t *testing.T) {
	for name, set := range map[string]func(*consentFixture, error){
		"not made":        func(f *consentFixture, err error) { f.refused = err },
		"already refused": func(f *consentFixture, err error) { f.revoked = err },
	} {
		t.Run(name, func(t *testing.T) {
			f := newConsentFixture(t)
			f.offer(consentTerms, headset, "")
			first := f.view().ConsentID
			set(f, errors.New("no clock"))
			if f.hit("start "+strconv.Itoa(first)) != nil || f.session != nil {
				t.Fatal("started without permission")
			}
			if v := f.want("Ready", true); v.ConsentID <= first || v.Detail != "no clock" {
				t.Fatalf("offered %d %q after %d", v.ConsentID, v.Detail, first)
			}
			if f.hit("start "+strconv.Itoa(first)) != nil || f.grants != 1 {
				t.Fatal("a held key asked for permission again")
			}
			set(f, nil)
			if f.hit("start "+strconv.Itoa(f.view().ConsentID)) == nil {
				t.Fatal("the new offer does not work")
			}
		})
	}
}

func TestPilotNativeConsentAsksOnlyWhatFits(t *testing.T) {
	f := newConsentFixture(t)
	s := f.begin(headset)
	if f.ask(s.ctx, s, "too early") != nil {
		t.Fatal("asked before the microphone was open")
	}
	f.open(s, headset)
	for _, query := range []string{"", " ", "\n \n", "\u200b", "bad \xff", strings.Repeat("k", 2000), strings.Repeat("\\", 1000)} {
		if f.ask(s.ctx, s, query) != nil || f.view().Approval != "" {
			t.Fatalf("asked about %.20q", query)
		}
	}
	over, cancel := context.WithCancel(s.ctx)
	open := f.question(s.ctx, s, "keyboards")
	cancel()
	if f.ask(over, s, "late") != nil || f.asked != open || isDecided(open) {
		t.Fatal("a request that is over changed the question")
	}
}

// What a session displays can't change what a press would count for.
func TestPilotNativeConsentDisplayGrantsNothing(t *testing.T) {
	f := newConsentFixture(t)
	everything := companion.View{State: "Ready", Microphone: "Other", Scope: "Other", Transcript: "t", Detail: "d", Route: "r",
		ApprovalID: 90, Approval: "Other", ConsentID: 91, Level: 0.5, Active: true, Muted: true, Working: true}
	set := func(v *companion.View) { *v = everything }
	if f.update(nil, set) || f.view().Detail != "" {
		t.Fatal("updated without a session")
	}
	s := f.begin(headset)
	if !f.update(s, set) {
		t.Fatal("not updated")
	}
	want := companion.View{State: "Starting", Microphone: headset.Name, Scope: consentTerms, Transcript: "t", Detail: "d", Route: "r"}
	if v := f.view(); v != want {
		t.Fatalf("starting shows %+v", v)
	}
	f.open(s, headset)
	q := f.question(s.ctx, s, "keyboards")
	everything.State = "Working"
	f.update(s, set)
	want.State, want.Active, want.Level, want.Muted, want.Working = "Working", true, 0.5, true, true
	want.ApprovalID, want.Approval = q.id, q.text
	if v := f.view(); v != want {
		t.Fatalf("the session shows %+v", v)
	}
	f.hit("allow 90")
	if f.hit("start 91") != nil || isDecided(q) {
		t.Fatal("an ID that was only displayed counts")
	}
	// Opening again after a mute keeps the display, and needs the same source.
	if !f.open(s, headset) || f.view().State != "Working" {
		t.Fatalf("opened again as %+v", f.view())
	}
	if f.open(s, voice.Input{ID: "other", Name: headset.Name}) || s.ctx.Err() == nil {
		t.Fatal("another source was opened after a mute")
	}
}

// A wait ends without any press once its session or its request is over.
func TestPilotNativeConsentWaitEnds(t *testing.T) {
	for _, over := range []string{"session", "request"} {
		t.Run(over, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newConsentFixture(t)
				s := f.listening()
				ctx, end := context.WithCancel(t.Context())
				defer end()
				if over == "session" {
					end = s.end // as when its time is up
				}
				q := f.question(ctx, s, "keyboards")
				returned := make(chan struct{})
				go func() { q.wait(); close(returned) }()
				synctest.Wait()
				select {
				case <-returned:
					t.Fatal("the wait ended without an answer")
				default:
				}
				end()
				<-returned
				f.hit("allow " + strconv.Itoa(q.id))
				if q.allowed || f.use(q, q.query) {
					t.Fatal("approved too late")
				}
			})
		})
	}
	f := newConsentFixture(t)
	s := f.listening()
	q := f.question(t.Context(), s, "keyboards")
	f.hit("allow " + strconv.Itoa(q.id))
	s.end()
	if f.use(q, q.query) {
		t.Fatal("an approval was used after its session was over")
	}
}

func TestPilotNativeConsentSendNeverWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // a wait would be a deadlock here
		f := newConsentFixture(t)
		views := make(chan companion.View, 1)
		for i := range 5 {
			f.offer(consentTerms, headset, strconv.Itoa(i))
			f.send(views)
		}
		if v := <-views; v != f.view() || v.Detail != "4" {
			t.Fatalf("sent %+v", v)
		}
		f.send(make(chan companion.View)) // nobody is there
		f.close()
		f.send(views)
		if len(views) != 0 {
			t.Fatal("sent a view after the end")
		}
	})
}

// consentDesk is an owner as nativeConsent expects it: one lock around everything.
// It also keeps its own record of what every ID stood for.
type consentDesk struct {
	*testing.T
	mu       sync.Mutex
	c        *nativeConsent
	views    chan companion.View
	sent     companion.View // the last one
	scope    string
	found    voice.Input
	sessions sync.WaitGroup
	run      func(*nativeSession) // in a goroutine of its own, for every Start

	offers   map[int]string // terms and source by ID
	allowed  map[int]bool   // IDs with an Allow that came while they were asked
	running  int
	started  int
	searched []string
}

func newConsentDesk(t *testing.T, ctx context.Context) *consentDesk {
	return &consentDesk{T: t, c: newNativeConsent(ctx, 0), views: make(chan companion.View, 1),
		scope: consentTerms, found: headset, offers: map[int]string{}, allowed: map[int]bool{}}
}

// locked is every change: under the lock, with the new view sent before it ends.
func (d *consentDesk) locked(f func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f()
	if v := d.c.view(); v != d.sent {
		d.sent = v
		d.c.send(d.views)
	}
}

// list offers what is there now. The caller has the lock.
func (d *consentDesk) list() {
	d.c.offer(d.scope, d.found, "")
	if id, now := d.c.offered, d.scope+"\n"+d.found.ID; id != 0 {
		if before, ok := d.offers[id]; ok && before != now {
			d.Errorf("offer %d is for %q and for %q", id, before, now)
		}
		d.offers[id] = now
	}
}

// click is the action callback.
func (d *consentDesk) click(word string) (do nativeDo) {
	d.locked(func() {
		verb, id, _ := strings.Cut(word, " ")
		n, _ := strconv.Atoi(id)
		if verb == "allow" && d.c.view().ApprovalID == n {
			d.allowed[n] = true
		}
		var s *nativeSession
		do, s = d.c.press(word, func() (context.Context, context.CancelFunc, error) {
			ctx, end := context.WithCancel(d.c.ctx)
			return ctx, end, nil
		})
		if do != nativeSetUp {
			return
		}
		if d.running++; d.running != 1 {
			d.Error("two sessions at once")
		}
		if d.offers[n] != d.scope+"\n"+s.input.ID {
			d.Errorf("Start %d is for %q, not for %q", n, d.offers[n], s.input.ID)
		}
		delete(d.offers, n) // a second Start with it is wrong
		d.started++
		d.sessions.Go(func() { d.run(s) })
	})
	return do
}

func (d *consentDesk) finish(s *nativeSession) {
	d.locked(func() {
		d.running--
		if !d.c.finish(s, "") {
			d.Error("the session was already gone")
		}
		d.list()
	})
}

// confirm is live.Options.ConfirmSearch for s.
func (d *consentDesk) confirm(ctx context.Context, s *nativeSession, query string) (ok bool) {
	var q *nativeQuestion
	d.locked(func() { q = d.c.ask(ctx, s, query) })
	if q == nil {
		return false
	}
	q.wait()
	d.locked(func() {
		if ok = d.c.use(q, query); ok && !d.allowed[q.id] {
			d.Errorf("nobody allowed %d", q.id)
		}
		delete(d.allowed, q.id)
	})
	return ok
}

// Many hands press everything they see, and what they saw before, while the
// source, the terms and the sessions change under them.
func TestPilotNativeConsentRaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, quit := context.WithCancel(t.Context())
		defer quit()
		d := newConsentDesk(t, ctx)
		twin := voice.Input{ID: "twin", Name: headset.Name}
		queries := 0
		d.run = func(s *nativeSession) {
			defer d.finish(s)
			for range 4 {
				var opened bool
				var query string
				d.locked(func() {
					if opened = d.c.open(s, d.found); opened && s.input != d.found {
						t.Error("opened another source")
					}
					queries++
					query = fmt.Sprint("query ", queries)
				})
				if !opened {
					return
				}
				if d.confirm(s.ctx, s, query) {
					d.locked(func() { d.searched = append(d.searched, query) })
				}
			}
		}
		var hands sync.WaitGroup
		for hand := range 4 {
			hands.Go(func() {
				r := rand.New(rand.NewPCG(7, uint64(hand)))
				for {
					var v companion.View
					select {
					case <-ctx.Done():
						return
					case v = <-d.views:
					}
					switch r.IntN(12) {
					case 0:
						d.locked(func() { d.found = []voice.Input{headset, twin, {}}[r.IntN(3)]; d.list() })
					case 1:
						d.locked(func() { d.scope = consentTerms + strings.Repeat("!", r.IntN(2)); d.list() })
					case 2:
						d.click([]string{"stop", "end"}[r.IntN(2)])
					case 3:
						d.click("decline " + strconv.Itoa(v.ApprovalID))
					}
					for id := max(v.ConsentID, v.ApprovalID) - 2; id <= max(v.ConsentID, v.ApprovalID); id++ {
						if d.click("start "+strconv.Itoa(id)) == nativeLook {
							d.locked(d.list)
						}
						d.click("allow " + strconv.Itoa(id))
					}
					d.mu.Lock()
					enough := d.started >= 300 && len(d.searched) >= 300
					d.mu.Unlock()
					if enough {
						d.click("quit")
						quit()
					}
				}
			})
		}
		d.locked(d.list)
		hands.Wait()
		d.sessions.Wait()
		if d.running != 0 || d.c.session != nil || d.c.asked != nil || len(d.offers) == 0 {
			t.Fatalf("%d sessions left, question %v", d.running, d.c.asked)
		}
		slices.Sort(d.searched)
		if len(slices.Compact(d.searched)) != len(d.searched) {
			t.Fatal("one query was approved twice")
		}
	})
}

type consentBrowser struct {
	mu       sync.Mutex
	searched []string
}

func (b *consentBrowser) Home(context.Context) error      { return nil }
func (b *consentBrowser) Open(context.Context, int) error { return nil }
func (b *consentBrowser) Search(_ context.Context, query string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.searched = append(b.searched, query)
	return []string{"One", "Two"}, nil
}

// The spoken session gets each search approved by its own question.
func TestPilotNativeConsentSpokenSearch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, quit := context.WithCancel(t.Context())
		d, b := newConsentDesk(t, ctx), &consentBrowser{}
		var spoken *live.Session
		d.run = func(s *nativeSession) {
			defer d.finish(s)
			d.locked(func() { d.c.open(s, d.found) })
			l := live.New(s.ctx, live.Options{
				Browser:       b,
				ConfirmSearch: func(ctx context.Context, query string) bool { return d.confirm(ctx, s, query) },
				Publish: func(status live.Status) {
					d.locked(func() {
						d.c.update(s, func(v *companion.View) { v.State, v.Detail = status.State, status.Detail })
					})
				},
			})
			defer l.Close()
			spoken = l
			<-s.ctx.Done()
		}
		say := func(words string) companion.View {
			spoken.Onset()
			spoken.Final(words)
			synctest.Wait()
			return <-d.views
		}
		expect := func(what string, queries ...string) {
			t.Helper()
			synctest.Wait()
			if !slices.Equal(b.searched, queries) {
				t.Fatalf("%s: searched for %q, want %q", what, b.searched, queries)
			}
		}
		press := func(verb string, id int) { d.click(verb + " " + strconv.Itoa(id)) }

		d.locked(d.list)
		press("start", (<-d.views).ConsentID)
		synctest.Wait()

		const first, second = "mechanical keyboards", "wireless mechanical keyboards"
		one := say("Search for " + first)
		if !strings.HasSuffix(one.Approval, "\n"+first) {
			t.Fatalf("the panel shows %+v", one)
		}
		expect("before an answer")
		press("allow", one.ApprovalID)
		press("allow", one.ApprovalID)
		expect("allowed", first)

		two := say("Search for " + first)
		press("allow", one.ApprovalID)
		expect("the same words again", first)
		if two.ApprovalID <= one.ApprovalID || two.Approval != one.Approval {
			t.Fatalf("the panel shows %+v", two)
		}
		three := say("Search for " + second)
		press("allow", two.ApprovalID)
		expect("allowed the request before", first)
		press("decline", three.ApprovalID)
		press("allow", three.ApprovalID)
		expect("declined", first)

		four := say("Search for " + second)
		// Stop is pressed before the approval could be used.
		d.mu.Lock()
		d.c.press("allow "+strconv.Itoa(four.ApprovalID), nil)
		do, s := d.c.press("stop", nil)
		d.mu.Unlock()
		if do != nativeInterrupt || s != d.c.session {
			t.Fatalf("Stop gave %v", do)
		}
		spoken.Stop()
		expect("stopped", first)

		say("") // the words that Stop cut off
		five := say("Search for " + second)
		press("allow", five.ApprovalID)
		expect("after Stop", first, second)

		six := say("Search for " + first)
		d.locked(func() { d.found = voice.Input{ID: "twin", Name: headset.Name}; d.list() })
		press("allow", six.ApprovalID)
		expect("another microphone", first, second)
		d.sessions.Wait()
		if v := <-d.views; v.State != "Ready" || v.ConsentID <= six.ApprovalID || v.Active {
			t.Fatalf("the panel shows %+v", v)
		}
		quit()
	})
}

// Nothing from the setup is left once the microphone is open, neither its "Mic off" nor
// what a caller wrote too early. Opening again changes nothing that is shown.
func TestPilotNativeConsentOpensAfresh(t *testing.T) {
	for name, early := range map[string]*companion.View{
		"untouched": nil,
		"written": {State: "Working", Transcript: "early", Detail: "Press the key. Mic off.", Route: "early", Level: 0.5,
			Muted: true, Working: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newConsentFixture(t)
			s := f.begin(headset)
			if v := f.want("Starting", false); v.Active || !strings.Contains(v.Detail, "Mic off.") {
				t.Fatalf("starting shows %+v", v)
			}
			if early != nil && !f.update(s, func(v *companion.View) { *v = *early }) {
				t.Fatal("not updated")
			}
			f.open(s, headset)
			want := companion.View{State: "Listening", Microphone: headset.Name, Scope: consentTerms, Active: true}
			if v := f.view(); v != want {
				t.Fatalf("listening shows %+v", v)
			}
			q := f.question(s.ctx, s, "keyboards")
			f.update(s, func(v *companion.View) {
				v.State, v.Transcript, v.Detail, v.Route = "Thinking", "find keyboards", "An answer.", "local"
				v.Muted, v.Working = true, true
			})
			before := f.view()
			for range 2 {
				if !f.open(s, headset) || f.view() != before || f.asked != q || isDecided(q) {
					t.Fatalf("%+v became %+v", before, f.view())
				}
			}
		})
	}
}

// A check that refuses stops everything new at once. The display and an open question only
// follow when the owner acts, as the comment of nativeConsent asks.
func TestPilotNativeConsentLostPermission(t *testing.T) {
	refused, ended := errors.New("slept"), false
	f := newConsentFixture(t)
	f.offer(consentTerms, headset, "")
	if do, _ := f.press("start "+strconv.Itoa(f.view().ConsentID), func() (context.Context, context.CancelFunc, error) {
		return turn.WithCheck(f.ctx, func() error { return refused }), func() { ended = true }, nil
	}); do != nativeNothing || !ended {
		t.Fatal("a refused permission was not ended")
	}
	s := f.begin(headset)
	f.revoked = refused
	if f.open(s, headset) || f.view().Active || f.update(s, func(*companion.View) { t.Error("updated") }) {
		t.Fatalf("opened without permission: %+v", f.view())
	}
	f.want("Starting", false)
	f.revoked = nil
	f.open(s, headset)
	q := f.question(s.ctx, s, "keyboards")
	before := f.view()
	f.revoked = refused
	if f.open(s, headset) || f.open(s, voice.Input{}) || f.ask(t.Context(), s, "mice") != nil ||
		f.update(s, func(*companion.View) { t.Error("updated") }) || f.view() != before || isDecided(q) {
		t.Fatalf("goes on without permission: %+v", f.view())
	}
	f.hit("allow " + strconv.Itoa(q.id))
	if v := f.view(); q.allowed || !isDecided(q) || v.Approval != "" {
		t.Fatalf("allowed without permission: %+v", v)
	}
	f.stop("The computer slept.")
	if v := f.want("Interrupted", false); v.Detail != "The computer slept." || s.ctx.Err() == nil {
		t.Fatalf("shows %+v", v)
	}
	f.stop("Later.")
	if v := f.view(); v.Detail != "The computer slept." {
		t.Fatalf("the reason became %q", v.Detail)
	}
}

// The real session publishes nothing before the first sound, so what the panel shows until
// then is up to open. When permission ends during a question, its owner says why.
func TestPilotNativeConsentSpokenStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, quit := context.WithCancel(t.Context())
		defer quit()
		d, b := newConsentDesk(t, ctx), &consentBrowser{}
		var spoken *live.Session
		var current *nativeSession
		closing, closed := context.WithCancel(t.Context())
		defer closed()
		d.run = func(s *nativeSession) {
			defer d.finish(s)
			l := live.New(s.ctx, live.Options{
				Browser:       b,
				ConfirmSearch: func(ctx context.Context, query string) bool { return d.confirm(ctx, s, query) },
				Publish: func(status live.Status) {
					d.locked(func() {
						d.c.update(s, func(v *companion.View) {
							v.State, v.Transcript, v.Detail = status.State, status.Transcript, status.Detail
						})
					})
				},
			})
			defer l.Close()
			d.locked(func() { spoken, current = l, s; d.c.open(s, d.found) })
			<-s.ctx.Done()
			d.locked(func() { d.c.stop("The time is up.") })
			<-closing.Done()
		}
		shows := func(state, detail string) (v companion.View) {
			t.Helper()
			synctest.Wait()
			if d.locked(func() { v = d.c.view() }); v.State != state || v.Detail != detail || v.Muted {
				t.Fatalf("shows %+v, not %q with %q", v, state, detail)
			}
			return v
		}
		say := func(words string) { spoken.Onset(); spoken.Final(words) }

		d.locked(d.list)
		d.click("start " + strconv.Itoa(shows("Ready", "").ConsentID))
		if v := shows("Listening", ""); !v.Active { // nobody has spoken yet
			t.Fatalf("shows %+v", v)
		}
		spoken.Onset()
		shows("Hearing", "")
		spoken.Final("") // only a noise
		shows("Listening", "")
		say("Search for keyboards")
		synctest.Wait()
		d.click("allow " + strconv.Itoa(d.sent.ApprovalID))
		const reply = "I found 2 results for keyboards."
		shows("Listening", reply)
		d.locked(func() { // as after a mute
			if !d.c.open(current, d.found) {
				t.Error("not opened again")
			}
		})
		shows("Listening", reply)

		say("Search for mice")
		synctest.Wait()
		id := d.sent.ApprovalID
		if id == 0 {
			t.Fatalf("not asked: %+v", d.sent)
		}
		current.end() // as when its time is up, without a press
		if v := shows("Interrupted", "The time is up."); v.Approval != "" || v.ConsentID != 0 {
			t.Fatalf("shows %+v", v)
		}
		d.click("allow " + strconv.Itoa(id))
		say("Search for mice")
		shows("Interrupted", "The time is up.")
		closed()
		if v := shows("Ready", ""); v.Active || !slices.Equal(b.searched, []string{"keyboards"}) {
			t.Fatalf("shows %+v after %q", v, b.searched)
		}
	})
}
