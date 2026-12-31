package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice/voicetest"
)

// inertRecognizer hears nothing and counts how often it is closed.
type inertRecognizer struct{ used, closed int }

func (r *inertRecognizer) Transcribe(context.Context, voice.Audio) (string, error) {
	r.used++
	return "", voice.ErrNoSpeech
}
func (r *inertRecognizer) Close() { r.closed++ }

// inertReader makes no sound. Like voice.Speaker, it takes the text only once state
// reports no hold, then asks again at every change until finish or the end of ctx.
type inertReader struct {
	closed  int
	begun   func()        // before the first look at state
	texts   []string      // that it started to read
	silent  bool          // held now
	finish  chan struct{} // nil finishes at once
	outcome error
}

func (r *inertReader) Close() { r.closed++ }

func (r *inertReader) ReadPausable(ctx context.Context, text string, state func() (bool, <-chan struct{})) error {
	if r.begun != nil {
		r.begun()
	}
	for started := false; ; {
		held, changed := state()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.silent = held
		if !held && !started {
			started, r.texts = true, append(r.texts, text)
		}
		finish := r.finish
		if held {
			finish = nil
		} else if finish == nil {
			return r.outcome
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		case <-finish:
			return r.outcome
		}
	}
}

// openInertSpeech opens the speech of a grant around r.
func openInertSpeech(t *testing.T, ctx context.Context, r *inertReader) nativeSpeech {
	t.Helper()
	s, err := openSpeech(ctx,
		func(func() error) (nativeRecognizer, string, error) { return new(inertRecognizer), "Inert", nil },
		func() (nativeReader, error) { return r, nil })
	if err != nil || s.speak == nil {
		t.Fatal(err)
	}
	return s
}

func isEmpty(s nativeSpeech) bool {
	return s.transcribe == nil && s.speak == nil && s.label == "" && s.close == nil
}

// speechWant is the error of speech where a browser would return want.
func speechWant(want error) error {
	if want == errOtherGrant {
		return errOtherSpeech
	}
	return want
}

// Opening looks for nothing without permission.
func TestPilotNativeSpeechOpenNeedsAGrant(t *testing.T) {
	for _, tc := range revoked {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g, clock := newTestGrant(t, t.Context())
				ctx := tc.ctx(t, g, clock)
				if grantOf(ctx) != nil && tc.want == errOtherGrant {
					return // it can open speech of its own
				}
				s, err := openSpeech(ctx, func(func() error) (nativeRecognizer, string, error) {
					t.Error("looked for a model")
					return nil, "", errNoSpeechModel
				}, nil)
				if !errors.Is(err, speechWant(tc.want)) || !isEmpty(s) {
					t.Errorf("%v, want %v", err, tc.want)
				}
			})
		})
	}
}

// If permission ends during a slow step, no later step begins, what was opened is closed
// once, and the reason comes before any other error.
func TestPilotNativeSpeechOpenLosesTheGrant(t *testing.T) {
	refusal := errors.New("refused")
	for _, why := range []error{context.Canceled, errGrantSlept, refusal} {
		for _, tc := range []struct {
			name         string
			hears, reads error // what the steps return
			late         bool  // it ends in the second step
			closed       [2]int
		}{
			{"recognizer", nil, nil, false, [2]int{1, 0}},
			{"failed recognizer", errNoSpeechModel, nil, false, [2]int{0, 0}},
			{"reader", nil, nil, true, [2]int{1, 1}},
			{"missing reader", nil, errors.New("missing"), true, [2]int{1, 0}},
		} {
			t.Run(tc.name+"/"+why.Error(), func(t *testing.T) {
				g, clock := newTestGrant(t, t.Context())
				var refused error
				ctx, cancel := context.WithCancel(turn.WithCheck(g, func() error { return refused }))
				defer cancel()
				end := func() {
					switch why {
					case errGrantSlept:
						clock.sleep(time.Second)
					case refusal:
						refused = why
					default:
						cancel()
					}
				}
				hears, reads := new(inertRecognizer), new(inertReader)
				s, err := openSpeech(ctx, func(permit func() error) (nativeRecognizer, string, error) {
					if err := permit(); err != nil {
						t.Error("not permitted yet:", err)
					}
					if !tc.late {
						end()
						if permit() != why {
							t.Error("still permitted")
						}
					}
					return hears, "Inert", tc.hears
				}, func() (nativeReader, error) {
					if end(); !tc.late {
						t.Error("looked for a reader")
					}
					return reads, tc.reads
				})
				if got := [2]int{hears.closed, reads.closed}; err != why || !isEmpty(s) || got != tc.closed {
					t.Errorf("%v, closed %v, want %v", err, got, tc.closed)
				}
			})
		}
	}
}

