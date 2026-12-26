package main

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

const consentTerms = "Listen on this mic. Google receives searches."

var headset = voice.Input{ID: "alsa_input.usb-1", Name: "Headset"}

// consentFixture drives the state from one goroutine, so it needs no lock.
type consentFixture struct {
	*nativeConsent
	t       *testing.T
	quit    context.CancelFunc
	grants  int   // how many were made
	refused error // by grant
	revoked error // by the permission check of every grant
}

func newConsentFixture(t *testing.T) *consentFixture {
	ctx, quit := context.WithCancel(t.Context())
	return &consentFixture{nativeConsent: newNativeConsent(ctx, 0), t: t, quit: quit}
}

func (f *consentFixture) grant() (context.Context, context.CancelFunc, error) {
	f.grants++
	if f.refused != nil {
		return nil, nil, f.refused
	}
	ctx, end := context.WithCancel(f.ctx)
	return turn.WithCheck(ctx, func() error { return f.revoked }), end, nil
}

// hit presses and returns the session that is left to set up or interrupt.
func (f *consentFixture) hit(word string) *nativeSession {
	f.t.Helper()
	do, s := f.press(word, f.grant)
	if (do == nativeSetUp || do == nativeInterrupt) != (s != nil) {
		f.t.Fatalf("%q gave %v with session %v", word, do, s)
	}
	return s
}

func (f *consentFixture) want(state string, offered bool) companion.View {
	f.t.Helper()
	v := f.view()
	if v.State != state || (v.ConsentID != 0) != offered {
		f.t.Fatalf("the panel has %q and offer %d, want %q and an offer: %v", v.State, v.ConsentID, state, offered)
	}
	if offered && (v.Active || v.Working || v.Approval != "" || v.ApprovalID != 0) {
		f.t.Fatalf("an offer beside something else: %+v", v)
	}
	return v
}

// begin offers in and presses Start.
func (f *consentFixture) begin(in voice.Input) *nativeSession {
	f.t.Helper()
	if !f.offer(consentTerms, in, "") {
		f.t.Fatal("nothing was offered")
	}
	s := f.hit("start " + strconv.Itoa(f.view().ConsentID))
	if s == nil || s.input != in || s.ctx.Err() != nil {
		f.t.Fatalf("Start gave %+v", s)
	}
	return s
}

func (f *consentFixture) listening() *nativeSession {
	f.t.Helper()
	s := f.begin(headset)
	if !f.open(s, headset) {
		f.t.Fatal("the microphone may not open")
	}
	return s
}

func (f *consentFixture) question(ctx context.Context, s *nativeSession, query string) *nativeQuestion {
	f.t.Helper()
	q := f.ask(ctx, s, query)
	if q == nil {
		f.t.Fatalf("%q was not asked", query)
	}
	if v := f.view(); v.ApprovalID != q.id || v.Approval != q.text || !strings.HasSuffix(v.Approval, "\n"+query) {
		f.t.Fatalf("the panel asks %d %q", v.ApprovalID, v.Approval)
	}
	return q
}

func isDecided(q *nativeQuestion) bool {
	select {
	case <-q.decided:
		return true
	default:
		return false
	}
}

