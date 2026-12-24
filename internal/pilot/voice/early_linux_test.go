package voice

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The fake recorder will only flush its tail when interrupted. Only the
// speculative transcriber can close finish, after the fake CLI returns.
func TestRecordWithEarly(t *testing.T) {
	for _, tc := range []struct {
		name, tail   string
		extra, calls int
	}{
		{"silent flush", `\000\000`, 2, 1},
		{"quiet flush", `\001\000`, 2, 2},
		{"incomplete sample", `\000`, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			body := `trap 'printf "` + tc.tail + `"; exit' INT
sleep 60 & echo $$ $! > ` + dir + "/pids\n" + loud + "head -c 9600 /dev/zero\nwait\n"
			r := stubRecorder(t, script(t, dir, "pw-record", body), MaxDuration)
			w, err := NewWhisper(script(t, dir, "whisper-cli", `printf '  early\033\n  text '`), model(t, dir), "en")
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			finish := make(chan struct{})
			calls, started := 0, 0
			e := NewEarly(ctx, fake(func(ctx context.Context, a Audio) (string, error) {
				calls++
				if calls == 1 {
					if len(a.pcm) != 41600 || started != 1 {
						t.Errorf("snapshot %d bytes, started %d times", len(a.pcm), started)
					}
					s, err := w.Transcribe(ctx, a)
					close(finish)
					return s, err
				}
				if len(a.pcm) != 41600+tc.extra {
					t.Errorf("fallback got %d bytes", len(a.pcm))
				}
				return "final", nil
			}))
			defer e.Cancel()
			a, err := r.RecordWithEarly(ctx, finish, func() { started++ }, e)
			if err != nil || len(a.pcm) != 41600+tc.extra {
				t.Fatal(len(a.pcm), err)
			}
			gone(t, dir+"/pids")
			want := "early text"
			if tc.calls == 2 {
				want = "final"
			}
			if got, err := e.Finish(ctx, a); got != want || err != nil || calls != tc.calls {
				t.Fatal(got, err, calls)
			}
		})
	}
}

func pausedPCM() []byte {
	return append(tone(200*time.Millisecond).pcm, make([]byte, 9600)...)
}

func TestEarlyFragmentedResume(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	initial := pausedPCM()
	want := slices.Concat(initial, []byte{0, 1}, pausedPCM())
	started, exited := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	e := NewEarly(ctx, fake(func(ctx context.Context, a Audio) (string, error) {
		if calls.Add(1) == 1 {
			close(started)
			defer close(exited)
			<-ctx.Done()
			if !bytes.Equal(a.pcm, initial) {
				t.Error("snapshot changed")
			}
			return "stale", nil
		}
		select {
		case <-exited:
		default:
			t.Error("overlapping transcriptions")
		}
		if !bytes.Equal(a.pcm, want) {
			t.Error("lost final samples")
		}
		return "all words", nil
	}))
	defer e.Cancel()
	p := &pauseDetector{capture: &capture{max: maxPCM}, early: e}
	for _, b := range initial {
		if n, err := p.Write([]byte{b}); n != 1 || err != nil {
			t.Fatal(n, err)
		}
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("no speculation")
	}
	if &p.job.snapshot.pcm[0] == &p.buf.Bytes()[0] {
		t.Fatal("shared recorder buffer")
	}
	p.Write([]byte{0})
	p.Write([]byte{1})
	p.Write(pausedPCM())
	select {
	case <-exited:
	case <-ctx.Done():
		t.Fatal("resumed input did not cancel recognition")
	}
	if calls.Load() != 1 {
		t.Fatal("second attempt before Finish")
	}
	if got, err := e.Finish(ctx, Audio{pcm: p.buf.Bytes()}); err != nil || got != "all words" || calls.Load() != 2 {
		t.Fatal(got, err, calls.Load())
	}
}

func TestEarlyFallback(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		err       error
		audio     []byte
	}{
		{"error", "partial", errors.New("failed"), pausedPCM()},
		{"invalid", "bad\xff", nil, pausedPCM()},
		{"annotation", "(noise)", nil, pausedPCM()},
		{"different prefix", "stale", nil, tone(time.Second).pcm},
		{"shorter", "stale", nil, tone(time.Millisecond).pcm},
		{"last sample", "stale", nil, append(pausedPCM(), 1, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			e := NewEarly(t.Context(), fake(func(_ context.Context, a Audio) (string, error) {
				calls++
				if calls == 1 {
					return tc.raw, tc.err
				}
				if !bytes.Equal(a.pcm, tc.audio) {
					t.Error("wrong fallback input")
				}
				return "  fresh\ntext", nil
			}))
			defer e.Cancel()
			<-e.start(pausedPCM()).done
			if got, err := e.Finish(t.Context(), Audio{pcm: tc.audio}); err != nil || got != "fresh text" || calls != 2 {
				t.Fatal(got, err, calls)
			}
		})
	}
}

