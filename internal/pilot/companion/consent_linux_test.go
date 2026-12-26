package companion

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// terms is a view that offers Start under id.
func terms(id int) View {
	return View{ConsentID: id, State: "Ready", Microphone: "Headset", Scope: "Speech stays on this computer."}
}

// with is v after a change.
func with(v View, change func(v *View)) View {
	change(&v)
	return v
}

// changes are the ways to end an offer without a new ID.
var changes = map[string]func(v *View){
	"scope":            func(v *View) { v.Scope = "Speech is sent to a server." },
	"scope, one space": func(v *View) { v.Scope += " " },
	"scope gone":       func(v *View) { v.Scope = "" },
	"microphone":       func(v *View) { v.Microphone = "Webcam" },
	"microphone gone":  func(v *View) { v.Microphone = "" },
	"unavailable":      func(v *View) { v.State = "Unavailable" },
	"interrupted":      func(v *View) { v.State = "Interrupted" },
	"starting":         func(v *View) { v.State = "Starting" },
	"active":           func(v *View) { v.Active = true },
	"working":          func(v *View) { v.Working = true },
	"question":         func(v *View) { v.ApprovalID, v.Approval = 1, "send A" },
	"blank question":   func(v *View) { v.Approval = " " },
	"withdrawn":        func(v *View) { v.ConsentID = 0 },
}

// The panel presses Start whatever it was told, as a broken one might.
func TestStartNeedsTermsThatCanBeRead(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(v *View)
		want   bool
	}{
		"ready":                {func(*View) {}, true},
		"no state":             {func(v *View) { v.State = "" }, true},
		"interrupted":          {func(v *View) { v.State = "Interrupted" }, false},
		"unavailable":          {func(v *View) { v.State = "Unavailable" }, true},
		"nothing to listen to": {func(v *View) { v.State, v.Microphone = "Unavailable", "" }, true},
		"several lines":        {func(v *View) { v.Scope = "One.\n\nTwo \u2013 caf\u00e9." }, true},
		"joined letters":       {func(v *View) { v.Microphone = "\u0645\u06cc\u200c\u062e \u2764\ufe0f" }, true},
		"longest":              {func(v *View) { v.Scope, v.Microphone = strings.Repeat("a", maxText), strings.Repeat("b", maxLine) }, true},
		"highest ID":           {func(v *View) { v.ConsentID = math.MaxInt32 }, true},

		"no ID":                {func(v *View) { v.ConsentID = 0 }, false},
		"negative ID":          {func(v *View) { v.ConsentID = -7 }, false},
		"more than QML holds":  {func(v *View) { v.ConsentID = math.MaxInt32 + 1 }, false},
		"no scope":             {func(v *View) { v.Scope = "" }, false},
		"blank scope":          {func(v *View) { v.Scope = " \n " }, false},
		"unseen scope":         {func(v *View) { v.Scope = "\u3164\u2800" }, false},
		"only joiners":         {func(v *View) { v.Scope = "\u200d\ufe0f" }, false},
		"blank letter":         {func(v *View) { v.Scope = "Sent\u3164to a server" }, false},
		"control":              {func(v *View) { v.Scope = "Not\x1b sent" }, false},
		"reordered":            {func(v *View) { v.Scope = "Not \u202esent" }, false},
		"tab":                  {func(v *View) { v.Scope = "a\tb" }, false},
		"invalid":              {func(v *View) { v.Scope = "a\xffb" }, false},
		"trimmed":              {func(v *View) { v.Scope = "a\n" }, false},
		"cut scope":            {func(v *View) { v.Scope = strings.Repeat("a", maxText+1) }, false},
		"no microphone":        {func(v *View) { v.Microphone = "" }, false},
		"blank microphone":     {func(v *View) { v.Microphone = " " }, false},
		"cut microphone":       {func(v *View) { v.Microphone = strings.Repeat("b", maxLine+1) }, false},
		"microphone in lines":  {func(v *View) { v.Microphone = "a\nb" }, false},
		"interrupted, no mic":  {func(v *View) { v.State, v.Microphone = "Interrupted", "" }, false},
		"unseen mic, no state": {func(v *View) { v.State, v.Microphone = "Unavailable", "\u2800" }, false},
		"retry without scope":  {func(v *View) { v.State, v.Scope = "Unavailable", "" }, false},
		"unknown state":        {func(v *View) { v.State = "Allowed" }, false},
		"starting":             {func(v *View) { v.State = "Starting" }, false},
		"listening":            {func(v *View) { v.State = "Listening" }, false},
		"running":              {func(v *View) { v.Active = true }, false},
		"running, unavailable": {func(v *View) { v.State, v.Active = "Unavailable", true }, false},
		"browser working":      {func(v *View) { v.Working = true }, false},
		"question":             {func(v *View) { v.ApprovalID, v.Approval = 1, "send A" }, false},
		"unusable question":    {func(v *View) { v.Approval = "\n" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := connect(t)
			v := with(terms(7), tc.change)
			if v.offersStart() != tc.want {
				t.Errorf("can be offered: %v", !tc.want)
			}
			_, m := w.deliver(t, v)
			if m.Consent != (startOffer{v.ConsentID, tc.want}) {
				t.Errorf("the panel was told %+v", m.Consent)
			}
			word := fmt.Sprint("start ", v.ConsentID)
			if !tc.want {
				w.press(t, "start,start 7,"+word)
				return
			}
			if m.View.Scope != v.Scope || m.View.Microphone != v.Microphone {
				t.Errorf("the panel shows %+v", m.View)
			}
			w.press(t, "start,"+word+","+word, word)
		})
	}
}

