package voice

import (
	"context"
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

// While a callback runs, the computer can sleep or the source can stop. It can
// also just take too long. When it returns, samples, the text and the time limit
// can all be ready, and the step that called it may be about to report a final.
func TestLiveOldAfterCallback(t *testing.T) {
	const ms = time.Millisecond
	const slow = 5 * time.Second // more than behindLimit
	end := listenPause + word
	onset, known, final := Event{Onset: true}, Event{Partial: "one"}, Event{Final: "one"}
	for _, tc := range []struct {
		name  string
		first time.Duration // hiss before the word, which decides when levels are due
		pause time.Duration // what the source delivers after the word before it stops
		delay time.Duration // of the transcription
		hold  time.Duration // the first level this long after the word is the slow callback, or
		known bool          // the first partial is
		want  []Event       // up to and including the callback
		step  bool          // the final comes in the same step
	}{
		{"text", listenPause, time.Second, 1500 * ms, 900 * ms, false, []Event{onset}, false},
		{"rest of the pause", listenPause, time.Second, 50 * ms, 400 * ms, false, []Event{onset, known}, false},
		{"final after a level", listenPause + 80*ms, time.Second, 50 * ms, 700 * ms, false, []Event{onset, known}, true},
		{"final after a partial", listenPause, 2 * time.Second, 1500 * ms, 0, true, []Event{onset, known}, true},
	} {
		// Repeat what chance could decide: select takes any case that is ready.
		run := func(t *testing.T, times int, more bool, want []Event, wantErr error, during func(slept *time.Duration)) {
			for range times {
				synctest.Test(t, func(t *testing.T) {
					m := newMic().say(hiss(tc.first), one, hiss(tc.pause))
					if more {
						m.say(hiss(3 * time.Second)).fail(errUnplugged)
					}
					var slept, held time.Duration
					got, took, err := hearOn(t, t.Context(), func() (time.Duration, error) { return slept, nil }, m, after(tc.delay), func(e said) {
						if held == 0 && (tc.known && e.Partial != "" || !tc.known && e.at >= tc.first+word+tc.hold && e.Event == Event{Level: e.Level}) {
							held = e.at
							during(&slept)
						}
					})
					if err != wantErr || held == 0 || !slices.Equal(onlyEvents(got), want) {
						t.Fatalf("held at %v, got %+v, %v", held-end, got, err)
					}
					if err == errSlept && tc.step && took != held {
						t.Fatalf("held at %v, returned at %v", held, took)
					}
					if err == errBehind && tc.step && took != held+slow {
						t.Fatalf("held at %v for %v, returned at %v", held, slow, took)
					}
					if last := got[len(got)-1]; last.Final != "" && (last.at == held) != tc.step {
						t.Fatalf("held at %v, final at %v", held, last.at)
					}
				})
			}
		}
		t.Run(tc.name, func(t *testing.T) {
			t.Run("quick", func(t *testing.T) {
				run(t, 1, true, []Event{onset, known, final}, errUnplugged, func(*time.Duration) {})
			})
			t.Run("slept", func(t *testing.T) {
				run(t, 20, true, tc.want, errSlept, func(slept *time.Duration) { *slept = night })
			})
			t.Run("stalled", func(t *testing.T) {
				run(t, 20, false, tc.want, errStalled, func(*time.Duration) { time.Sleep(time.Minute) })
			})
			t.Run("behind", func(t *testing.T) { // samples keep coming
				run(t, 20, true, tc.want, errBehind, func(*time.Duration) { time.Sleep(slow) })
			})
		})
	}
}

// goesBack is what a Watch reports when its Clock does.
func goesBack(t *testing.T) error {
	now := time.Hour
	w, err := suspend.Start(func() (time.Duration, error) { return now, nil })
	if err != nil {
		t.Fatal(err)
	}
	now = 0
	if _, err = w.Asleep(); err == nil {
		t.Fatal("going back is not an error")
	}
	return err
}

// If nobody knows whether the computer slept, assume that it did, even if the
// clock works again right after.
func TestLiveClockFails(t *testing.T) {
	broken := errors.New("broken clock")
	// The final comes in the same step as the text, so one failure must cover both.
	// The text comes between two frames, or chance would decide which reading is whose.
	speech, slow := slices.Concat(hiss(200*time.Millisecond), one, hiss(2*time.Second)), after(time.Second+frameTime/2)
	// This many readings are taken if none fails.
	total := 0
	synctest.Test(t, func(t *testing.T) {
		got, _, err := hearOn(t, t.Context(), func() (time.Duration, error) { total++; return 0, nil }, newMic().say(speech).fail(errUnplugged), slow, nil)
		if want := []Event{{Onset: true}, {Partial: "one"}, {Final: "one"}}; err != errUnplugged || !slices.Equal(onlyEvents(got), want) {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
	if frames := len(speech) / frameBytes; total < frames {
		t.Fatalf("%d readings for %d frames", total, frames)
	}
	for _, tc := range []struct {
		name  string
		first int // the first reading this can happen to
		slept time.Duration
		err   error // from the clock
		want  error
	}{
		{"fails", 1, 0, broken, broken},
		{"goes back", 2, -time.Hour, nil, goesBack(t)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for fail := tc.first; fail <= total; fail++ {
				synctest.Test(t, func(t *testing.T) {
					reads := 0
					got, _, err := hearOn(t, t.Context(), func() (time.Duration, error) {
						if reads++; reads == fail {
							return tc.slept, tc.err
						}
						return 0, nil
					}, newMic().say(speech).fail(errUnplugged), slow, func(e said) {
						if reads >= fail {
							t.Errorf("after reading %d: %+v", fail, e)
						}
					})
					if !errors.Is(err, tc.want) || reads != fail || fail == 1 && len(got) != 0 {
						t.Fatalf("reading %d of %d: got %+v, %v after %d", fail, total, got, err, reads)
					}
				})
			}
		})
	}
}

// readFunc is a source.
type readFunc func([]byte) (int, error)

func (f readFunc) Read(b []byte) (int, error) { return f(b) }

// warmFunc prepares a Transcriber.
type warmFunc struct {
	Transcriber
	start func() (Transcriber, func())
}

func (w warmFunc) warm() (Transcriber, func()) { return w.start() }

// Without a working clock nothing begins: no sample is read and no helper is
// started, not even ahead of time.
func TestLiveClockFailsAtStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broken := errors.New("broken clock")
		tr := fake(func(context.Context, Audio) (string, error) { t.Error("transcribed"); return "", nil })
		helper := warmFunc{tr, func() (Transcriber, func()) { t.Error("started a helper"); return tr, func() {} }}
		source := readFunc(func([]byte) (int, error) { t.Error("read a sample"); return 0, errUnplugged })
		reads := 0
		err := run(t.Context(), source, helper, func(e Event) { t.Errorf("%+v", e) }, func() (time.Duration, error) { reads++; return 0, broken })
		if !errors.Is(err, broken) || reads != 1 {
			t.Errorf("got %v after %d readings", err, reads)
		}
	})
}

// The caller hears that it ended, whatever the clock says.
func TestLiveCancelBeforeSuspend(t *testing.T) {
	broken := errors.New("broken clock")
	for name, result := range map[string]error{"slept": nil, "clock fails": broken} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				var slept time.Duration
				var failed error
				m := newMic().say(hiss(listenPause), one, hiss(3*time.Second)).fail(errUnplugged)
				got, took, err := hearOn(t, ctx, func() (time.Duration, error) { return slept, failed }, m, after(0), func(e said) {
					if e.Partial != "" {
						slept, failed = night, result
						cancel()
					}
				})
				if err != context.Canceled || len(got) != 2 || took != got[1].at {
					t.Errorf("got %+v, %v after %v", got, err, took)
				}
			})
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				got, _, err := hearOn(t, ctx, func() (time.Duration, error) { return 0, result }, newMic(), after(0), nil)
				if err != context.Canceled || len(got) != 0 {
					t.Errorf("already ended: got %+v, %v", got, err)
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
