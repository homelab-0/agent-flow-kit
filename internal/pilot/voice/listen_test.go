package voice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

const listenPause = time.Second

// near allows for the detector's reaction time at both ends.
func near(got, want time.Duration) bool { return (got - want).Abs() <= 100*time.Millisecond }

var one, two = buzz(word), samplesScaled(buzz(word), 0.8)

// spoken finds which of these two are in a clip.
func spoken(a Audio) string {
	var found []string
	if bytes.Contains(a.pcm, one[4*frameBytes:6*frameBytes]) {
		found = append(found, "one")
	}
	if bytes.Contains(a.pcm, two[4*frameBytes:6*frameBytes]) {
		found = append(found, "two")
	}
	return strings.Join(found, " ")
}

// paced runs ListenPCM on pcm with a transcriber that takes delay for each
// clip. It returns the clips and the events, but no levels.
func paced(t *testing.T, pcm []byte, delay time.Duration) (events []Event, clips []Audio, err error) {
	err = ListenPCM(t.Context(), bytes.NewReader(pcm), fake(func(ctx context.Context, a Audio) (string, error) {
		clips = append(clips, a)
		if a.Duration() > MaxDuration || !bytes.Contains(pcm, a.pcm) {
			t.Error("not one piece of the input:", a.Duration())
		}
		select {
		case <-time.After(delay):
			return spoken(a), nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}), func(e Event) {
		if e != (Event{Level: e.Level}) {
			events = append(events, e)
		}
	})
	return events, clips, err
}

// Quiet at the end of speech needs no room, but sound past the limit does.
func TestListenPauseAtLimit(t *testing.T) {
	const ms = time.Millisecond
	// With 540 ms of pre-roll, 340 ms more reach the limit exactly. The
	// detector hears a sound for one more frame.
	talk := bytes.Repeat(append(bytes.Clone(one[:200*bytesPerSec/1000]), hiss(100*ms)...), 97)
	final, tooLong := Event{Final: "one"}, Event{Dropped: true, TooLong: true}
	for _, tc := range []struct {
		name string
		rest []byte
		want Event
	}{
		{"part of the pause fits", nil, final},
		{"no pause fits", buzz(340 * ms), final},
		{"sound goes on", buzz(400 * ms), tooLong},
		{"sound resumes", slices.Concat(hiss(500*ms), two), tooLong},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				got, clips, err := paced(t, slices.Concat(hiss(listenPause), talk, tc.rest, hiss(listenPause)), 50*ms)
				got = slices.DeleteFunc(got, func(e Event) bool { return e == Event{Partial: "one"} })
				if want := []Event{{Onset: true}, tc.want}; err != nil || !slices.Equal(got, want) {
					t.Errorf("got %+v, %v", got, err)
				}
				if tc.want == final && !bytes.Contains(clips[len(clips)-1].pcm, tc.rest) {
					t.Error("lost the last sound")
				}
			})
		})
	}
}

// Every utterance has all of its pre-roll, even if that began in the pause
// that ended the last one, and whenever the text of that arrived.
func TestListenPreRollAfterPause(t *testing.T) {
	const ms = time.Millisecond
	soft := samples(200*ms, func(int) float64 { return 40 }) // too quiet to notice
	apart := []Event{{Onset: true}, {Partial: "one"}, {Final: "one"}, {Onset: true}, {Partial: "two"}, {Final: "two"}}
	joined := []Event{{Onset: true}, {Onset: true, Joined: true}, {Partial: "two"}, {Partial: "one two"}, {Final: "one two"}}
	for _, tc := range []struct {
		name  string
		delay time.Duration
		want  []Event
	}{
		{"text at once", 50 * ms, apart},
		{"text after the pause", 660 * ms, apart},
		{"text too late", 2000 * ms, joined},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				got, clips, err := paced(t, slices.Concat(hiss(listenPause), one, hiss(640*ms), soft, two, hiss(5*time.Second)), tc.delay)
				if err != nil || !slices.Equal(got, tc.want) {
					t.Fatalf("got %+v, %v", got, err)
				}
				// The first clip with the second word has nothing else in it.
				if d := clips[1].Duration(); !bytes.Contains(clips[1].pcm, soft) || !near(d, preRoll-60*ms+word+settlePause) {
					t.Error("lost the start of the second word, transcribed", d)
				}
			})
		})
	}
}

