package companion

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// This waits out the real openTimeout, once for all three panels.
func TestPanelHasToAppearInTime(t *testing.T) {
	runtimeDir(t)
	// The time of this one runs from before it was shown, so it is up before
	// that of the others, which start later.
	shown := open(t, "")
	shown.send(t, View{})
	shown.want(t, "shown")

	began := time.Now()
	silent, unseen := open(t, "silent"), open(t, "unseen")
	silent.send(t, View{})
	unseen.send(t, View{Transcript: "start"})
	unseen.want(t, "start") // it is connected, but a button is not enough
	for name, s := range map[string]*session{"never connects": silent, "never says shown": unseen} {
		rest, err := s.result(t)
		if err == nil || !strings.Contains(err.Error(), "did not appear") {
			t.Errorf("%s: run returned %v", name, err)
		}
		if !slices.Equal(rest, []string{"quit"}) {
			t.Errorf("%s: got %q", name, rest)
		}
		if d := time.Since(began); d < openTimeout {
			t.Errorf("%s: gave up after %v", name, d)
		}
	}
	if silent.panel.ProcessState.Exited() {
		t.Errorf("the silent panel left by itself: %v", silent.panel.ProcessState)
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