// Opening uses nothing yet. Only close releases it, once, also after the grant.
func TestPilotNativeSpeechOpens(t *testing.T) {
	missing := errors.New("missing")
	for _, noReader := range []error{nil, missing} {
		g, _ := newTestGrant(t, t.Context())
		ctx, hold := turn.New(g)
		hold.Set(true) // someone is talking, which is no reason to wait here
		hears, reads := new(inertRecognizer), &inertReader{begun: func() { t.Error("read aloud") }}
		s, err := openSpeech(ctx,
			func(func() error) (nativeRecognizer, string, error) { return hears, "Inert", nil },
			func() (nativeReader, error) { return reads, noReader })
		if err != nil || s.transcribe != voice.Transcriber(hears) || (s.speak == nil) != (noReader != nil) {
			t.Fatal(err, s.transcribe, s.speak == nil)
		}
		if silent := strings.Contains(s.label, "Text replies only"); !strings.HasPrefix(s.label, "Inert") || silent != (noReader != nil) {
			t.Error(s.label)
		}
		g.end(context.Canceled)
		if hears.used+hears.closed+reads.closed != 0 {
			t.Error("used or closed by itself")
		}
		s.close()
		s.close()
		if hears.closed != 1 || (reads.closed == 1) != (noReader == nil) || reads.closed > 1 {
			t.Errorf("closed %d and %d times", hears.closed, reads.closed)
		}
	}
	g, _ := newTestGrant(t, t.Context())
	s, err := openSpeech(g,
		func(func() error) (nativeRecognizer, string, error) { return voice.Whisper{}, "", errNoSpeechModel },
		func() (nativeReader, error) { t.Error("looked for a reader"); return nil, missing })
	if err != errNoSpeechModel || !isEmpty(s) {
		t.Error(err)
	}
}

// Nothing is read without the permission of the session that opened the speech, not even
// if that ends while the words wait for a hold.
func TestPilotNativeSpeechSpeakNeedsTheGrant(t *testing.T) {
	for _, tc := range revoked {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g, clock := newTestGrant(t, t.Context())
				r := &inertReader{begun: func() { t.Error("started to read") }}
				s := openInertSpeech(t, g, r)
				if err := s.speak(tc.ctx(t, g, clock), "hello"); !errors.Is(err, speechWant(tc.want)) {
					t.Errorf("%v, want %v", err, tc.want)
				}
			})
		})
	}
	for _, watched := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			g, clock := newTestGrant(t, t.Context())
			r := &inertReader{begun: func() { t.Error("started to read") }}
			s := openInertSpeech(t, g, r)
			ctx, hold := turn.New(g)
			hold.Set(true)
			got := make(chan error, 1)
			go func() { got <- s.speak(ctx, "hello") }()
			synctest.Wait()
			clock.sleep(time.Second)
			if watched {
				g.watch()
			} else {
				hold.Set(false)
			}
			if err := <-got; err != errGrantSlept {
				t.Error("after a hold:", err)
			}
		})
	}
}