// ownContext is a caller's own type. A context derived from it hears of its
// end from another goroutine, so a little later.
type ownContext struct {
	context.Context
	done  chan struct{}
	ended atomic.Bool
}

func (c *ownContext) Done() <-chan struct{} { return c.done }

func (c *ownContext) Err() error {
	if c.ended.Load() {
		return context.Canceled
	}
	return nil
}

func (c *ownContext) end() {
	if !c.ended.Swap(true) {
		time.AfterFunc(time.Millisecond, func() { close(c.done) })
	}
}

// Nothing follows the end of the caller's context, and it is what is reported.
func TestListenCallerEnds(t *testing.T) {
	broken := errors.New("broken helper")
	for _, tc := range []struct {
		name  string
		quiet time.Duration // before EOF
		err   error         // from the helper, as the context ends
		last  Event         // or the event during which it ends
	}{
		{"before the final text", 0, nil, Event{Partial: "one"}},
		{"at the last event", word, nil, Event{Final: "one"}},
		{"as the helper fails", word, broken, Event{Onset: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := &ownContext{Context: t.Context(), done: make(chan struct{})}
				var last Event
				err := ListenPCM(ctx, bytes.NewReader(slices.Concat(hiss(word), one, hiss(tc.quiet))), fake(func(context.Context, Audio) (string, error) {
					if tc.err != nil {
						ctx.end()
					}
					return "one", tc.err
				}), func(e Event) {
					if ctx.Err() != nil {
						t.Errorf("after the end: %+v", e)
					}
					if e != (Event{Level: e.Level}) {
						last = e
					}
					if tc.err == nil && e == tc.last {
						ctx.end()
					}
				})
				if err != context.Canceled || last != tc.last {
					t.Errorf("got %v after %+v", err, last)
				}
				time.Sleep(word) // until the reader has ended too
			})
		})
	}
}

// Input that fails has not ended, so it must not complete an utterance.
func TestListenPCMErrors(t *testing.T) {
	lost := errors.New("lost input")
	in := io.MultiReader(bytes.NewReader(append(hiss(word), buzz(word)...)), iotest.ErrReader(lost))
	err := ListenPCM(t.Context(), in, fake(func(context.Context, Audio) (string, error) { return "yes", nil }), func(e Event) {
		if e.Final != "" || e.Dropped {
			t.Errorf("%+v", e)
		}
	})
	if err != lost {
		t.Error(err)
	}
}

// lastRead returns err once, together with its last n bytes. After that it
// has ended, so an error that gets lost looks like a normal end.
type lastRead struct {
	pcm []byte
	n   int
	err error
}

func (r *lastRead) Read(b []byte) (int, error) {
	if more := len(r.pcm) - r.n; more > 0 {
		n := copy(b, r.pcm[:more])
		r.pcm = r.pcm[n:]
		return n, nil
	}
	n, err := copy(b, r.pcm), r.err
	*r = lastRead{err: io.EOF}
	return n, err
}

