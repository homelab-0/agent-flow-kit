package companion

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// ending is how run gave up on a panel.
type ending struct {
	words []string
	quit  time.Duration // from the start to the last word
	views int
	err   error
}

// levels sends views all the time, as a microphone does, until run returns. It
// gives up at the limit, however many views were taken, and then returns no
// ending.
func (s *session) levels(began time.Time, limit time.Duration) <-chan ending {
	result := make(chan ending, 1)
	go func() {
		defer close(result)
		late := time.NewTimer(time.Until(began.Add(limit)))
		defer late.Stop()
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		var e ending
		var views chan View // s.views, while a level is due
		for {
			select {
			case <-tick.C:
				views = s.views
			case views <- View{Active: true, Level: .5}:
				views = nil
				e.views++
			case word := <-s.actions:
				e.words, e.quit = append(e.words, word), time.Since(began)
			case <-s.done:
				for len(s.actions) > 0 {
					e.words, e.quit = append(e.words, <-s.actions), time.Since(began)
				}
				e.err = s.err
				result <- e
				return
			case <-late.C:
				return
			}
		}
	}()
	return result
}

// This waits out the real openTimeout, once for all three panels. The levels
// that arrive meanwhile give no panel more time.
func TestPanelHasToAppearInTime(t *testing.T) {
	const limit = openTimeout + 5*time.Second
	runtimeDir(t)
	// The time of this one runs from before it was shown, so it is up before
	// that of the others, which start later.
	shown := open(t, "")
	shown.send(t, View{})
	shown.want(t, "shown")

	silentBegan := time.Now()
	silent := open(t, "silent")
	silent.send(t, View{})
	silentEnds := silent.levels(silentBegan, limit)
	unseenBegan := time.Now()
	unseen := open(t, "unseen")
	unseen.send(t, View{Transcript: "start"})
	unseen.want(t, "start") // it is connected, but a button is not enough
	unseenEnds := unseen.levels(unseenBegan, limit)
	for name, ends := range map[string]<-chan ending{"never connects": silentEnds, "never says shown": unseenEnds} {
		e, ok := <-ends
		if !ok {
			t.Errorf("%s: still waiting after %v", name, limit)
			continue
		}
		t.Logf("%s: gave up after %v and %d views", name, e.quit, e.views)
		if e.err == nil || !strings.Contains(e.err.Error(), "did not appear") {
			t.Errorf("%s: run returned %v", name, e.err)
		}
		if !slices.Equal(e.words, []string{"quit"}) {
			t.Errorf("%s: got %q", name, e.words)
		}
		if e.quit < openTimeout {
			t.Errorf("%s: gave up after only %v", name, e.quit)
		}
		if name == "never connects" {
			if state := silent.state(t); state.Exited() {
				t.Errorf("the silent panel left by itself: %v", state)
			}
		}
	}

	// Each of these goes through run's loop, where a timer could still end it.
	for range 10 {
		shown.send(t, View{Transcript: "start"})
		shown.want(t, "start")
	}
	shown.send(t, View{ApprovalID: 1, Approval: "send", Transcript: "allow"})
	shown.want(t, "allow 1")
	shown.cancel()
	if rest, err := shown.result(t); err != nil || len(rest) != 0 {
		t.Errorf("the shown panel: %v, then %q", err, rest)
	}
}