// The reader gets the text once, after the hold, and is silent in every later one.
func TestPilotNativeSpeechObeysHolds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, _ := newTestGrant(t, t.Context())
		r := &inertReader{finish: make(chan struct{})}
		s := openInertSpeech(t, g, r)
		ctx, hold := turn.New(g)
		hold.Set(true)
		r.begun = func() { hold.Set(true) } // someone talks again just before it starts
		got := make(chan error, 1)
		go func() { got <- s.speak(ctx, wanted) }()
		synctest.Wait()
		hold.Set(false)
		synctest.Wait()
		if len(r.texts) != 0 || !r.silent {
			t.Fatal("read during a hold", r.texts)
		}
		for _, held := range []bool{false, true, false} {
			hold.Set(held)
			synctest.Wait()
			if r.silent != held || !slices.Equal(r.texts, []string{wanted}) || len(got) != 0 {
				t.Fatalf("held %v, silent %v, read %q", held, r.silent, r.texts)
			}
		}
		close(r.finish)
		if err := <-got; err != nil {
			t.Error(err)
		}
	})
}

// Permission is asked for again after each hold and at the end. The reason comes back,
// and not just that the reading was cut off.
func TestPilotNativeSpeechStopsReading(t *testing.T) {
	broken, refusal := errors.New("reader broke"), errors.New("refused")
	for _, tc := range []struct {
		name string
		do   func(r *inertReader, hold *turn.Hold, clock *sleeper, refuse func(error), cancel func())
		want error
	}{
		{"all read", func(r *inertReader, _ *turn.Hold, _ *sleeper, _ func(error), _ func()) { close(r.finish) }, nil},
		{"reader failed", func(r *inertReader, _ *turn.Hold, _ *sleeper, _ func(error), _ func()) {
			r.outcome = broken
			close(r.finish)
		}, broken},
		{"turn cancelled", func(_ *inertReader, _ *turn.Hold, _ *sleeper, _ func(error), cancel func()) { cancel() }, context.Canceled},
		{"turn cancelled in a hold", func(_ *inertReader, hold *turn.Hold, _ *sleeper, _ func(error), cancel func()) {
			hold.Set(true)
			synctest.Wait()
			cancel()
		}, context.Canceled},
		{"slept in a hold", func(_ *inertReader, hold *turn.Hold, clock *sleeper, _ func(error), _ func()) {
			hold.Set(true)
			synctest.Wait()
			clock.sleep(time.Second)
			hold.Set(false)
		}, errGrantSlept},
		{"refused once, after a hold", func(_ *inertReader, hold *turn.Hold, _ *sleeper, refuse func(error), _ func()) {
			hold.Set(true)
			synctest.Wait()
			refuse(refusal)
			hold.Set(false)
		}, refusal},
		{"slept while reading", func(r *inertReader, _ *turn.Hold, clock *sleeper, _ func(error), _ func()) {
			clock.sleep(time.Second)
			r.outcome = broken
			close(r.finish)
		}, errGrantSlept},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g, clock := newTestGrant(t, t.Context())
				r := &inertReader{finish: make(chan struct{})}
				s := openInertSpeech(t, g, r)
				var once error
				ctx, hold := turn.New(turn.WithCheck(g, func() error { err := once; once = nil; return err }))
				ctx, cancel := context.WithCancel(ctx)
				defer cancel()
				got := make(chan error, 1)
				go func() { got <- s.speak(ctx, "hello") }()
				synctest.Wait()
				if len(r.texts) != 1 {
					t.Fatal("did not start")
				}
				tc.do(r, hold, clock, func(err error) { once = err }, cancel)
				if err := <-got; err != tc.want {
					t.Errorf("%v, want %v", err, tc.want)
				}
			})
		})
	}
}

// speechFiles are inert files in private folders. Every name of a sound program leads to
// one that refuses to run. whisper-cli would leave a mark.
type speechFiles struct{ bin, measured, models, state string }

