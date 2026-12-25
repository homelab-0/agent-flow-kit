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

// session feeds listen by hand, faster than real time.
type session struct {
	*testing.T
	in     *io.PipeWriter
	events chan Event // without levels
	done   chan error
	cancel context.CancelFunc
}

func open(t *testing.T, tr Transcriber) *session {
	ctx, cancel := context.WithCancel(t.Context())
	r, w := io.Pipe()
	s := &session{t, w, make(chan Event, 100), make(chan error, 1), cancel}
	go func() {
		s.done <- listen(ctx, r, tr, func(e Event) {
			if e != (Event{Level: e.Level}) {
				s.events <- e
			}
		})
		r.Close()
	}()
	t.Cleanup(func() { cancel(); r.Close() })
	return s
}

func (s *session) say(clips ...[]byte) {
	s.Helper()
	if _, err := s.in.Write(slices.Concat(clips...)); err != nil {
		s.Fatal(err)
	}
}

func (s *session) want(want Event) {
	s.Helper()
	select {
	case got := <-s.events:
		if got != want {
			s.Fatalf("got %+v, want %+v", got, want)
		}
	case <-time.After(5 * time.Second):
		s.Fatalf("no %+v", want)
	}
}

// next returns the next event, whatever it is. One that never comes fails the
// test instead of blocking all the others.
func (s *session) next() Event {
	s.Helper()
	select {
	case e := <-s.events:
		return e
	case <-time.After(5 * time.Second):
		s.Fatal("no more events")
	}
	return Event{}
}

func (s *session) end(want error) {
	s.Helper()
	select {
	case err := <-s.done:
		if !errors.Is(err, want) {
			s.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		s.Fatal("still listening")
	}
	if len(s.events) > 0 {
		s.Fatalf("extra event %+v", <-s.events)
	}
}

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

// The caller can also end after the input did, while a helper takes its time to
// exit. That is still what is reported. If the caller stays, the input decides.
func TestListenCallerEndsWhileStopping(t *testing.T) {
	talk := bytes.Repeat(append(bytes.Clone(one[:200*bytesPerSec/1000]), hiss(100*time.Millisecond)...), 97)
	speech := slices.Concat(hiss(listenPause), one, hiss(200*time.Millisecond))
	// Nothing is unresolved after this, but its transcription was only withdrawn.
	tooLong := slices.Concat(hiss(listenPause), talk, one, one)
	lost, broken := errors.New("lost input"), errors.New("broken helper")
	for _, tc := range []struct {
		name   string
		pcm    []byte
		end    error // of the input
		warmed bool  // the slow one is a preloaded helper, not a transcription
		want   error // if the caller stays
		answer fake  // of the preloaded helper, if it gets a whole utterance
		final  bool  // that is reported
	}{
		{"transcribing, input fails", speech, lost, false, lost, nil, false},
		{"transcribing, input ends", tooLong, io.EOF, false, nil, nil, false},
		{"preloaded, input fails", hiss(listenPause), lost, true, lost, nil, false},
		{"preloaded, input ends", hiss(listenPause), io.EOF, true, nil, nil, false},
		{"preloaded, after a final", speech, io.EOF, true, nil, func(context.Context, Audio) (string, error) { return "one", nil }, true},
		{"preloaded, transcription fails", speech, io.EOF, true, broken, func(context.Context, Audio) (string, error) { return "", broken }, false},
	} {
		for _, ends := range []bool{false, true} {
			t.Run(fmt.Sprint(tc.name, ", caller ends ", ends), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					exits := 0
					exit := func() {
						time.Sleep(time.Second) // long after the last of the input
						if ends {
							cancel()
						}
						time.Sleep(time.Second)
						exits++
					}
					var tr Transcriber = fake(func(ctx context.Context, _ Audio) (string, error) {
						<-ctx.Done()
						exit()
						return "late", nil
					})
					if tc.answer != nil {
						tr = tc.answer
					}
					if tc.warmed {
						tr = warmStub{tr, tr, exit}
					}
					final := false
					err := ListenPCM(ctx, &lastRead{pcm: tc.pcm, err: tc.end}, tr, func(e Event) {
						final = final || e.Final != ""
						if ctx.Err() != nil || !tc.final && (e.Partial != "" || e.Final != "") {
							t.Errorf("unexpected %+v", e)
						}
					})
					want := tc.want
					if ends {
						want = context.Canceled
					}
					if err != want || exits != 1 || final != tc.final {
						t.Errorf("got %v, want %v, after %d exits, final %v", err, want, exits, final)
					}
				})
			})
		}
	}
}