func TestEarlyNoPause(t *testing.T) {
	short := pausedPCM()
	for _, pcm := range [][]byte{
		nil, make([]byte, maxPCM), tone(MaxDuration).pcm,
		append(tone(time.Millisecond).pcm, make([]byte, bytesPerSec)...),
		short[:len(short)-2],
	} {
		calls := 0
		e := NewEarly(t.Context(), fake(func(context.Context, Audio) (string, error) {
			calls++
			return "normal", nil
		}))
		p := &pauseDetector{capture: &capture{max: maxPCM}, early: e}
		p.Write(pcm)
		if p.job != nil {
			e.Cancel()
			t.Fatal("unexpected speculation")
		}
		a := Audio{pcm: p.buf.Bytes()}
		got, err := e.Finish(t.Context(), a)
		e.Cancel()
		if a.silent() {
			if got != "" || !errors.Is(err, ErrNoSpeech) || calls != 0 {
				t.Fatal(got, err, calls)
			}
		} else if got != "normal" || err != nil || calls != 1 {
			t.Fatal(got, err, calls)
		}
	}
}

func TestEarlyLimit(t *testing.T) {
	// Force a size cutoff after a pause, with no user finish. Even though
	// the captured tail is zero, we don't know what was dropped.
	dir := t.TempDir()
	r := stubRecorder(t, script(t, dir, "pw-record", loud+"exec cat /dev/zero"), MaxDuration)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	failure := errors.New("final pass failed")
	e := NewEarly(ctx, fake(func(_ context.Context, a Audio) (string, error) {
		if a.Duration() == MaxDuration {
			return "partial", failure
		}
		return "early", nil
	}))
	defer e.Cancel()
	a, err := r.RecordWithEarly(ctx, nil, func() {}, e)
	if err != nil || a.Duration() != MaxDuration || e.job == nil || len(e.job.snapshot.pcm) >= maxPCM {
		t.Fatal("missing pause or wrong recording limit", a.Duration(), err)
	}
	if got, err := e.Finish(ctx, a); got != "" || err != failure {
		t.Fatal(got, err)
	}
}

func TestEarlyDisabled(t *testing.T) {
	for _, e := range []*Early{nil, {}, NewEarly(t.Context(), nil)} {
		e.Cancel()
		if got, err := e.Finish(t.Context(), tone(time.Second)); got != "" || err == nil {
			t.Fatal(got, err)
		}
	}
	// A pause in data delivered after Enter should not launch a helper.
	e := NewEarly(t.Context(), fake(func(context.Context, Audio) (string, error) {
		t.Error("started during flush")
		return "", nil
	}))
	defer e.Cancel()
	finish := make(chan struct{})
	close(finish)
	p := &pauseDetector{capture: &capture{max: maxPCM}, early: e, finish: finish}
	p.Write(pausedPCM())
	if p.job != nil {
		t.Fatal("unexpected speculation")
	}
}

func TestEarlyCancel(t *testing.T) {
	for _, mode := range []string{"record", "finish", "turn", "fallback"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			record, abort := context.WithCancel(ctx)
			defer abort()
			finish, stop := context.WithCancel(ctx)
			defer stop()
			started, exited := make(chan struct{}), make(chan struct{})
			e := NewEarly(ctx, fake(func(ctx context.Context, _ Audio) (string, error) {
				close(started)
				defer close(exited)
				if mode == "record" {
					abort()
				}
				<-ctx.Done()
				return "late", nil
			}))
			defer e.Cancel()
			if mode == "record" {
				dir := t.TempDir()
				r := stubRecorder(t, script(t, dir, "pw-record", loud+"head -c 9600 /dev/zero; exec sleep 60"), MaxDuration)
				a, err := r.RecordWithEarly(record, nil, func() {}, e)
				if !errors.Is(err, context.Canceled) || len(a.pcm) != 0 {
					t.Fatal(err, len(a.pcm))
				}
			} else {
				a := Audio{pcm: pausedPCM()}
				if mode != "fallback" {
					e.start(a.pcm)
				}
				var wg sync.WaitGroup
				wg.Go(func() {
					select {
					case <-started:
					case <-ctx.Done():
						return
					}
					if mode == "finish" {
						stop()
					} else {
						e.Cancel()
					}
				})
				got, err := e.Finish(finish, a)
				wg.Wait()
				if got != "" || !errors.Is(err, context.Canceled) {
					t.Fatal(got, err)
				}
			}
			select {
			case <-exited:
			default:
				t.Fatal("recognition still running")
			}
		})
	}
}
