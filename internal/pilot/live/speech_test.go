package live

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// aloud makes the reader take a second, not counting any hold.
func (f *talk) aloud() {
	f.read = func(ctx context.Context, _ string) error {
		for range 10 {
			if err := gate.Wait(ctx); err != nil {
				return err
			}
			time.Sleep(100 * time.Millisecond)
		}
		return ctx.Err()
	}
}

const longAnswer = "The page says that this battery lasts very long. You can search for new items or open the first result."

// reading starts a session that is reading longAnswer aloud, or has just done so.
func reading(t *testing.T, over bool) *talk {
	s := converseWith(t, t.Context())
	s.chat = func(context.Context, string, func(string), func(string)) (string, error) { return longAnswer, nil }
	s.aloud()
	s.listen("Search for lamps")
	s.later()
	if v := s.listen("What is a keyboard?"); v.State != "Speaking" || v.Detail != longAnswer {
		t.Fatalf("%+v", v)
	}
	if over {
		time.Sleep(1500 * time.Millisecond)
	}
	s.receive()
	s.heard()
	return s
}

// What may be an echo starts nothing, however late its words come. Only a likely
// one lets the readback go on.
func TestEchoStartsNothing(t *testing.T) {
	for text, likely := range map[string]bool{
		"The page says that this battery lasts": true,
		"the page set that this battery lasts":  true, // one word misheard
		"battery":                               true,
		"That page":                             true,
		"The page set":                          true,
		"Search for more items.":                false,
		"Search for new items":                  false,
		"Open the first result.":                false,
		"Open the second result.":               false,
		"open first result":                     false,
		"The page says search for mice":         false,
		"the page what is the weather in paris": false,
		"tell me more this battery lasts":       false,
		"yes":                                   false,
		"why not":                               false,
	} {
		for _, over := range []bool{false, true} {
			for _, interim := range []string{"", text} {
				synctest.Test(t, func(t *testing.T) {
					s := reading(t, over)
					before := s.settled()
					s.Onset()
					s.Partial(interim)
					time.Sleep(time.Minute) // recognition outlasts the echo
					s.Final(text)
					v := s.settled()
					switch {
					case !likely, over && len(strings.Fields(text)) <= 3:
						if v.State != "Listening" || v.Detail != echoReply || v.Transcript != text {
							t.Errorf("%q %v: %+v", text, over, v)
						}
					case v != before:
						t.Errorf("%q %v: changed to %+v", text, over, v)
					}
					s.later()
					if v := s.settled(); v.State != "Listening" || likely && !over && v.Detail != longAnswer {
						t.Errorf("%q %v: %+v", text, over, v)
					}
					s.heardOnly(t, "", "") // nor is the reply to it read
					s.expect(t, "", "")
					// The person can say it again.
					if !likely && strings.HasPrefix(text, "Search") {
						s.listen(text)
						s.expect(t, strings.ToLower("search "+strings.Trim(text[11:], ".")), strings.Trim(text[11:], "."))
					}
				})
			}
		}
	}
}

// Stop counts even if it may be an echo itself. The reader ends, and nothing that
// comes late changes that. The next final words are discarded, as after any Stop.
func TestStopDuringAReadback(t *testing.T) {
	for name, stop := range map[string]func(s *talk){
		"button":       func(s *talk) { s.Stop() },
		"in a sound":   func(s *talk) { s.Onset(); s.Partial("The page says"); s.Stop() },
		"interim":      func(s *talk) { s.Onset(); s.Partial("Okay, stop") },
		"with an echo": func(s *talk) { s.Onset(); s.Partial("The page says. Stop.") },
		"final":        func(s *talk) { s.Onset(); s.Partial("The page"); s.Final("The page says. Stop.") },
		"no sound":     func(s *talk) { s.Final("Stop.") },
	} {
		for _, stubborn := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := converseWith(t, t.Context())
					var voice context.Context
					late := make(chan bool)
					s.read = func(ctx context.Context, _ string) error {
						voice = ctx
						if stubborn {
							<-late
							return nil
						}
						<-ctx.Done()
						return ctx.Err()
					}
					s.chat = func(context.Context, string, func(string), func(string)) (string, error) {
						return "The page says. Stop. Then go on.", nil
					}
					s.listen("What is a keyboard?")
					stop(s)
					if voice.Err() == nil {
						t.Fatal("still reading")
					}
					before := s.settled()
					if stubborn {
						late <- true
					}
					if v := s.settled(); v != before || v.State != "Interrupted" || v.Detail != stopReply {
						t.Errorf("changed from %+v to %+v", before, v)
					}
					s.heard()
					s.Onset()
					s.Final("Search for mice")
					s.heardOnly(t, "", "")
					s.expect(t, "", "")
				})
			})
		}
	}
}
