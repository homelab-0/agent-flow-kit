package voice

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/suspend"
)

// mic is a live source in virtual time. Nothing can be read before it was
// said, and a Read with nothing to deliver blocks until the owner closes it.
type mic struct {
	frames [][]byte
	due    []time.Duration // when each frame can be read
	now    time.Duration   // how much has been said
	held   time.Duration   // nothing is delivered before this
	err    error           // follows the last frame, if set
	start  time.Time
	closed chan struct{}
}

func newMic() *mic { return &mic{start: time.Now(), closed: make(chan struct{})} }

func (m *mic) say(clips ...[]byte) *mic {
	for frame := range slices.Chunk(slices.Concat(clips...), frameBytes) {
		m.now += frameTime
		m.frames = append(m.frames, frame)
		m.due = append(m.due, max(m.now, m.held))
	}
	return m
}

// hold delivers what is said in the next d only after that, all at once.
func (m *mic) hold(d time.Duration) *mic { m.held = m.now + d; return m }

// lose records nothing for d.
func (m *mic) lose(d time.Duration) *mic { m.now += d; return m }

func (m *mic) fail(err error) *mic { m.err = err; return m }

func (m *mic) Read(b []byte) (int, error) {
	if len(m.frames) == 0 {
		if m.err != nil {
			return 0, m.err
		}
		<-m.closed
		return 0, io.ErrClosedPipe
	}
	select {
	case <-time.After(time.Until(m.start.Add(m.due[0]))):
	case <-m.closed:
		return 0, io.ErrClosedPipe
	}
	n := copy(b, m.frames[0])
	m.frames, m.due = m.frames[1:], m.due[1:]
	return n, nil
}

var errUnplugged = errors.New("unplugged")

// said is an event and when it came.
type said struct {
	Event
	at time.Duration
}

// awake is the Clock of a computer that never sleeps. Tests that use it run on
// systems without a real one too.
func awake() (time.Duration, error) { return 0, nil }

// live is listenLive on such a computer.
func live(ctx context.Context, r io.Reader, t Transcriber, emit func(Event)) error {
	return run(ctx, r, t, emit, awake)
}

// hear runs live as the owner of a microphone does, and closes that on
// return. It must be called in a synctest bubble, which also fails if the
// reader is still blocked at the end. Neither events nor transcriptions may
// outlast listening. Levels go to onLevel only.
func hear(t *testing.T, ctx context.Context, m *mic, tr Transcriber, onLevel func(at time.Duration)) ([]said, time.Duration, error) {
	t.Helper()
	return hearOn(t, ctx, awake, m, tr, func(e said) {
		if onLevel != nil && e.Event == (Event{Level: e.Level}) {
			onLevel(e.at)
		}
	})
}

// hearOn is hear on a computer with this Clock. Levels go to on only, which
// gets every event.
func hearOn(t *testing.T, ctx context.Context, clock suspend.Clock, m *mic, tr Transcriber, on func(said)) (got []said, took time.Duration, err error) {
	t.Helper()
	returned, running := false, 0
	err = run(ctx, m, fake(func(ctx context.Context, a Audio) (string, error) {
		running++
		defer func() { running-- }()
		return tr.Transcribe(ctx, a)
	}), func(e Event) {
		if returned {
			t.Errorf("after the return: %+v", e)
		}
		s := said{e, time.Since(m.start)}
		if e != (Event{Level: e.Level}) {
			got = append(got, s)
		}
		if on != nil {
			on(s)
		}
	}, clock)
	returned, took = true, time.Since(m.start)
	if running != 0 {
		t.Error("returned with a transcription running")
	}
	close(m.closed)
	time.Sleep(time.Minute)
	if running != 0 {
		t.Error("a transcription began after the return")
	}
	return got, took, err
}

