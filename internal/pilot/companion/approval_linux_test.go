package companion

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// These tests check that run ties each view to its question. The protocol
// tests have the full lists of unusable texts and damaged answers.
//
// The fake panel presses Allow whatever it was told, as a broken one might.
// The button behind it shows that the press arrived and was refused.

func TestApprovalIsAnsweredOnceForItsOwnText(t *testing.T) {
	s := start(t, "")
	one := View{ApprovalID: 1, Approval: "send A", Transcript: "stale,allow,allow,decline,stop"}
	s.send(t, one)
	s.want(t, "shown", "allow 1", "stop")
	one.Active, one.Level = true, .5 // drawn again, but still the same question
	s.send(t, one)
	s.want(t, "stop")
	s.send(t, View{ApprovalID: 2, Approval: "send B", Transcript: "stale,decline,allow,decline,stop"})
	s.want(t, "decline 2", "stop")
	// The same words are a new question under a new ID.
	s.send(t, View{ApprovalID: 3, Approval: "send B", Transcript: "stale,whole?,allow,stop"})
	s.want(t, "mute", "allow 3", "stop")
	s.cancel()
	if rest, err := s.result(t); err != nil || len(rest) != 0 {
		t.Errorf("%v, then %q", err, rest)
	}
}

func TestUnusableApprovalIsNeverAllowed(t *testing.T) {
	s := start(t, "")
	s.send(t, View{})
	s.want(t, "shown")
	id := 0
	for name, text := range map[string]string{
		"hidden":  "\u200b\t\u3164",
		"invalid": "rm a\xffb",
		"cut":     strings.Repeat("a", maxAsk+1),
	} {
		id++
		t.Log(name)
		s.send(t, View{ApprovalID: id, Approval: text, Transcript: "whole?,allow,decline,allow,decline,stop"})
		s.want(t, "unmute", fmt.Sprint("decline ", id), "stop")
	}
	// No question, and IDs that are not positive.
	for _, v := range []View{{ApprovalID: 50}, {ApprovalID: -1, Approval: "send"}, {Approval: "send"}} {
		t.Logf("%+v", v)
		v.Transcript = "whole?,allow,decline,stop"
		s.send(t, v)
		s.want(t, "unmute", "stop")
	}
	// None of it stands in the way of a good one.
	s.send(t, View{ApprovalID: 51, Approval: "send", Transcript: "whole?,allow"})
	s.want(t, "mute", "allow 51")
}

// An answer is for the words that were there when its ID was new. run sees
// every view, but it draws only the newest: the panel can miss the others.
func TestApprovalKeepsItsText(t *testing.T) {
	a, b := View{ApprovalID: 1, Approval: "send A"}, View{ApprovalID: 1, Approval: "send B"}
	for name, views := range map[string][]View{
		"changed":     {a, b},
		"back again":  {a, b, a},
		"look-alike":  {{ApprovalID: 1, Approval: "a\xffb"}, {ApprovalID: 1, Approval: "a\ufffdb"}},
		"used again":  {a, {}, b},
		"after empty": {{ApprovalID: 1}, a},
		"older":       {{ApprovalID: 2, Approval: "send A"}, b},
	} {
		t.Run(name, func(t *testing.T) {
			s := start(t, "")
			last := len(views) - 1
			for _, v := range views[:last] {
				s.send(t, v)
			}
			v := views[last]
			v.Transcript = "whole?,allow,decline,stop"
			s.send(t, v)
			s.want(t, "shown", "unmute", "decline 1", "stop")
			s.send(t, View{ApprovalID: 3, Approval: "send B", Transcript: "whole?,allow"})
			s.want(t, "mute", "allow 3")
		})
	}
}

// The text is made displayable once on its way, however often it is sent.
func TestPanelGetsTheApprovalSpelledOutOnce(t *testing.T) {
	s := start(t, "")
	s.send(t, View{})
	s.want(t, "shown")
	v := View{ApprovalID: 1, Approval: `rm a\ b` + "\t\u05d0", Active: true, Transcript: "detail?,whole?"}
	for _, v.Level = range []float64{.1, .2} {
		v.Detail = `rm a\\ b\t` + "\u05d0"
		s.send(t, v)
		s.want(t, "mute", "mute")
		v.Detail = v.Approval // and the panel can tell the difference
		s.send(t, v)
		s.want(t, "unmute", "mute")
	}
	v.Transcript = "allow"
	s.send(t, v)
	s.want(t, "allow 1")
}

// A panel that takes no more views goes on pressing Allow for the questions
// to come. Only those on their way to it count, and Stop always does. Nor does
// the view that is stuck hold up the end.
func TestQuestionThatIsHeldUpCannotBeAnswered(t *testing.T) {
	s := start(t, "")
	s.send(t, View{Transcript: "insist"})
	s.want(t, "shown", "stop")
	big := strings.Repeat("<", maxText) // each takes six bytes, so a few views fill the socket
	stuck := func(id int) bool {
		allow := fmt.Sprint("allow ", id)
		s.send(t, View{ApprovalID: id, Approval: "send", Scope: big, Transcript: big, Detail: big})
		// When this process is held up itself, the presses pile up and then
		// come all at once, before the writer has had its turn. So a Stop
		// counts only if it is more than a frameGap after the last that did.
		sent := time.Now()
		last := sent
		for rounds := 0; rounds < 8 || last.Sub(sent) < writeTimeout/4; {
			switch got := s.next(t); got {
			case "stop":
				if now := time.Now(); now.Sub(last) > frameGap {
					rounds++
					last = now
				}
			case allow:
				return false
			default:
				t.Fatalf("action %q for question %d", got, id)
			}
		}
		return true
	}
	id := 1
	for !stuck(id) {
		if id++; id > insisted {
			t.Fatal("no question was held up, or all of them could be answered")
		}
	}
	t.Log("question", id, "was held up")
	if id == 1 {
		t.Fatal("not even the first question could be answered")
	}
	began := time.Now()
	s.cancel()
	rest, err := s.result(t)
	if err != nil {
		t.Error(err)
	}
	// The panel gets exitTimeout to leave. The stuck write began before the
	// presses were counted, so it would normally last two seconds more.
	if d := time.Since(began); d >= writeTimeout/2 {
		t.Errorf("took %v", d)
	}
	for _, word := range rest {
		if word != "stop" { // from before the end
			t.Errorf("%q at the end", word)
		}
	}
}
