package voice

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// A mute can come while the microphone is being opened. Then no recording starts.
func TestBegin(t *testing.T) {
	ctx, mute := context.WithCancel(t.Context())
	started := false
	start := func() error { started = true; return nil }
	if err := begin(ctx, func() error { mute(); return nil }, start); err != context.Canceled || started {
		t.Error(err, started)
	}
	refused := errors.New("no")
	if err := begin(t.Context(), func() error { return refused }, start); err != refused || started {
		t.Error(err, started)
	}
	if err := begin(t.Context(), func() error { return nil }, start); err != nil || !started {
		t.Error(err, started)
	}
}

// Words must not become final long after they were said, whatever held them
// up. What a single gap or burst may do is unchanged.
func TestLiveBehind(t *testing.T) {
	const ms = time.Millisecond
	onset, known, final := Event{Onset: true}, Event{Partial: "one"}, Event{Final: "one"}
	end := listenPause + word
	quiet := hiss(5 * time.Second)
	for _, tc := range []struct {
		name  string
		first time.Duration // samples come only after this, then all at once
		rest  func(m *mic)  // what follows 300 ms of the pause
		at    time.Duration
		held  time.Duration // how long the first level from then on takes
		delay time.Duration // of the transcription
		want  []Event
		err   error
	}{
		// The queue is full after two seconds. Reading waits, so nobody sees
		// that the recorder lost the next six.
		{"samples lost during a callback", 0, func(m *mic) { m.say(hiss(1900*ms)).lose(6*time.Second).say(two, quiet) },
			end + 100*ms, 10 * time.Second, 50 * ms, []Event{onset}, errBehind},
		{"final in the same step", 0, func(m *mic) { m.say(quiet) }, end + 1600*ms, 5 * time.Second, 1500 * ms, []Event{onset}, errBehind},
		{"trickle", 0, func(m *mic) { trickle(m, 1900*ms, 40) }, 0, 0, 50 * ms, []Event{onset, known}, errBehind},
		{"faster trickle", 0, func(m *mic) { trickle(m, 200*ms, 100) }, 0, 0, 50 * ms, []Event{onset, known}, errBehind},
		{"one gap", 0, func(m *mic) { trickle(m, 1900*ms, 1); m.say(quiet) }, 0, 0, 50 * ms, []Event{onset, known, final}, errUnplugged},
		{"bursts", 0, func(m *mic) {
			for range 20 {
				m.hold(1900 * ms).say(hiss(2 * time.Second))
			}
		}, 0, 0, 50 * ms, []Event{onset, known, final}, errUnplugged},
		{"callback after a late start", 900 * ms, func(m *mic) { m.say(quiet) }, end + 300*ms, 3500 * ms, 50 * ms, []Event{onset, known}, errBehind},
		{"slow transcription", 0, func(m *mic) { m.say(hiss(20 * time.Second)) }, 0, 0, 12 * time.Second, []Event{onset, known, final}, errUnplugged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := newMic().hold(tc.first).say(hiss(listenPause), one, hiss(300*ms))
				tc.rest(m)
				m.fail(errUnplugged)
				held := false
				got, took, err := hear(t, t.Context(), m, after(tc.delay), func(at time.Duration) {
					if tc.held > 0 && !held && at >= tc.at {
						held = true
						time.Sleep(tc.held)
					}
				})
				if err != tc.err || held != (tc.held > 0) || !slices.Equal(onlyEvents(got), tc.want) {
					t.Errorf("got %+v, %v after %v", got, err, took)
				}
			})
		})
	}
}

// trickle delivers one frame every gap, n times.
func trickle(m *mic, gap time.Duration, n int) {
	for range n {
		m.lose(gap - frameTime).say(hiss(frameTime))
	}
}

// Neither a late start nor a sound card that is a little slow or fast counts
// as falling behind. Five minutes at 3000 ppm add up to as much as the half
// hour a session may last does at 500, which is far off for a sound card.
func TestLiveNotBehind(t *testing.T) {
	const ms = time.Millisecond
	const long = 5 * time.Minute
	for name, tc := range map[string]struct {
		first time.Duration // until the first sample
		drift int           // each frame is this many ppm late
	}{
		"late start":   {firstLimit - 2*frameTime, 0},
		"slow samples": {0, 3000},
		"fast samples": {0, -3000},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := newMic().lose(tc.first)
				silence := make([]byte, frameBytes)
				for range long / frameTime {
					m.say(silence)
				}
				m.say(one, hiss(listenPause)).fail(errUnplugged)
				for i := range m.due {
					m.due[i] += time.Duration(i) * frameTime * time.Duration(tc.drift) / 1e6
				}
				got, _, err := hear(t, t.Context(), m, after(50*ms), nil)
				if want := []Event{{Onset: true}, {Partial: "one"}, {Final: "one"}}; err != errUnplugged || !slices.Equal(onlyEvents(got), want) {
					t.Errorf("got %+v, %v", got, err)
				}
			})
		})
	}
}