// after answers with the words in a clip, once d has passed.
func after(d time.Duration) fake {
	return func(ctx context.Context, a Audio) (string, error) {
		select {
		case <-time.After(d):
			return spoken(a), nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

func onlyEvents(got []said) (events []Event) {
	for _, e := range got {
		events = append(events, e.Event)
	}
	return events
}

// A late delivery is made up for at once. If it delayed what follows, a "stop"
// would be noticed late for the rest of the session.
func TestLiveCatchesUp(t *testing.T) {
	const ms = time.Millisecond
	synctest.Test(t, func(t *testing.T) {
		m := newMic().say(hiss(2*time.Second)).hold(1500*ms).say(hiss(3*time.Second), one, hiss(listenPause))
		for range 3 { // later ones too, and they do not add up
			m.hold(1500*ms).say(hiss(3*time.Second), one, hiss(listenPause))
		}
		m.fail(errUnplugged)
		got, _, err := hear(t, t.Context(), m, after(50*ms), nil)
		if err != m.err || len(got) != 4*3 {
			t.Fatalf("got %+v, %v", got, err)
		}
		for i := range 4 {
			word1 := 5*time.Second + time.Duration(i)*(3*time.Second+word+listenPause)
			onset, partial, final := got[3*i], got[3*i+1], got[3*i+2]
			if !onset.Onset || partial.Partial != "one" || final.Final != "one" {
				t.Fatalf("got %+v", got)
			}
			if !near(onset.at, word1) || !near(partial.at, word1+word+settlePause+50*ms) || !near(final.at, word1+word+endPause) {
				t.Errorf("word at %v: noticed at %v, text at %v, final at %v", word1, onset.at, partial.at, final.at)
			}
		}
	})
}

// Nobody knows what was said while no samples came. So whatever comes after a
// long gap in the closing pause, words from before it must not become final.
func TestLiveGapInPause(t *testing.T) {
	const ms = time.Millisecond
	onset, known := Event{Onset: true}, Event{Partial: "one"}
	heard := []Event{onset, known}
	for _, tc := range []struct {
		name string
		gap  time.Duration // between two frames
		rest []byte
		want []Event
		err  error
	}{
		{"never resumes", time.Hour, nil, heard, errStalled},
		{"resumes with quiet", 2100 * ms, hiss(3 * time.Second), heard, errStalled},
		{"resumes with words", 2100 * ms, slices.Concat(two, hiss(3*time.Second)), heard, errStalled},
		{"resumes at the limit", stallLimit, hiss(3 * time.Second), heard, errStalled},
		{"resumes long after", 10 * time.Minute, slices.Concat(two, hiss(3*time.Second)), heard, errStalled},
		{"short gap, then quiet", 1900 * ms, hiss(3 * time.Second), []Event{onset, known, {Final: "one"}}, errUnplugged},
		{"short gap, then words", 1900 * ms, slices.Concat(two, hiss(3*time.Second)), []Event{onset, known, {Partial: "one two"}, {Final: "one two"}}, errUnplugged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := newMic().say(hiss(listenPause), one, hiss(300*ms))
				last := m.now
				if m.lose(tc.gap - frameTime); tc.rest != nil {
					m.say(tc.rest).fail(errUnplugged)
				}
				got, took, err := hear(t, t.Context(), m, after(50*ms), nil)
				if err != tc.err || !slices.Equal(onlyEvents(got), tc.want) {
					t.Errorf("got %+v, %v", got, err)
				}
				if tc.err == errStalled && took != last+stallLimit {
					t.Errorf("noticed after %v", took-last)
				}
			})
		})
	}
}

// A slow callback must not hide a gap. When it returns, the time limit has
// passed and samples from after the gap are waiting, both at once.
func TestLiveGapBehindSlowCallback(t *testing.T) {
	const ms = time.Millisecond
	onset, known := Event{Onset: true}, Event{Partial: "one"}
	for _, tc := range []struct {
		name string
		slow time.Duration // the callback
		gap  time.Duration
		rest []byte
		want []Event
		err  error
	}{
		{"then quiet", 5 * time.Second, 2100 * ms, hiss(3 * time.Second), []Event{onset, known}, errStalled},
		{"then words", 5 * time.Second, 2100 * ms, slices.Concat(two, hiss(3*time.Second)), []Event{onset, known}, errStalled},
		// The callback alone is no gap, but in the end the words are as old.
		{"no gap", 5 * time.Second, frameTime, hiss(5 * time.Second), []Event{onset, known}, errBehind},
		{"no gap, shorter callback", 2500 * ms, frameTime, hiss(5 * time.Second), []Event{onset, known, {Final: "one"}}, errUnplugged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := newMic().say(hiss(listenPause), one, hiss(300*ms)).lose(tc.gap - frameTime).say(tc.rest).fail(errUnplugged)
				slept := false
				got, _, err := hear(t, t.Context(), m, after(50*ms), func(at time.Duration) {
					if !slept && at >= listenPause+word+300*ms {
						slept = true
						time.Sleep(tc.slow)
					}
				})
				if err != tc.err || !slept || !slices.Equal(onlyEvents(got), tc.want) {
					t.Errorf("got %+v, %v", got, err)
				}
			})
		})
	}
}