func newSpeechFiles(t *testing.T) speechFiles {
	t.Helper()
	denied, data := t.TempDir(), t.TempDir()
	bin, measured, _ := voiceFixtureWithDenials(t, denied)
	f := speechFiles{bin, measured, filepath.Join(data, "afk", "voice"), t.TempDir()}
	f.write(t, bin+"/espeak-ng", "#!/bin/sh\necho \"$*\" > '"+bin+"/args'\ncat > '"+bin+"/text'\n")
	if err := voicetest.Check(denied, bin+"/pw-record", bin+"/pw-dump", bin+"/espeak-ng"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.models, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("AFK_STATE_DIR", f.state)
	useModelSizes(t, 4, 4)
	t.Cleanup(func() {
		for _, mark := range []string{"transcribed", "recorder", "listed"} {
			if _, err := os.Lstat(filepath.Join(bin, mark)); !os.IsNotExist(err) {
				t.Error("a program ran:", mark, err)
			}
		}
		if open := f.open(t); len(open) != 0 {
			t.Error("still open:", open)
		}
	})
	return f
}

// useModelSizes lets small files pass for the published models.
func useModelSizes(t *testing.T, tiny, base int64) {
	was := modelSizes
	modelSizes = map[string]int64{driveModels[1]: tiny, driveModels[0]: base}
	t.Cleanup(func() { modelSizes = was })
}

func (f speechFiles) write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
}

func (f speechFiles) model(t *testing.T, size string) string {
	t.Helper()
	path := filepath.Join(f.models, "ggml-"+size+".en-q5_1.bin")
	f.write(t, path, size)
	return path
}

// open lists the files of f that this process holds open.
func (f speechFiles) open(t *testing.T) (names []string) {
	t.Helper()
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range fds {
		path, _ := os.Readlink("/proc/self/fd/" + fd.Name())
		if dir := filepath.Dir(path); dir == f.bin || dir == f.models {
			names = append(names, filepath.Base(path))
		}
	}
	slices.Sort(names)
	return names
}

// score saves a benchmark of model, and spoils it so that nothing qualifies if failed.
func (f speechFiles) score(t *testing.T, model string, failed bool, age time.Duration) {
	t.Helper()
	writeVoiceScores(t, f.state, model)
	o := voiceOptions{language: "en"}
	b, err := o.loadBoard()
	if err != nil {
		t.Fatal(err)
	}
	b.Measured = b.Measured.Add(-age)
	for i := range b.Scores {
		if failed {
			b.Scores[i].Edits = b.Words
		}
	}
	data, _ := encodeVoiceBoard(b)
	path, _ := o.boardPath()
	f.write(t, path, string(data))
}

