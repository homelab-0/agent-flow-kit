package voice

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// follow runs ListenPCM on the clips and returns every event but the levels,
// which go to onLevel if there is one.
func follow(t *testing.T, tr Transcriber, onLevel func(), clips ...[]byte) (events []Event, err error) {
	err = ListenPCM(t.Context(), bytes.NewReader(slices.Concat(clips...)), tr, func(e Event) {
		if e != (Event{Level: e.Level}) {
			events = append(events, e)
		} else if onLevel != nil {
			onLevel()
		}
	})
	return events, err
}

// Speech can go on before the pause is over, when the text of its first part
// is known or about to be. That text is not final, however long the rest takes.
func TestListenResumedSpeech(t *testing.T) {
	const ms = time.Millisecond
	want := []Event{{Onset: true}, {Partial: "one"}, {Partial: "one two"}, {Final: "one two"}}
	for name, delay := range map[string]time.Duration{"known": 50 * ms, "about to be known": 400 * ms} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				got, err := follow(t, fake(func(ctx context.Context, a Audio) (string, error) {
					took := delay
					if spoken(a) != "one" {
						took = 2 * time.Second
					}
					select {
					case <-time.After(took):
					case <-ctx.Done():
					}
					return spoken(a), nil
				}), nil, hiss(listenPause), one, hiss(400*ms), two, hiss(3*time.Second))
				if err != nil || !slices.Equal(got, want) {
					t.Errorf("got %+v, %v", got, err)
				}
			})
		})
	}
}

// Speech that has arrived goes before a text that became ready meanwhile.
func TestListenSpeechBeforeText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		slept := false
		got, err := follow(t, fake(func(ctx context.Context, a Audio) (string, error) {
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
			}
			return spoken(a), nil
		}), func() {
			// The first text is due 2.4 s and the second word 2.3 s after the
			// start. This callback is too slow for either to be noticed.
			if !slept && time.Since(start) > 2100*time.Millisecond {
				slept = true
				time.Sleep(700 * time.Millisecond)
			}
		}, hiss(listenPause), one, hiss(listenPause), two, hiss(4*time.Second))
		if want := []Event{{Onset: true}, {Onset: true, Joined: true}, {Partial: "two"}, {Partial: "one two"}, {Final: "one two"}}; err != nil || !slices.Equal(got, want) {
			t.Errorf("got %+v, %v", got, err)
		}
	})
}

// Helpers never run at the same time, even if one ignores its cancellation and
// others are withdrawn while they wait for it. Virtual time makes sure that they
// would meet, however many processors there are.
func TestListenOneHelperAtATime(t *testing.T) {
	const ms = time.Millisecond
	synctest.Test(t, func(t *testing.T) {
		calls, running, most := 0, 0, 0
		got, err := follow(t, fake(func(_ context.Context, a Audio) (string, error) {
			calls, running = calls+1, running+1
			most = max(most, running)
			time.Sleep(3 * time.Second)
			running--
			return spoken(a), nil
		}), nil, hiss(listenPause), one, hiss(1200*ms), two, hiss(400*ms), two, hiss(8*time.Second))
		want := []Event{{Onset: true}, {Onset: true, Joined: true}, {Partial: "two"}, {Partial: "one two"}, {Final: "one two"}}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("got %+v, %v", got, err)
		}
		if calls != 3 || most != 1 || running != 0 {
			t.Errorf("%d calls, %d at once, %d still running", calls, most, running)
		}
	})
}

// Only the transcription of a whole utterance can end listening. A partial,
// or the newest words by themselves, can fail without losing anything.
func TestListenEarlyFailure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pcm   []byte
		delay time.Duration
		fail  int // which transcription
		want  []Event
	}{
		{"partial", slices.Concat(one, one, one), 100 * time.Millisecond, 1, []Event{{Onset: true}, {Partial: "one"}, {Final: "one"}}},
		{"newest words", slices.Concat(one, hiss(listenPause), two), 1500 * time.Millisecond, 2, []Event{{Onset: true}, {Onset: true, Joined: true}, {Partial: "one two"}, {Final: "one two"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				got, err := follow(t, fake(func(ctx context.Context, a Audio) (string, error) {
					calls++
					call := calls
					select {
					case <-time.After(tc.delay):
					case <-ctx.Done():
					}
					if call == tc.fail {
						return "", errors.New("broken helper")
					}
					return spoken(a), nil
				}), nil, hiss(listenPause), tc.pcm, hiss(5*time.Second))
				if err != nil || calls <= tc.fail || !slices.Equal(got, tc.want) {
					t.Errorf("%d calls, got %+v, %v", calls, got, err)
				}
			})
		})
	}
}