// A microphone does not end by itself. Unlike a recording that is over, one
// that stops leaves its last words unresolved, wherever that happens.
func TestLiveEnds(t *testing.T) {
	const ms = time.Millisecond
	speech := slices.Concat(hiss(listenPause), one)
	for _, tc := range []struct {
		name string
		pcm  []byte
		want []Event
	}{
		{"in quiet", hiss(listenPause), nil},
		{"in a word", speech, []Event{{Onset: true}}},
		{"before the text", slices.Concat(speech, hiss(160*ms)), []Event{{Onset: true}}},
		{"after the text", slices.Concat(speech, hiss(600*ms)), []Event{{Onset: true}, {Partial: "one"}}},
	} {
		for _, end := range []struct{ err, want error }{{io.EOF, errStalled}, {io.ErrUnexpectedEOF, errStalled}, {errUnplugged, errUnplugged}} {
			t.Run(tc.name+" "+end.err.Error(), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					m := newMic().say(tc.pcm).fail(end.err)
					got, took, err := hear(t, t.Context(), m, after(50*ms), nil)
					if err != end.want || took != m.now || !slices.Equal(onlyEvents(got), tc.want) {
						t.Errorf("got %+v, %v after %v", got, err, took)
					}
				})
			})
		}
	}
}

// Opening a microphone can take longer than a gap may last later.
func TestLiveFirstSamples(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first time.Duration
		took  time.Duration
		err   error
	}{
		{"never", time.Hour, firstLimit, errNoFirst},
		{"at the limit", firstLimit, firstLimit, errNoFirst},
		{"in time", firstLimit - frameTime, firstLimit - frameTime + word + stallLimit, errStalled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := newMic().lose(tc.first - frameTime).say(hiss(word + frameTime))
				got, took, err := hear(t, t.Context(), m, after(0), nil)
				if err != tc.err || took != tc.took || len(got) != 0 {
					t.Errorf("got %+v, %v after %v", got, err, took)
				}
			})
		})
	}
}

// Muting takes effect at once, also while a Read is blocked, but the helper
// has to be gone first. What it says by then is not reported.
func TestLiveCancelWhileHelperEnds(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct {
		name string
		gap  time.Duration // since the last samples
	}{{"while samples come", 0}, {"while none come", time.Second}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				m := newMic().say(hiss(listenPause), one, hiss(200*ms)).lose(tc.gap).say(hiss(3 * time.Second))
				muted := listenPause + word + 200*ms + tc.gap/2 + ms
				time.AfterFunc(muted, cancel)
				got, took, err := hear(t, ctx, m, fake(func(ctx context.Context, a Audio) (string, error) {
					<-ctx.Done()
					time.Sleep(100 * ms)
					return spoken(a), nil
				}), nil)
				if err != context.Canceled || took != muted+100*ms || !slices.Equal(onlyEvents(got), []Event{{Onset: true}}) {
					t.Errorf("got %+v, %v after %v", got, err, took-muted)
				}
			})
		})
	}
}

// The caller can also end while listening is already over for another reason
// and only waits for helpers. What it is told then is that it ended.
func TestListenCallerEndsDuringCleanup(t *testing.T) {
	const ms = time.Millisecond
	speech := slices.Concat(hiss(listenPause), one, hiss(200*ms))
	tooLong := append(hiss(listenPause), bytes.Repeat(append(bytes.Clone(one[:200*bytesPerSec/1000]), hiss(100*ms)...), 101)...)
	for _, tc := range []struct {
		name   string
		listen func(context.Context, io.Reader, Transcriber, func(Event)) error
		pcm    []byte
		end    error // of the input
		warm   bool  // the preloaded helper is slow to exit, not a transcription
		want   error // if the caller does not end
	}{
		{"recording fails", ListenPCM, speech, errUnplugged, false, errUnplugged},
		{"recording is over", ListenPCM, tooLong, io.EOF, false, nil},
		{"microphone fails", live, speech, errUnplugged, false, errUnplugged},
		{"microphone stops", live, speech, io.EOF, false, errStalled},
		{"preloaded helper", live, hiss(listenPause), errUnplugged, true, errUnplugged},
	} {
		for _, ends := range []bool{false, true} {
			name := tc.name
			if ends {
				name += ", then the caller ends"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					exits := 0
					slowExit := func() {
						if exits++; ends {
							time.AfterFunc(900*ms, cancel)
						}
						time.Sleep(time.Second)
					}
					tr := Transcriber(fake(func(ctx context.Context, _ Audio) (string, error) {
						<-ctx.Done()
						slowExit()
						return "late", nil
					}))
					if tc.warm {
						tr = warmStub{tr, tr, slowExit}
					}
					err := tc.listen(ctx, newMic().say(tc.pcm).fail(tc.end), tr, func(e Event) {
						if ctx.Err() != nil || e.Partial+e.Final != "" {
							t.Errorf("%+v", e)
						}
					})
					want := tc.want
					if ends {
						want = context.Canceled
					}
					if err != want || exits != 1 {
						t.Errorf("got %v, want %v, %d exits", err, want, exits)
					}
				})
			})
		}
	}
}