// Any change ends an offer for good, whether or not the panel ever heard of it.
func TestStartIsForTheFirstTerms(t *testing.T) {
	for name, change := range changes {
		for _, draw := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%v", name, draw), func(t *testing.T) {
				w := connect(t)
				w.deliver(t, terms(1))
				changed := with(terms(1), change)
				if draw {
					if _, m := w.deliver(t, changed); m.Consent.Whole {
						t.Error("offered after the change")
					}
				} else {
					w.asked.set(changed)
				}
				w.press(t, "start,start 0,start 1")
				w.asked.set(terms(1)) // back again
				w.press(t, "start 1")
				if _, m := w.deliver(t, terms(1)); m.Consent.Whole {
					t.Error("offered again under the old ID")
				}
				w.press(t, "start 1")
				w.deliver(t, terms(2))
				w.press(t, "start 1,start 2", "start 2")
			})
		}
	}
}

// Everything else can change while the terms are being read.
func TestStartOutlivesOtherChanges(t *testing.T) {
	w := connect(t)
	w.deliver(t, terms(1))
	for _, change := range []func(v *View){
		func(v *View) { v.Transcript = "hello" },
		func(v *View) { v.Detail = "Checking" },
		func(v *View) { v.Route = "local" },
		func(v *View) { v.Muted, v.Level = true, .5 },
		func(v *View) { v.State = "" }, // the same as Ready
		func(v *View) { v.ApprovalID = 9 },
	} {
		if _, m := w.deliver(t, with(terms(1), change)); !m.Consent.Whole {
			t.Errorf("no longer offered: %+v", m)
		}
	}
	w.press(t, "start 1", "start 1")
}

func TestStartFollowsDelivery(t *testing.T) {
	one, two, three := terms(1), with(terms(2), changes["scope"]), with(terms(3), changes["scope"])
	const every = "start,start 1,start 2,start 3"
	for name, steps := range map[string][]step{
		"first": {{false, one, every, ""}, {true, one, every, "start 1"}},
		"next":  {{true, one, "", ""}, {false, two, every, ""}, {true, two, "start 1,start 2,start 2", "start 2"}},
		"never drawn": {{true, one, "", ""}, {false, two, "", ""}, {false, three, every, ""},
			{true, three, "start 1,start 2,start 3", "start 3"}},
		// A failed or refused start needs a new ID, even for the same terms.
		"used":     {{true, one, "start 1,start 1", "start 1"}, {true, one, every, ""}, {false, terms(2), every, ""}, {true, terms(2), "start 1,start 2", "start 2"}},
		"lower ID": {{true, two, "", ""}, {true, one, every, ""}, {true, two, every, ""}, {true, three, every, "start 3"}},
		// An ID that was new on a view that offers nothing never will.
		"too soon": {{true, with(one, changes["starting"]), every, ""}, {true, one, every, ""}, {true, two, every, "start 2"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := connect(t)
			for _, s := range steps {
				if s.draw {
					w.deliver(t, s.view)
				} else {
					w.asked.set(s.view)
				}
				if s.want == "" {
					w.press(t, s.words)
				} else {
					w.press(t, s.words, s.want)
				}
			}
		})
	}
}

