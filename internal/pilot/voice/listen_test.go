package voice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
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

const pause = time.Second

// near allows for the detector's reaction time at both ends.
func near(got, want time.Duration) bool { return (got - want).Abs() <= 100*time.Millisecond }

func TestListenKeepsPreRollAndHesitation(t *testing.T) {
	var got Audio
	s := open(t, fake(func(_ context.Context, a Audio) (string, error) { got = a; return " one\n two ", nil }))
	mark := samples(20*time.Millisecond, func(int) float64 { return 40 }) // too quiet to notice
	s.say(hiss(2*time.Second), mark, hiss(300*time.Millisecond), buzz(word), hiss(620*time.Millisecond), buzz(word), hiss(pause))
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
	s.say(hiss(pause), long)
	s.want(Event{Onset: true})
	for e := range s.events {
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
	s.say(hiss(pause), buzz(word), hiss(pause))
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
	s.say(hiss(pause), buzz(word), hiss(pause))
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
	s.say(hiss(pause), buzz(word), hiss(400*time.Millisecond))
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
		{"then a noise", [][]byte{talk(MaxDuration), hiss(pause), buzz(word)}, []Event{onset, tooLong, onset, noise}},
		{"twice", [][]byte{talk(MaxDuration), hiss(pause), talk(MaxDuration)}, []Event{onset, tooLong, onset, tooLong}},
		{"joined", [][]byte{talk(3 * time.Second), hiss(pause), talk(MaxDuration)}, []Event{onset, joined, tooLong}},
		{"no room to join", [][]byte{talk(MaxDuration - 1500*ms), hiss(pause), buzz(word)}, []Event{onset, onset, noise}},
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
			s.say(hiss(pause), slices.Concat(tc.clips...), hiss(pause))
			close(release)
			for _, want := range tc.want {
				s.want(want)
			}
			s.in.Close()
			s.end(nil)
		})
	}
}
