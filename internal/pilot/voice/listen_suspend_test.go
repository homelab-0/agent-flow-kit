package voice

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/suspend"
)

const night = 8 * time.Hour

// sleeps is the Clock of a computer that sleeps for d once this much time has
// passed awake. No Go timer sees that, and no samples are missing.
func sleeps(at, d time.Duration) suspend.Clock {
	start := time.Now()
	return func() (time.Duration, error) {
		if time.Since(start) < at {
			return time.Hour, nil // it had slept before
		}
		return time.Hour + d, nil
	}
}

// What was said before the computer slept must not become final afterwards,
// whatever is ready by then.
func TestLiveSuspended(t *testing.T) {
	const ms = time.Millisecond
	onset, known, final := Event{Onset: true}, Event{Partial: "one"}, Event{Final: "one"}
	end := listenPause + word // of the first word
	quiet := hiss(3 * time.Second)
	for _, tc := range []struct {
		name  string
		at    time.Duration
		slept time.Duration
		delay time.Duration // of the transcription
		rest  []byte        // delivered from 300 ms into the pause on. If nil, nothing is
		want  []Event
		err   error
	}{
		{"never", time.Hour, night, 50 * ms, quiet, []Event{onset, known, final}, errUnplugged},
		{"before listening", 0, night, 50 * ms, quiet, []Event{onset, known, final}, errUnplugged},
		{"for a moment", end + 310*ms, sleepLimit - 1, 50 * ms, quiet, []Event{onset, known, final}, errUnplugged},
		{"for the limit", end + 310*ms, sleepLimit, 50 * ms, quiet, []Event{onset, known}, errSlept},
		{"in the word", end - 110*ms, night, 50 * ms, quiet, []Event{onset}, errSlept},
		{"in the pause, then quiet", end + 310*ms, night, 50 * ms, quiet, []Event{onset, known}, errSlept},
		{"in the pause, then words", end + 310*ms, night, 50 * ms, slices.Concat(two, quiet), []Event{onset, known}, errSlept},
		{"before the text", end + 1010*ms, night, 1500 * ms, quiet, []Event{onset}, errSlept},
		{"before the text, then no samples", end + 310*ms, night, time.Second, nil, []Event{onset}, errSlept},
		{"then nothing at all", end + 310*ms, night, time.Hour, nil, []Event{onset}, errSlept},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := newMic().say(hiss(listenPause), one, hiss(300*ms))
				if tc.rest != nil {
					m.say(tc.rest).fail(errUnplugged)
				}
				got, took, err := hearOn(t, t.Context(), sleeps(tc.at, tc.slept), m, after(tc.delay), nil)
				if err != tc.err || !slices.Equal(onlyEvents(got), tc.want) {
					t.Errorf("got %+v, %v", got, err)
				}
				if err == errSlept && tc.rest != nil && took-tc.at > frameTime {
					t.Errorf("noticed %v after waking", took-tc.at)
				}
			})
		})
	}
}

// A microphone uses the computer's own clock. Without one it does not listen.
func TestLiveSystemClock(t *testing.T) {
	_, noClock := suspend.System()
	synctest.Test(t, func(t *testing.T) {
		m := newMic().say(hiss(listenPause), one, hiss(3*time.Second)).fail(errUnplugged)
		var got []Event
		err := listenLive(t.Context(), m, after(0), func(e Event) {
			if e != (Event{Level: e.Level}) {
				got = append(got, e)
			}
		})
		want, wantErr := []Event{{Onset: true}, {Partial: "one"}, {Final: "one"}}, errUnplugged
		if errors.Is(noClock, errors.ErrUnsupported) {
			want, wantErr = nil, errors.ErrUnsupported
		}
		if !errors.Is(err, wantErr) || !slices.Equal(got, want) {
			t.Errorf("got %+v, %v", got, err)
		}
	})
}