// Used once, an offer is not made again, and the panel is told.
func TestUsedStartIsNoLongerOffered(t *testing.T) {
	w := connect(t)
	w.deliver(t, terms(1))
	w.press(t, "start 1", "start 1")
	if _, m := w.deliver(t, terms(1)); m.Consent != (startOffer{1, false}) {
		t.Errorf("%+v", m.Consent)
	}
}

// Neither a view drawn over the current one nor its ID can start anything.
func TestOlderViewOffersNoStart(t *testing.T) {
	old := terms(1)
	for name, now := range map[string]View{
		"new terms":  with(terms(2), changes["scope"]),
		"same terms": terms(2),
		"question":   with(terms(1), changes["question"]),
		"withdrawn":  with(terms(1), changes["withdrawn"]),
		"microphone": with(terms(1), changes["microphone"]),
	} {
		t.Run(name, func(t *testing.T) {
			w := connect(t)
			w.deliver(t, old)
			late := w.asked.message(old)
			w.deliver(t, now)
			for _, m := range []message{late, w.asked.message(old)} {
				w.hand(t, m)
				w.receive(t)
				w.press(t, "start 1,start 2")
			}
			if m := w.asked.message(old); m.Consent.Whole || m.View.Scope != old.Scope {
				t.Errorf("sent as %+v", m)
			}
			w.deliver(t, terms(3))
			w.press(t, "start 3", "start 3")
		})
	}
}

func TestDamagedStartsAreRefused(t *testing.T) {
	w := connect(t)
	w.deliver(t, terms(7))
	w.press(t, "start,start ,START 7,Start 7,start 07,start +7,start -7,start  7,start 7 ,start 7 7, start 7,start7,start\t7,start 7x,"+
		"start 0,start 6,start 8,start 7.0,start 7e0,start \u0667,start 18446744073709551623,start 7\x00,allow 7,decline 7,mute 7")
	w.press(t, "start 7\r", "start 7")

	// A line that is cut off is no press.
	for _, last := range []string{"start 7", "start 7\r"} {
		ours, panel := pair(t)
		var q question
		q.set(terms(7))
		q.message(terms(7)).sending()
		fmt.Fprint(panel, "stop\n"+last)
		panel.Close()
		var got []string
		_ = readActions(context.Background(), ours, nil, &q, func(a string) { got = append(got, a) })
		if !slices.Equal(got, []string{"stop"}) || !q.start("7") {
			t.Errorf("%q passed %q", last, got)
		}
	}
}

func TestStartIsNotPassedAfterCancel(t *testing.T) {
	w := connect(t)
	w.deliver(t, terms(1))
	w.cancel()
	if err := result(t, w.wrote); err != nil {
		t.Error(err)
	}
	fmt.Fprint(w.panel, "start 1\n")
	w.panel.Close()
	if err := result(t, w.read); err == nil || len(w.actions) != 0 {
		t.Errorf("%v, %d actions", err, len(w.actions))
	}
}

func TestFailedDeliveryOffersNoStart(t *testing.T) {
	w := connect(t)
	w.deliver(t, terms(1))
	w.panel.CloseRead()
	w.asked.set(terms(2))
	w.hand(t, w.asked.message(terms(2)))
	if err := result(t, w.wrote); err == nil {
		t.Fatal("the view was delivered")
	}
	w.press(t, "start 1,start 2")

	var q question
	send := func(id int) message {
		q.set(terms(id))
		m := q.message(terms(id))
		m.sending()
		return m
	}
	old := send(1)
	send(2)
	old.failed()
	if !q.start("2") {
		t.Error("the old failure took back the new offer")
	}
	send(3).failed()
	if q.start("3") {
		t.Error("an offer that failed can be accepted")
	}
}

// A panel that stops reading holds up the new terms, never the buttons.
func TestStuckDeliveryRefusesTheNextStart(t *testing.T) {
	w := connect(t)
	w.stick(t, terms(1))
	w.asked.set(with(terms(2), changes["scope"]))
	w.press(t, "mute,start 1,start 2,end", "mute", "end")
	select {
	case err := <-w.wrote:
		t.Fatalf("the writer was not stuck: %v", err)
	default:
	}
	w.receive(t)
	w.deliver(t, with(terms(2), changes["scope"]))
	w.press(t, "start 1,start 2", "start 2")
}