// The model that is held open is the one that the label names, and nothing else stays
// open. An error says what to do. Neither shows a folder.
func TestPilotNativeSpeechFindsAModel(t *testing.T) {
	const tiny, base = "ggml-tiny.en-q5_1.bin", "ggml-base.en-q5_1.bin"
	for _, tc := range []struct {
		name  string
		set   func(t *testing.T, f speechFiles)
		model string // held open, empty if none
		label string
		want  error
	}{
		{"nothing", func(*testing.T, speechFiles) {}, "", "", errNoSpeechModel},
		{"both", func(t *testing.T, f speechFiles) { f.model(t, "base"); f.model(t, "tiny") }, tiny, "Unmeasured · tiny.en-q5_1", nil},
		{"base only", func(t *testing.T, f speechFiles) { f.model(t, "base") }, base, "Unmeasured · base.en-q5_1", nil},
		{"other models", func(t *testing.T, f speechFiles) { f.model(t, "small") }, "", "", errNoSpeechModel},
		{"measured", func(t *testing.T, f speechFiles) { f.model(t, "tiny"); f.score(t, f.model(t, "base"), false, 0) }, base, "Measured · base.en-q5_1", nil},
		{"measured under a private name", func(t *testing.T, f speechFiles) { f.model(t, "tiny"); f.score(t, f.measured, false, 0) }, "model.bin", "Measured · your own model", nil},
		{"scores too old", func(t *testing.T, f speechFiles) {
			f.model(t, "tiny")
			f.score(t, f.model(t, "base"), false, 31*24*time.Hour)
		}, tiny, "Unmeasured · tiny.en-q5_1", nil},
		{"model changed", func(t *testing.T, f speechFiles) {
			f.score(t, f.model(t, "base"), false, 0)
			f.write(t, filepath.Join(f.models, base), "swap")
		}, base, "Unmeasured · base.en-q5_1", nil},
		{"tiny broken", func(t *testing.T, f speechFiles) {
			f.model(t, "base")
			f.write(t, filepath.Join(f.models, tiny), "<html>")
		}, base, "Unmeasured · base.en-q5_1", nil},
		{"base broken", func(t *testing.T, f speechFiles) { f.write(t, filepath.Join(f.models, base), "<html>") }, "", "", errNoSpeechModel},
		{"whisper-cli changed", func(t *testing.T, f speechFiles) {
			f.score(t, f.model(t, "base"), true, 0)
			f.write(t, f.bin+"/whisper-cli", "#!/bin/sh\ntouch "+f.bin+"/transcribed\n")
		}, base, "Unmeasured · base.en-q5_1", nil},
		{"tiny failed its benchmark", func(t *testing.T, f speechFiles) { f.model(t, "base"); f.score(t, f.model(t, "tiny"), true, 0) }, base, "Unmeasured · base.en-q5_1", nil},
		{"the only one failed", func(t *testing.T, f speechFiles) { f.score(t, f.model(t, "tiny"), true, 0) }, "", "", errBadSpeechModel},
		{"no whisper-cli", func(t *testing.T, f speechFiles) { f.model(t, "tiny"); t.Setenv("PATH", t.TempDir()) }, "", "", errNoSpeechModel},
		{"not files", func(t *testing.T, f speechFiles) {
			if err := errors.Join(os.Mkdir(filepath.Join(f.models, tiny), 0o700), unix.Mkfifo(filepath.Join(f.models, base), 0o600)); err != nil {
				t.Fatal(err)
			}
		}, "", "", errNoSpeechModel},
		{"empty and unusable", func(t *testing.T, f speechFiles) {
			f.write(t, filepath.Join(f.models, tiny), "")
			if err := os.Symlink(f.models+"/missing", filepath.Join(f.models, base)); err != nil {
				t.Fatal(err)
			}
		}, "", "", errNoSpeechModel},
		{"no absolute folder", func(t *testing.T, f speechFiles) {
			t.Chdir(t.TempDir())                                  // a relative HOME must not lead to this
			_ = os.MkdirAll("home/.local/share/afk/voice", 0o700) // or the next line fails
			f.write(t, "home/.local/share/afk/voice/"+tiny, "tiny")
			t.Setenv("XDG_DATA_HOME", "")
			t.Setenv("HOME", "home")
		}, "", "", errNoSpeechFolder},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSpeechFiles(t)
			tc.set(t, f)
			g, _ := newTestGrant(t, t.Context())
			s, err := openNativeSpeech(g)
			if err != tc.want || s.label != tc.label || isEmpty(s) != (tc.want != nil) {
				t.Fatalf("%q, %v, want %q, %v", s.label, err, tc.label, tc.want)
			}
			if err != nil {
				return // newSpeechFiles checks that nothing is left open
			}
			defer s.close()
			want := []string{"espeak-ng", tc.model, "whisper-cli"}
			slices.Sort(want)
			if got := f.open(t); !slices.Equal(got, want) {
				t.Errorf("holds %q, want %q", got, want)
			}
			if _, ok := s.transcribe.(voice.Whisper); !ok {
				t.Errorf("%T would start no helper ahead of time", s.transcribe)
			}
		})
	}
}

// Permission can end while the scores are read. No model is looked for after that.
func TestPilotNativeSpeechFindAsksBetweenSteps(t *testing.T) {
	f := newSpeechFiles(t)
	f.score(t, f.model(t, "tiny"), true, 0)
	f.model(t, "base")
	for allowed := range 3 { // before the folder, before tiny and before base
		asked := 0
		w, label, err := findRecognizer(func() error {
			if asked++; asked > allowed {
				return errGrantSlept
			}
			return nil
		})
		if w != nil || label != "" || err != errGrantSlept || asked != allowed+1 {
			t.Errorf("%v %q %v, asked %d times", w, label, err, asked)
		}
	}
}