func TestListenKeepsPreRollAndHesitation(t *testing.T) {
	var got Audio
	s := open(t, fake(func(_ context.Context, a Audio) (string, error) { got = a; return " one\n two ", nil }))
	mark := samples(20*time.Millisecond, func(int) float64 { return 40 }) // too quiet to notice
	s.say(hiss(2*time.Second), mark, hiss(300*time.Millisecond), buzz(word), hiss(620*time.Millisecond), buzz(word), hiss(listenPause))
	s.want(Event{Onset: true})
	s.want(Event{Partial: "one two"})
	s.want(Event{Final: "one two"})
	s.in.Close()
	s.end(nil)
	if !bytes.Contains(got.pcm, mark) {
		t.Error("lost quiet audio before the onset")
	}
	// 600 ms of pre-roll includes the first 60 ms of the word.
	if want := preRoll - 60*time.Millisecond + 2*word + 620*time.Millisecond + settlePause; !near(got.Duration(), want) {
		t.Errorf("transcribed %v, want %v", got.Duration(), want)
	}
}

// A new onset must get through a transcriber that ignores cancellation, and
// the old text must never appear. Its words are not lost either.
func TestListenOnsetPreemptsSlowTranscription(t *testing.T) {
	for _, tc := range []struct {
		name string
		gap  time.Duration
		join bool
	}{
		{"continues", 1200 * time.Millisecond, true},
		{"continues at the last moment", 1800 * time.Millisecond, true},
		{"replaces just after", 2200 * time.Millisecond, false},
		{"replaces", 5 * time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			var calls, running atomic.Int32
			var lengths []time.Duration
			var first context.Context
			s := open(t, fake(func(ctx context.Context, a Audio) (string, error) {
				if running.Add(1) > 1 {
					t.Error("overlapping transcriptions")
				}
				defer running.Add(-1)
				lengths = append(lengths, a.Duration())
				switch calls.Add(1) {
				case 1:
					first = ctx
					close(started)
					<-release
					return "stale", nil
				case 2:
					return "Stop.", nil
				}
				return "Search. Stop.", nil
			}))
			s.say(hiss(listenPause), buzz(word), hiss(tc.gap))
			s.want(Event{Onset: true})
			<-started
			s.say(buzz(word))
			s.want(Event{Onset: true, Joined: tc.join}) // still blocked in the first call
			if first.Err() == nil {
				t.Error("the first call was not cancelled at once")
			}
			s.say(hiss(listenPause))
			close(release)
			s.want(Event{Partial: "Stop."})
			if tc.join {
				s.want(Event{Partial: "Search. Stop."})
				s.want(Event{Final: "Search. Stop."})
			} else {
				s.want(Event{Final: "Stop."})
			}
			s.in.Close()
			s.end(nil)
			if !near(lengths[1], preRoll-60*time.Millisecond+word+settlePause) || tc.join != (len(lengths) == 3) {
				t.Error(lengths)
			}
			if tc.join && lengths[2] < lengths[0]+lengths[1] {
				t.Error("lost the first words", lengths)
			}
		})
	}
}

func TestListenPartialsWhileSpeaking(t *testing.T) {
	s := open(t, fake(func(_ context.Context, a Audio) (string, error) {
		if a.Duration() < 2*time.Second {
			return "open", nil
		}
		return "open google", nil
	}))
	s.say(hiss(listenPause), buzz(600*time.Millisecond))
	s.want(Event{Onset: true})
	s.want(Event{Partial: "open"}) // before any pause
	s.say(buzz(1200*time.Millisecond), hiss(listenPause))
	s.want(Event{Partial: "open google"})
	s.want(Event{Final: "open google"})
	s.in.Close()
	s.end(nil)
}

func TestListenWithoutWords(t *testing.T) {
	calls := 0
	s := open(t, fake(func(context.Context, Audio) (string, error) { calls++; return "(cough)", nil }))
	click := append(buzz(20*time.Millisecond), hiss(300*time.Millisecond)...)
	s.say(hiss(listenPause), click, click, click, make([]byte, bytesPerSec))
	s.say(hiss(listenPause), buzz(word), hiss(listenPause))
	s.want(Event{Onset: true}) // for the buzz, not the clicks
	s.want(Event{Dropped: true})
	s.in.Close()
	s.end(nil)
	if calls != 1 {
		t.Error(calls, "calls")
	}
}