func TestPilotNativeConsentStartsOnce(t *testing.T) {
	f := newConsentFixture(t)
	f.want("Starting", false)
	for _, word := range []string{"start 0", "start 1"} {
		if do, s := f.press(word, f.grant); do != nativeNothing || s != nil {
			t.Fatalf("%q gave %v without an offer", word, do)
		}
	}
	f.offer(consentTerms, headset, "Hello")
	v := f.want("Ready", true)
	if v.Scope != consentTerms || v.Microphone != headset.Name || v.Detail != "Hello" {
		t.Fatalf("offered %+v", v)
	}
	id := strconv.Itoa(v.ConsentID)
	for _, word := range []string{"", "start", "start ", "start  " + id, "start +" + id, "start 0" + id, "start " + id + " ", "start " + id + "\n",
		"start " + id + " " + id, "Start " + id, "start -" + id, "start 0x" + id, "start 0", "start 2", "allow " + id, "decline " + id, "shown", "mute", "stop", "end"} {
		if f.hit(word) != nil {
			t.Fatalf("%q started a session", word)
		}
	}
	if f.grants != 0 || f.view() != v {
		t.Fatalf("%d grants and %+v after words that mean nothing", f.grants, f.view())
	}
	s := f.hit("start " + id)
	if s == nil || s.input != headset {
		t.Fatalf("Start gave %+v", s)
	}
	f.want("Starting", false)
	for range 3 { // a key that is held, or presses that waited
		if f.hit("start "+id) != nil {
			t.Fatal("one offer started twice")
		}
	}
	if f.grants != 1 || s.ctx.Err() != nil {
		t.Fatalf("%d grants, session %v", f.grants, s.ctx.Err())
	}
	f.offer(consentTerms, headset, "")
	f.want("Starting", false)
	if s.ctx.Err() != nil {
		t.Fatal("the same offer ended its session")
	}
	if !f.finish(s, "Done.") || s.ctx.Err() == nil {
		t.Fatal("the session did not finish")
	}
	if v := f.want("Starting", false); v.Detail != "Done." {
		t.Fatalf("detail %q", v.Detail)
	}
	f.offer(consentTerms, headset, "")
	if again := f.want("Ready", true); again.ConsentID <= v.ConsentID || f.hit("start "+id) != nil {
		t.Fatalf("offer %d came again as %d", v.ConsentID, again.ConsentID)
	}
}

func TestPilotNativeConsentOfferIdentity(t *testing.T) {
	f := newConsentFixture(t)
	twin := voice.Input{ID: "alsa_input.usb-2", Name: headset.Name}
	last := 0
	for _, step := range []struct {
		name, scope, state string
		in                 voice.Input
		same               bool
	}{
		{"first", consentTerms, "Ready", headset, false},
		{"redraw", consentTerms, "Ready", headset, true},
		{"another source with this name", consentTerms, "Ready", twin, false},
		{"the first one again", consentTerms, "Ready", headset, false},
		{"other terms", consentTerms + " Chat is remote.", "Ready", headset, false},
		{"the first terms again", consentTerms, "Ready", headset, false},
		{"another name", consentTerms, "Ready", voice.Input{ID: headset.ID, Name: "Desk"}, false},
		{"none", consentTerms, "Unavailable", voice.Input{}, false},
		{"still none", consentTerms, "Unavailable", voice.Input{}, true},
		{"no ID", consentTerms, "Unavailable", voice.Input{Name: "Headset"}, true},
		{"no name", consentTerms, "Unavailable", voice.Input{ID: "a"}, true},
		{"back", consentTerms, "Ready", headset, false},
	} {
		if !f.offer(step.scope, step.in, step.name) {
			t.Fatalf("%s: not offered", step.name)
		}
		v := f.want(step.state, true)
		if v.Detail != step.name || v.Scope != step.scope {
			t.Fatalf("%s: offered %+v", step.name, v)
		}
		if step.same != (v.ConsentID == last) || v.ConsentID < last {
			t.Fatalf("%s: offer %d after %d", step.name, v.ConsentID, last)
		}
		if !step.same && last != 0 && f.hit("start "+strconv.Itoa(last)) != nil {
			t.Fatalf("%s: started from the offer before", step.name)
		}
		last = v.ConsentID
	}
	if f.offer(" \n", headset, "") || f.hit("start "+strconv.Itoa(last)) != nil || f.grants != 0 {
		t.Fatal("offered blank terms, or left the old ones")
	}
}

func TestPilotNativeConsentRetryOnlyLooks(t *testing.T) {
	f := newConsentFixture(t)
	f.offer(consentTerms, voice.Input{}, "No microphone.")
	word := "start " + strconv.Itoa(f.want("Unavailable", true).ConsentID)
	if do, s := f.press(word, f.grant); do != nativeLook || s != nil {
		t.Fatalf("Retry gave %v, %v", do, s)
	}
	f.want("Starting", false)
	if do, _ := f.press(word, f.grant); do != nativeNothing {
		t.Fatalf("a repeated Retry gave %v", do)
	}
	f.offer(consentTerms, headset, "")
	f.want("Ready", true)
	if do, _ := f.press(word, f.grant); do != nativeNothing || f.grants != 0 || f.session != nil {
		t.Fatalf("Retry gave %v and %d grants for a microphone it found", do, f.grants)
	}
}