// The reader found at the start gets plain text on its input and nothing else, even if
// another program has taken its name since. Without one, there is no other way to speak.
func TestPilotNativeSpeechReadsWithTheLocalReader(t *testing.T) {
	f := newSpeechFiles(t)
	f.model(t, "tiny")
	g, _ := newTestGrant(t, t.Context())
	s, err := openNativeSpeech(g)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	reader := f.bin + "/espeak-ng"
	if err := os.Rename(reader, reader+".old"); err != nil {
		t.Fatal(err)
	}
	f.write(t, reader, "#!/bin/sh\ntouch "+f.bin+"/recorder\n")
	if _, err := os.Lstat(f.bin + "/text"); !os.IsNotExist(err) {
		t.Error("it ran before there was anything to read", err)
	}
	if err := s.speak(g, "--version <b>five</b>\n[[f'aIv]] dollars"); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(f.bin + "/args")
	text, _ := os.ReadFile(f.bin + "/text")
	if string(args) != "--stdin\n" || string(text) != "--version <b>five</b> f'aIv dollars" {
		t.Errorf("got %q and %q", args, text)
	}

	// From here on, PATH has only this folder.
	t.Setenv("PATH", f.bin)
	if err := os.Remove(reader); err != nil {
		t.Fatal(err)
	}
	quiet, err := openNativeSpeech(g)
	if err != nil {
		t.Fatal(err)
	}
	defer quiet.close()
	if quiet.speak != nil || quiet.label != "Unmeasured · tiny.en-q5_1 · Text replies only, no espeak-ng" {
		t.Errorf("%q, can speak %v", quiet.label, quiet.speak != nil)
	}
}

// Without permission there is no reason to wait for the end of a hold.
func TestPilotNativeSpeechRefusesDuringAHold(t *testing.T) {
	for _, tc := range revoked {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g, clock := newTestGrant(t, t.Context())
				s := openInertSpeech(t, g, &inertReader{begun: func() { t.Error("started to read") }})
				ctx, hold := turn.New(tc.ctx(t, g, clock))
				hold.Set(true)
				got := make(chan error, 1)
				go func() { got <- s.speak(ctx, "hello") }()
				synctest.Wait()
				if len(got) != 1 {
					t.Error("waited for the hold")
				}
				hold.Set(false)
				if err := <-got; !errors.Is(err, speechWant(tc.want)) {
					t.Errorf("%v, want %v", err, tc.want)
				}
			})
		})
	}
}

// A refusal that leaves the turn alive ends the reading at once, not when the text or the
// session is over. Permission is asked for after a hold, and never inside it.
func TestPilotNativeSpeechRefusalStopsReadingAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, _ := newTestGrant(t, t.Context())
		r := &inertReader{finish: make(chan struct{})}
		s := openInertSpeech(t, g, r)
		refusal := errors.New("refused")
		var refused error
		asked := 0
		ctx, hold := turn.New(turn.WithCheck(g, func() error { asked++; return refused }))
		got := make(chan error, 1)
		go func() { got <- s.speak(ctx, "hello") }()
		synctest.Wait()
		for range 2 {
			before := asked
			hold.Set(true)
			synctest.Wait()
			if !r.silent || asked != before {
				t.Errorf("silent %v, asked %d times during a hold", r.silent, asked-before)
			}
			hold.Set(false)
			synctest.Wait()
			if r.silent || asked == before || len(got) != 0 {
				t.Fatalf("silent %v, asked %d times after a hold", r.silent, asked-before)
			}
		}
		hold.Set(true)
		synctest.Wait()
		refused = refusal
		began := time.Now()
		hold.Set(false)
		synctest.Wait()
		if len(got) != 1 {
			t.Error("still reading")
		}
		if err := <-got; err != refusal || ctx.Err() != nil || time.Since(began) != 0 {
			t.Errorf("%v after %v, turn %v", err, time.Since(began), ctx.Err())
		}
	})
}

// stubbornReader looks at the state three times, whatever it is told.
type stubbornReader struct {
	inertReader
	look func(i int, ctx context.Context, held bool)
}

func (r *stubbornReader) ReadPausable(ctx context.Context, _ string, state func() (bool, <-chan struct{})) error {
	for i := range 3 {
		held, _ := state()
		r.look(i, ctx, held)
	}
	return nil
}