// Start and an approval never answer for each other, even under one number.
func TestStartAndApprovalAreSeparate(t *testing.T) {
	w := connect(t)
	w.deliver(t, terms(1))
	w.press(t, "allow 1,decline 1")
	asked := with(terms(1), changes["question"])
	w.deliver(t, asked)
	w.press(t, "start 1,allow 1", "allow 1")
	w.deliver(t, terms(2))
	w.press(t, "allow 1,allow 2,start 2", "start 2")
	w.deliver(t, View{ApprovalID: 2, Approval: "send B", ConsentID: 3, Scope: "x", Microphone: "y"})
	w.press(t, "start 3,decline 2", "decline 2")
}

// Pressed from everywhere at once, an offer still counts once, and never after
// its terms have changed.
func TestStartCountsOnceAtMost(t *testing.T) {
	var q question
	for id := 1; id <= 200; id++ {
		q.set(terms(id))
		q.message(terms(id)).sending()
		var began atomic.Int32
		var workers sync.WaitGroup
		for range 4 {
			workers.Go(func() {
				if q.start(strconv.Itoa(id)) {
					began.Add(1)
				}
			})
		}
		same := id%2 == 0
		if !same {
			workers.Go(func() { q.set(with(terms(id), changes["scope"])) })
		}
		workers.Wait()
		if n := began.Load(); n > 1 || same && n != 1 {
			t.Fatalf("offer %d counted %d times", id, n)
		}
		if q.start(strconv.Itoa(id)) {
			t.Fatalf("offer %d counted again", id)
		}
	}
}

// The ID goes beside the view, whose own JSON stays as it was.
func TestConsentOnTheWire(t *testing.T) {
	if b, err := json.Marshal(terms(4242).clean()); err != nil || strings.Contains(strings.ToLower(string(b)), "consent") || strings.Contains(string(b), "4242") {
		t.Errorf("%s, %v", b, err)
	}
	w := connect(t)
	if line, _ := w.deliver(t, terms(4242)); !strings.HasSuffix(line, `},"consent":{"id":4242,"whole":true},"ask":0,"whole":false,"order":""}`+"\n") {
		t.Errorf("sent as %s", line)
	}
}

// run sees every view but draws only the newest, so the panel can miss a change.
func TestRunTiesStartToItsTerms(t *testing.T) {
	s := start(t, "")
	s.send(t, with(terms(1), func(v *View) { v.Transcript = "start,start 0,start 1,start 1,start 2,stop" }))
	s.want(t, "shown", "start 1", "stop")
	s.send(t, terms(2))
	s.send(t, with(terms(2), changes["scope"]))
	s.send(t, with(terms(2), func(v *View) { v.Transcript = "start 1,start 2,stop" }))
	s.want(t, "stop")
	s.send(t, with(terms(3), func(v *View) { v.State, v.Microphone, v.Transcript = "Unavailable", "", "start 3" }))
	s.want(t, "start 3") // only to look for a microphone
	s.send(t, with(terms(3), func(v *View) { v.Transcript = "start 3,stop" }))
	s.want(t, "stop") // finding one is no consent
	s.send(t, with(terms(4), func(v *View) { v.Transcript = "start 3,start 4" }))
	s.want(t, "start 4")
	s.cancel()
	if rest, err := s.result(t); err != nil || len(rest) != 0 {
		t.Errorf("%v, then %q", err, rest)
	}
}

// A press that arrives with the loss of the panel comes before "quit" or never.
func TestNoStartFollowsALoss(t *testing.T) {
	o := own(t, func(_ *owner, word string) {
		if word == "mute" {
			time.Sleep(200 * time.Millisecond) // the next view fails meanwhile
		}
	})
	o.views <- with(terms(1), func(v *View) { v.Transcript = "mute,start 1,refuse" })
	o.wait(t, "mute")
	if err := o.feed(t, View{}); err == nil {
		t.Error("no error")
	}
	if got := o.words(); !slices.Equal(got, []string{"shown", "mute", "quit"}) {
		t.Errorf("got %q", got)
	}
}