// Whatever ends a session, nothing starts before its work has returned.
func TestPilotNativeConsentEndsSession(t *testing.T) {
	twin := voice.Input{ID: "alsa_input.usb-2", Name: headset.Name}
	for name, end := range map[string]func(*consentFixture, *nativeSession){
		"end":            func(f *consentFixture, _ *nativeSession) { f.hit("end") },
		"same name":      func(f *consentFixture, _ *nativeSession) { f.offer(consentTerms, twin, "") },
		"source gone":    func(f *consentFixture, _ *nativeSession) { f.offer(consentTerms, voice.Input{}, "") },
		"other terms":    func(f *consentFixture, _ *nativeSession) { f.offer("Anything.", headset, "") },
		"opens the twin": func(f *consentFixture, s *nativeSession) { f.open(s, twin) },
		"look failed":    func(f *consentFixture, s *nativeSession) { f.open(s, voice.Input{}) },
	} {
		for _, active := range []bool{false, true} {
			t.Run(name+"/active "+strconv.FormatBool(active), func(t *testing.T) {
				f := newConsentFixture(t)
				s := f.begin(headset)
				q := &nativeQuestion{}
				if active && f.open(s, headset) {
					q = f.question(s.ctx, s, "keyboards")
				}
				end(f, s)
				if s.ctx.Err() == nil || active && !isDecided(q) {
					t.Fatal("the session or its question goes on")
				}
				if v := f.want("Interrupted", false); v.Active != active || v.Detail == "" || v.Approval != "" {
					t.Fatalf("the panel shows %+v while the session closes", v)
				}
				if f.open(s, headset) || f.ask(s.ctx, s, "q") != nil || f.update(s, func(*companion.View) { t.Error("updated") }) {
					t.Fatal("the session can still act")
				}
				if f.offer(consentTerms, headset, "") || f.hit("start "+strconv.Itoa(f.serial)) != nil {
					t.Fatal("another session before this one closed")
				}
				if !f.finish(s, "") || f.finish(s, "") {
					t.Fatal("a session must finish once")
				}
				next := f.begin(headset)
				if f.finish(s, "") || f.open(s, headset) || next.ctx.Err() != nil {
					t.Fatal("the old session changed the new one")
				}
			})
		}
	}
}

func TestPilotNativeConsentStop(t *testing.T) {
	f := newConsentFixture(t)
	s := f.begin(headset)
	if do, _ := f.press("stop", f.grant); do != nativeNothing || s.ctx.Err() == nil {
		t.Fatalf("Stop gave %v and left the setup running", do)
	}
	f.finish(s, "")
	s = f.listening()
	q := f.question(s.ctx, s, "wireless keyboards")
	f.hit("allow " + strconv.Itoa(q.id))
	if do, got := f.press("stop", f.grant); do != nativeInterrupt || got != s || s.ctx.Err() != nil {
		t.Fatalf("Stop gave %v, %v", do, got)
	}
	if f.use(q, "wireless keyboards") {
		t.Fatal("an approval from before Stop was used")
	}
	f.question(s.ctx, s, "wireless keyboards") // the session goes on
}

func TestPilotNativeConsentApprovesOneSearch(t *testing.T) {
	f := newConsentFixture(t)
	s := f.listening()
	const query = "mechanical  keyboards \\ \u05d0"
	q := f.question(s.ctx, s, query)
	id := strconv.Itoa(q.id)
	for _, word := range []string{"allow", "allow ", "allow 0", "allow 0" + id, "allow +" + id, "allow " + id + " ", "Allow " + id, "allow " + id + "x",
		"allow  " + id, "decline", "decline 0", "decline " + id + "\r", "yes " + id, "start " + id, "allow " + strconv.Itoa(q.id-1), "allow " + strconv.Itoa(q.id+1)} {
		f.hit(word)
		if isDecided(q) || f.asked != q {
			t.Fatalf("%q answered the question", word)
		}
	}
	f.hit("allow " + id)
	q.wait()
	if v := f.view(); v.ApprovalID != 0 || v.Approval != "" || !isDecided(q) {
		t.Fatalf("still asking after Allow: %+v", v)
	}
	f.hit("allow " + id)
	f.hit("decline " + id)
	if !f.use(q, query) {
		t.Fatal("the approval does not count")
	}
	if f.use(q, query) {
		t.Fatal("one approval counted twice")
	}
	again := f.question(s.ctx, s, query) // the same words
	f.hit("allow " + id)
	if again.id <= q.id || isDecided(again) || f.use(again, query) {
		t.Fatal("the old approval counted for the next search")
	}
}