func TestListenEndlessSound(t *testing.T) {
	s := open(t, fake(func(ctx context.Context, a Audio) (string, error) {
		if a.Duration() > 2*time.Second {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return "after", nil
	}))
	// Syllables 100 ms apart, so the noise floor cannot catch up.
	long := bytes.Repeat(append(buzz(200*time.Millisecond), hiss(100*time.Millisecond)...), 110)
	s.say(hiss(listenPause), long)
	s.want(Event{Onset: true})
	for {
		e := s.next()
		if e.Dropped {
			if !e.TooLong {
				t.Error("taken for a noise")
			}
			break
		}
		if e.Partial == "" {
			t.Fatalf("%+v", e)
		}
	}
	s.say(hiss(listenPause), buzz(word), hiss(listenPause))
	s.want(Event{Onset: true})
	s.want(Event{Partial: "after"})
	s.want(Event{Final: "after"})
}

func TestListenCancelAndFailure(t *testing.T) {
	started, exited := make(chan struct{}), false
	s := open(t, fake(func(ctx context.Context, _ Audio) (string, error) {
		close(started)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		exited = true
		return "late", nil
	}))
	s.say(hiss(listenPause), buzz(word), hiss(listenPause))
	s.want(Event{Onset: true})
	<-started
	s.cancel()
	s.end(context.Canceled)
	if !exited {
		t.Error("returned with a transcription running")
	}

	broken := errors.New("broken helper")
	written := make(chan struct{})
	s = open(t, fake(func(ctx context.Context, _ Audio) (string, error) {
		// The error ends listening, which closes the pipe say writes to.
		select {
		case <-written:
		case <-ctx.Done():
		}
		return "", broken
	}))
	s.say(hiss(listenPause), buzz(word), hiss(400*time.Millisecond))
	close(written)
	s.want(Event{Onset: true})
	s.end(broken)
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

// A sound that runs past the limit may have held words, unlike a noise. The
// event must say which it was, once, and nothing more is heard until a pause.
func TestListenTooLong(t *testing.T) {
	const ms = time.Millisecond
	// Syllables 100 ms apart, so the noise floor cannot catch up.
	talk := func(d time.Duration) []byte {
		return bytes.Repeat(append(buzz(200*ms), hiss(100*ms)...), int(d/(300*ms)))
	}
	onset, joined := Event{Onset: true}, Event{Onset: true, Joined: true}
	noise, tooLong := Event{Dropped: true}, Event{Dropped: true, TooLong: true}
	for _, tc := range []struct {
		name  string
		clips [][]byte
		want  []Event
	}{
		{"noise", [][]byte{buzz(word)}, []Event{onset, noise}},
		{"just short enough", [][]byte{talk(MaxDuration - 1500*ms)}, []Event{onset, noise}},
		{"too long", [][]byte{talk(MaxDuration)}, []Event{onset, tooLong}},
		{"far too long", [][]byte{talk(3 * MaxDuration)}, []Event{onset, tooLong}},
		{"goes on after a short pause", [][]byte{talk(MaxDuration), hiss(500 * ms), talk(3 * time.Second)}, []Event{onset, tooLong}},
		{"then a noise", [][]byte{talk(MaxDuration), hiss(listenPause), buzz(word)}, []Event{onset, tooLong, onset, noise}},
		{"twice", [][]byte{talk(MaxDuration), hiss(listenPause), talk(MaxDuration)}, []Event{onset, tooLong, onset, tooLong}},
		{"joined", [][]byte{talk(3 * time.Second), hiss(listenPause), talk(MaxDuration)}, []Event{onset, joined, tooLong}},
		{"no room to join", [][]byte{talk(MaxDuration - 1500*ms), hiss(listenPause), buzz(word)}, []Event{onset, onset, noise}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Nothing is recognized until all is said, and then no words.
			release := make(chan struct{})
			s := open(t, fake(func(ctx context.Context, _ Audio) (string, error) {
				select {
				case <-release:
					return "", nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}))
			s.say(hiss(listenPause), slices.Concat(tc.clips...), hiss(listenPause))
			close(release)
			for _, want := range tc.want {
				s.want(want)
			}
			s.in.Close()
			s.end(nil)
		})
	}
}