// A word soon after a very long sound has its pre-roll and nothing of that
// sound, whatever became of it.
func TestListenWordAfterLongSound(t *testing.T) {
	const ms = time.Millisecond
	soft := samples(200*ms, func(int) float64 { return 40 }) // too quiet to notice
	talk := bytes.Repeat(append(bytes.Clone(one[:200*bytesPerSec/1000]), hiss(100*ms)...), 97)
	for _, tc := range []struct {
		name  string
		more  []byte
		delay time.Duration
		want  []Event // before those of the word
	}{
		{"transcribed", nil, 50 * ms, []Event{{Onset: true}, {Partial: "one"}, {Final: "one"}}},
		{"replaced", nil, 2000 * ms, []Event{{Onset: true}, {Partial: "one"}}}, // no room to join
		{"too long", one, 50 * ms, []Event{{Onset: true}, {Partial: "one"}, {Dropped: true, TooLong: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				got, clips, err := paced(t, slices.Concat(hiss(listenPause), talk, tc.more, tc.more, hiss(640*ms), soft, two, hiss(5*time.Second)), tc.delay)
				if want := append(tc.want, Event{Onset: true}, Event{Partial: "two"}, Event{Final: "two"}); err != nil || !slices.Equal(got, want) {
					t.Fatalf("got %+v, %v", got, err)
				}
				if last := clips[len(clips)-1]; !bytes.Contains(last.pcm, soft) || !near(last.Duration(), preRoll-60*ms+word+settlePause) {
					t.Error("lost the start of the word, transcribed", last.Duration())
				}
			})
		})
	}
}

// A word can begin the moment a too-long sound counts as over. All of its
// pre-roll is then from the pause in which that sound was still being ignored.
func TestListenWordRightAfterTooLong(t *testing.T) {
	const ms = time.Millisecond
	mark := samples(20*ms, func(int) float64 { return 40 }) // too quiet to notice
	talk := bytes.Repeat(append(bytes.Clone(one[:200*bytesPerSec/1000]), hiss(100*ms)...), 97)
	synctest.Test(t, func(t *testing.T) {
		// Exactly endPause, after one more frame in which the detector hears a sound.
		pause := slices.Concat(hiss(frameTime+200*ms), mark, hiss(endPause-220*ms))
		got, clips, err := paced(t, slices.Concat(hiss(listenPause), talk, one, one, pause, two, hiss(listenPause)), 50*ms)
		want := []Event{{Onset: true}, {Partial: "one"}, {Dropped: true, TooLong: true}, {Onset: true}, {Partial: "two"}, {Final: "two"}}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("got %+v, %v", got, err)
		}
		if last := clips[len(clips)-1]; !bytes.Contains(last.pcm, mark) || !near(last.Duration(), preRoll-60*ms+word+settlePause) {
			t.Error("lost the start of the word, transcribed", last.Duration())
		}
	})
}

// One frame less of quiet does not end a too-long sound. A word after it is
// ignored too, and the next one has to wait for a whole pause again.
func TestListenWordJustTooSoonAfterTooLong(t *testing.T) {
	const ms = time.Millisecond
	talk := bytes.Repeat(append(bytes.Clone(one[:200*bytesPerSec/1000]), hiss(100*ms)...), 97)
	synctest.Test(t, func(t *testing.T) {
		// The detector hears a sound for the first frame of this, so 680 ms count.
		pause := hiss(endPause)
		got, _, err := paced(t, slices.Concat(hiss(listenPause), talk, one, one, pause, one, hiss(listenPause), two, hiss(listenPause)), 50*ms)
		want := []Event{{Onset: true}, {Partial: "one"}, {Dropped: true, TooLong: true}, {Onset: true}, {Partial: "two"}, {Final: "two"}}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("got %+v, %v", got, err)
		}
	})
}

// warmStub gives out another transcriber, as a Whisper does.
type warmStub struct {
	Transcriber
	warmed Transcriber
	stop   func()
}

func (w warmStub) warm() (Transcriber, func()) { return w.warmed, w.stop }

// Preloaded helpers are used, and stopped once the last transcription ended.
func TestListenWarmTranscriber(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		running, calls, stops := false, 0, 0
		cold := fake(func(context.Context, Audio) (string, error) { t.Error("not preloaded"); return "", nil })
		warmed := fake(func(ctx context.Context, _ Audio) (string, error) {
			calls, running = calls+1, true
			<-ctx.Done()
			time.Sleep(50 * time.Millisecond)
			running = false
			return "", ctx.Err()
		})
		lost := errors.New("lost input")
		err := ListenPCM(t.Context(), &lastRead{pcm: slices.Concat(hiss(listenPause), one, hiss(word)), err: lost}, warmStub{cold, warmed, func() {
			if stops++; running {
				t.Error("stopped too early")
			}
		}}, func(Event) {})
		if err != lost || calls != 1 || stops != 1 {
			t.Error(err, calls, stops)
		}
	})
}