// Only a plain io.EOF completes the last utterance, whatever arrives with it.
func TestListenLastRead(t *testing.T) {
	speech := append(hiss(word), buzz(word)...)
	for _, tc := range []struct {
		name    string
		tail, n int // bytes after the last whole frame, and bytes read with the error
	}{
		{"alone", 0, 0},
		{"with a whole frame", 0, frameBytes},
		{"with the rest of a frame", 0, 2},
		{"after part of a frame", 6, 0},
		{"with part of a frame", 6, 6},
	} {
		for _, end := range []error{io.EOF, io.ErrUnexpectedEOF, errors.New("lost input"), fmt.Errorf("lost input: %w", io.EOF)} {
			for name, listen := range map[string]func(context.Context, io.Reader, Transcriber, func(Event)) error{"paced": ListenPCM, "unpaced": listen} {
				t.Run(fmt.Sprint(name, " ", end, " ", tc.name), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						var clip []byte
						var got []Event
						in := &lastRead{append(bytes.Clone(speech), make([]byte, tc.tail)...), tc.n, end}
						start := time.Now()
						err := listen(t.Context(), in, fake(func(_ context.Context, a Audio) (string, error) { clip = a.pcm; return "yes", nil }), func(e Event) {
							if e.Onset || e.Final != "" || e.Dropped {
								got = append(got, e)
							}
						})
						want, wantErr := []Event{{Onset: true}}, end
						if end == io.EOF {
							want, wantErr = append(want, Event{Final: "yes"}), nil
							if !bytes.HasSuffix(speech, clip) {
								t.Error("did not transcribe exactly the whole frames")
							}
							if d := time.Since(start); name == "paced" && d != 2*word {
								t.Error("ended after", d)
							}
						}
						if err != wantErr || !slices.Equal(got, want) {
							t.Errorf("got %+v, %v", got, err)
						}
					})
				})
			}
		}
	}
}

// In the pause after speech its words can already be known, or on their way.
// If the input then fails, nobody knows whether more was said.
func TestListenErrorInPause(t *testing.T) {
	for _, slow := range []bool{false, true} {
		t.Run(fmt.Sprint("slow ", slow), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls, levels, running := 0, 0, false
				var got []Event
				in := &lastRead{slices.Concat(hiss(word), buzz(word), hiss(endPause-100*time.Millisecond)), frameBytes, io.ErrUnexpectedEOF}
				err := ListenPCM(t.Context(), in, fake(func(ctx context.Context, _ Audio) (string, error) {
					calls, running = calls+1, true
					if slow {
						<-ctx.Done()
						time.Sleep(50 * time.Millisecond)
					}
					running = false
					return "yes", nil
				}), func(e Event) {
					if e == (Event{Level: e.Level}) {
						levels++
					} else {
						got = append(got, e)
					}
				})
				want := []Event{{Onset: true}, {Partial: "yes"}}
				if slow {
					want = want[:1]
				}
				if err != io.ErrUnexpectedEOF || !slices.Equal(got, want) {
					t.Errorf("got %+v, %v", got, err)
				}
				if calls != 1 || running {
					t.Error("calls", calls, "running", running)
				}
				if levels != 12 { // the frame that came with the error counts too
					t.Error("levels", levels)
				}
			})
		})
	}
}

func TestListenPCMAtEOF(t *testing.T) {
	var got []Event
	levels, peak := 0, 0.0
	pcm := slices.Concat(make([]byte, bytesPerSec/2), buzz(word), []byte{1})
	start := time.Now()
	err := ListenPCM(t.Context(), bytes.NewReader(pcm), fake(func(context.Context, Audio) (string, error) { return "yes", nil }), func(e Event) {
		if e == (Event{Level: e.Level}) {
			if levels++; levels <= 4 && e.Level != 0 {
				t.Error("digital silence at level", e.Level)
			}
			peak = max(peak, e.Level)
			return
		}
		got = append(got, e)
	})
	if err != nil || !slices.Equal(got, []Event{{Onset: true}, {Partial: "yes"}, {Final: "yes"}}) {
		t.Fatal(got, err)
	}
	if levels != 8 || peak < 0.5 || peak > 1 {
		t.Error("levels", levels, peak)
	}
	if d := time.Since(start); d < 700*time.Millisecond {
		t.Error("not paced", d)
	}
}