func TestPilotNativeConsentRefusedSearch(t *testing.T) {
	const query = "keyboards"
	for name, change := range map[string]func(*consentFixture, *nativeQuestion, context.CancelFunc) string{
		"declined": func(f *consentFixture, q *nativeQuestion, _ context.CancelFunc) string {
			f.hit("decline " + strconv.Itoa(q.id))
			return query
		},
		"other words": func(*consentFixture, *nativeQuestion, context.CancelFunc) string { return query + " " },
		"request over": func(_ *consentFixture, _ *nativeQuestion, cancel context.CancelFunc) string {
			cancel()
			return query
		},
		"permission over": func(f *consentFixture, _ *nativeQuestion, _ context.CancelFunc) string {
			f.revoked = errors.New("slept")
			return query
		},
		"session over": func(f *consentFixture, _ *nativeQuestion, _ context.CancelFunc) string { f.hit("end"); return query },
		"session finished": func(f *consentFixture, q *nativeQuestion, _ context.CancelFunc) string {
			f.finish(q.start, "")
			return query
		},
		"new question": func(f *consentFixture, q *nativeQuestion, _ context.CancelFunc) string {
			f.hit("allow " + strconv.Itoa(f.question(q.start.ctx, q.start, query).id))
			return query
		},
		"unaskable question": func(f *consentFixture, q *nativeQuestion, _ context.CancelFunc) string {
			f.ask(q.start.ctx, q.start, "")
			return query
		},
		"quit":        func(f *consentFixture, _ *nativeQuestion, _ context.CancelFunc) string { f.hit("quit"); return query },
		"lost screen": func(f *consentFixture, _ *nativeQuestion, _ context.CancelFunc) string { f.close(); return query },
		"cancelled":   func(f *consentFixture, _ *nativeQuestion, _ context.CancelFunc) string { f.quit(); return query },
	} {
		for _, first := range []string{"allowed first", "allowed after"} {
			t.Run(name+"/"+first, func(t *testing.T) {
				f := newConsentFixture(t)
				s := f.listening()
				ctx, cancel := context.WithCancel(s.ctx)
				defer cancel()
				q := f.question(ctx, s, query)
				allow := func() { f.hit("allow " + strconv.Itoa(q.id)) }
				if first == "allowed first" {
					allow()
				}
				used := change(f, q, cancel)
				allow()
				q.wait()                                               // for nothing more
				want := name == "declined" && first == "allowed first" // too late
				if f.use(q, used) != want {
					t.Errorf("the search counts as approved: %v", !want)
				}
				if f.use(q, query) {
					t.Error("it counts later")
				}
			})
		}
	}
}

func TestPilotNativeConsentClosed(t *testing.T) {
	for name, end := range map[string]func(*consentFixture){
		"quit":        func(f *consentFixture) { f.hit("quit") },
		"lost screen": func(f *consentFixture) { f.close(); f.close() },
		"cancelled":   func(f *consentFixture) { f.quit() },
	} {
		t.Run(name, func(t *testing.T) {
			f := newConsentFixture(t)
			views := make(chan companion.View, 1)
			f.offer(consentTerms, headset, "")
			word := "start " + strconv.Itoa(f.view().ConsentID)
			end(f)
			if name != "cancelled" {
				f.want("Starting", false)
			}
			f.send(views)
			if len(views) != 0 || f.hit(word) != nil || f.offer(consentTerms, headset, "") || f.grants != 0 {
				t.Fatal("something goes on without a panel")
			}
			f = newConsentFixture(t)
			s := f.listening()
			end(f)
			if s.ctx.Err() == nil || f.open(s, headset) || !f.finish(s, "") {
				t.Fatal("the session outlived the panel")
			}
			if do, _ := f.press("quit", f.grant); do != nativeQuit {
				t.Fatalf("quit gave %v", do)
			}
		})
	}
}

func TestPilotNativeConsentIDsRunOut(t *testing.T) {
	c := newNativeConsent(t.Context(), math.MaxInt32-1)
	if !c.offer(consentTerms, headset, "") || c.view().ConsentID != math.MaxInt32 {
		t.Fatalf("offered %+v", c.view())
	}
	if c.offer(consentTerms+" More.", headset, "") || c.view().ConsentID != 0 {
		t.Fatal("offered an ID that the panel can't hold")
	}
}