// A refusal is final. A reader that has not stopped yet is told to stay silent, even if
// permission would be given again, and can't turn the refusal into a success.
func TestPilotNativeSpeechRefusalIsFinal(t *testing.T) {
	g, _ := newTestGrant(t, t.Context())
	refusal := errors.New("refused")
	var once error
	asked := 0
	ctx := turn.WithCheck(g, func() error { asked++; err := once; once = nil; return err })
	after := 0
	r := &stubbornReader{look: func(i int, reading context.Context, held bool) {
		if refused := i > 0; held != refused || (reading.Err() != nil) != refused {
			t.Errorf("look %d: held %v, %v", i, held, reading.Err())
		}
		switch i {
		case 0:
			once = refusal
		case 1:
			after = asked
		case 2:
			if asked != after {
				t.Error("asked again after a refusal")
			}
		}
	}}
	s, err := openSpeech(g,
		func(func() error) (nativeRecognizer, string, error) { return new(inertRecognizer), "Inert", nil },
		func() (nativeReader, error) { return r, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := s.speak(ctx, "hello"); err != refusal || ctx.Err() != nil {
		t.Errorf("%v, turn %v", err, ctx.Err())
	}
}

func TestPilotDriveSoundModel(t *testing.T) {
	f := newSpeechFiles(t)
	for _, name := range []string{"tiny", "base"} { // the better one counts once it is there
		f.model(t, name)
		w, label, err := findDriveRecognizer(func() error { return nil })
		if err != nil || label != "Unmeasured · "+name+".en-q5_1" {
			t.Fatal(label, err)
		}
		s := pilotSound{hears: w, label: label}
		if strings.Contains(s.Lines(), driveModels[0]) != (name == "tiny") {
			t.Error(s.Lines())
		}
		w.Close()
	}
}

// What newNativeListener binds asks for the default and opens exactly the consented
// input. The programs are stand-ins. They reach no device and make no sound.
func TestPilotNativeListenBindings(t *testing.T) {
	dir, denied := t.TempDir(), t.TempDir()
	script := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	dump := script("pw-dump", `echo '[{"type":"PipeWire:Interface:Node","info":{"props":{"node.name":"headset","node.description":"Desk headset","media.class":"Audio/Source"}}},
 {"type":"PipeWire:Interface:Node","info":{"props":{"node.name":"webcam","node.description":"Webcam","media.class":"Audio/Source"}}},
 {"type":"PipeWire:Interface:Metadata","props":{"metadata.name":"default"},"metadata":[{"subject":0,"key":"default.audio.source","value":{"name":"headset"}}]}]'`)
	record := script("pw-record", `echo "$*" >>'`+dir+`/starts'; exit 1`)
	if err := voicetest.Deny(denied); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+denied+":"+os.Getenv("PATH"))
	if err := voicetest.Check(denied, dump, record); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := func(in voice.Input) (states []nativeMicState, starts string, err error) {
		s := live.New(ctx, live.Options{Browser: &inertBrowser{}})
		defer s.Close()
		err = newNativeListener(in, silentTranscriber{}, s, func(m nativeMic) { states = append(states, m.State) }).Run(ctx)
		log, _ := os.ReadFile(dir + "/starts")
		return states, string(log), err
	}
	for _, in := range []voice.Input{{ID: "webcam", Name: "Webcam"}, {ID: "headset", Name: "Old name"}} {
		if states, starts, err := run(in); err != errNativeMicChanged || len(states) != 0 || starts != "" {
			t.Fatal(states, starts, err)
		}
	}
	states, starts, err := run(nativeHeadset)
	if err == nil || !strings.Contains(err.Error(), "Desk headset stopped (exit status 1)") {
		t.Fatal(err)
	}
	if len(states) < 2 || states[0] != nativeMicStarting || states[len(states)-1] != nativeMicOff {
		t.Fatal(states)
	}
	if strings.Count(starts, "\n") != 1 || !strings.Contains(starts, " --target headset ") {
		t.Fatalf("%q", starts)
	}
	if calls := voicetest.Denied(denied); len(calls) > 0 {
		t.Fatal("ran without a stand-in", calls)
	}
}

type silentTranscriber struct{}

func (silentTranscriber) Transcribe(context.Context, voice.Audio) (string, error) {
	return "", voice.ErrNoSpeech
}
