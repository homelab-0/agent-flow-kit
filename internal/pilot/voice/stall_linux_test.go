package voice

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Bodies for a stand-in pw-record. A real one delivers a block about every
// 128 ms, zeros included, for as long as its microphone is there.
const (
	steady  = "while :; do head -c 3200 /dev/zero; sleep .1; done\n"
	stuck   = "while :; do sleep .02; done\n"
	onEnter = "trap 'exit 1' INT\n"
	pause   = "head -c 9600 /dev/zero\n" // long enough to start recognition
)

// Before the recorder was watched, each of the stalled cases returned
// the part before the stall as a complete recording.
func TestRecordStall(t *testing.T) {
	type result struct {
		audio   Audio
		err     error
		text    string
		final   error
		calls   int
		running atomic.Bool
		took    time.Duration
	}
	cases := []struct {
		name, body string
		limit      time.Duration
		finish     time.Duration // after the first sample
		cancel     time.Duration
		early      bool
		want       string // the error, or empty for success
		least      int    // bytes, on success
		calls      int    // recognitions, on failure
	}{
		{name: "nobody ends it", body: onEnter + loud + stuck, want: errStalled.Error()},
		{name: "finish after the stall", body: onEnter + loud + stuck, finish: 2600 * time.Millisecond, want: errStalled.Error()},
		{name: "time limit after the stall", body: onEnter + loud + stuck, limit: 4 * time.Second, want: errStalled.Error()},
		{name: "a tail on finish", body: "trap 'printf tail; exit 1' INT\n" + loud + stuck, finish: 2600 * time.Millisecond, want: errStalled.Error()},
		{name: "one sample", body: onEnter + "printf aa\n" + stuck, want: errStalled.Error()},
		{name: "after a long recording", body: onEnter + "for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do head -c 3200 /dev/zero; sleep .1; done\n" + stuck, want: errStalled.Error()},
		{name: "samples return after the limit", body: onEnter + loud + "sleep 2.6\n" + steady, finish: 3500 * time.Millisecond, want: errStalled.Error()},
		{name: "while recognition runs", body: onEnter + loud + pause + stuck, early: true, want: errStalled.Error(), calls: 1},
		{name: "before recognition", body: onEnter + loud + stuck, early: true, want: errStalled.Error()},
		// It never answers Enter, so it is silent for 2 s before it is gone.
		{name: "finish ignored during the stall", body: "trap '' INT\n" + loud + stuck, finish: 1500 * time.Millisecond, want: errStalled.Error()},

		{name: "canceled during the gap", body: onEnter + loud + stuck, cancel: time.Second, early: true, want: context.Canceled.Error()},
		{name: "canceled while recognition runs", body: onEnter + loud + pause + stuck, cancel: time.Second, early: true, want: context.Canceled.Error(), calls: 1},
		{name: "exits during the gap", body: loud + "sleep .5; exit 1\n", want: "stopped early (exit status 1)"},
		{name: "exits at once", body: "printf aa; exit 1\n", want: "stopped early (exit status 1)"},
		{name: "exits without a sample", body: "exit 1\n", want: "stopped early (exit status 1)"},

		{name: "silence with samples", body: onEnter + steady, finish: 3500 * time.Millisecond, least: 32000},
		{name: "silence with samples to the limit", body: onEnter + steady, limit: 3500 * time.Millisecond, least: 32000},
		{name: "a late first sample", body: onEnter + "sleep 2.6\n" + steady, finish: 500 * time.Millisecond, least: 3200},
		{name: "a gap below the limit", body: onEnter + loud + "sleep 1\n" + steady, finish: 1500 * time.Millisecond, least: 35200},
		// Together longer than the limit, but no single one is.
		{name: "many gaps below the limit", body: onEnter + "while :; do head -c 3200 /dev/zero; sleep 1; done\n", finish: 3500 * time.Millisecond, least: 9600},
		// Too close to the end to tell. The guide says so.
		{name: "finish soon after the last sample", body: onEnter + loud + stuck, finish: 500 * time.Millisecond, least: 32000},
	}
	got := make([]result, len(cases))
	recorders := make([]Recorder, len(cases))
	dirs := make([]string, len(cases))
	for i, tc := range cases {
		if tc.limit == 0 {
			tc.limit = 10 * time.Second
		}
		dirs[i] = t.TempDir()
		recorders[i] = stubRecorder(t, script(t, dirs[i], "pw-record", "echo $$ > "+dirs[i]+"/pids\n"+tc.body), tc.limit)
	}
	var wg sync.WaitGroup
	for i, tc := range cases {
		wg.Go(func() {
			r := &got[i]
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			finish := make(chan struct{})
			var e *Early
			if tc.early {
				e = NewEarly(ctx, fake(func(ctx context.Context, _ Audio) (string, error) {
					r.calls++
					r.running.Store(true)
					<-ctx.Done()
					time.Sleep(50 * time.Millisecond)
					r.running.Store(false)
					return "stale", nil
				}))
			}
			var first time.Time
			r.audio, r.err = recorders[i].RecordWithEarly(ctx, finish, func() {
				first = time.Now()
				if tc.finish > 0 {
					time.AfterFunc(tc.finish, func() { close(finish) })
				}
				if tc.cancel > 0 {
					time.AfterFunc(tc.cancel, cancel)
				}
			}, e)
			if !first.IsZero() {
				r.took = time.Since(first)
			}
			if tc.early {
				if r.running.Load() {
					t.Error(tc.name, "left recognition running")
				}
				bounded, stop := context.WithTimeout(context.Background(), time.Second)
				defer stop()
				r.text, r.final = e.Finish(bounded, r.audio)
			}
		})
	}
	wg.Wait()
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &got[i]
			gone(t, dirs[i]+"/pids")
			if tc.want == "" {
				if r.err != nil || len(r.audio.pcm) < tc.least {
					t.Error(r.err, len(r.audio.pcm))
				}
				return
			}
			if r.err == nil || !strings.Contains(r.err.Error(), tc.want) || r.audio.pcm != nil {
				t.Error("want", tc.want, "got", r.err, len(r.audio.pcm))
			}
			if r.took > 7*time.Second {
				t.Error("slow to notice", r.took)
			}
			if tc.early && (r.text != "" || !errors.Is(r.final, context.Canceled) || r.calls != tc.calls) {
				t.Error("recognition went on", r.text, r.final, r.calls)
			}
		})
	}
}

// Enter and Ctrl+C can come just as the recorder is given up. Either may win,
// but a failure never carries audio or leaves anything running.
func TestRecordStallRaces(t *testing.T) {
	const each = 9
	var wg sync.WaitGroup
	for i := range 2 * each {
		cancels, after := i >= each, stallLimit+time.Duration(i%each-each/2)*10*time.Millisecond
		dir := t.TempDir()
		r := stubRecorder(t, script(t, dir, "pw-record", "echo $$ > "+dir+"/pids\n"+onEnter+loud+pause+stuck), 10*time.Second)
		wg.Go(func() {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			finish := make(chan struct{})
			var running atomic.Bool
			e := NewEarly(ctx, fake(func(ctx context.Context, _ Audio) (string, error) {
				running.Store(true)
				defer running.Store(false)
				<-ctx.Done()
				return "stale", nil
			}))
			defer e.Cancel()
			a, err := r.RecordWithEarly(ctx, finish, func() {
				time.AfterFunc(after, func() {
					if cancels {
						cancel()
					} else {
						close(finish)
					}
				})
			}, e)
			switch {
			case err == nil && !cancels:
				if len(a.pcm) != 41600 {
					t.Error("finish", after, "lost samples", len(a.pcm))
				}
			case err == errStalled || cancels && err == context.Canceled:
				if a.pcm != nil || running.Load() {
					t.Error(err, after, "kept", len(a.pcm), running.Load())
				}
			default:
				t.Error("canceled", cancels, after, err)
			}
		})
		defer gone(t, dir+"/pids")
	}
	wg.Wait()
}

// Nothing of a stalled recording may reach the next one.
func TestRecordAfterStall(t *testing.T) {
	dir := t.TempDir()
	r := stubRecorder(t, script(t, dir, "pw-record", onEnter+"if [ -e "+dir+"/again ]; then head -c 6400 /dev/zero | tr '\\0' b; else touch "+dir+"/again; "+loud+"fi\n"+stuck), 10*time.Second)
	var heard []Audio
	words := fake(func(_ context.Context, a Audio) (string, error) {
		heard = append(heard, a)
		return "words", nil
	})
	e := NewEarly(t.Context(), words)
	if a, err := r.RecordWithEarly(t.Context(), nil, func() {}, e); err != errStalled || a.pcm != nil {
		t.Fatal(err, len(a.pcm))
	}
	e = NewEarly(t.Context(), words)
	defer e.Cancel()
	finish := make(chan struct{})
	a, err := r.RecordWithEarly(t.Context(), finish, func() { time.AfterFunc(300*time.Millisecond, func() { close(finish) }) }, e)
	if err != nil || !bytes.Equal(a.pcm, bytes.Repeat([]byte("b"), 6400)) {
		t.Fatal(err, len(a.pcm))
	}
	if text, err := e.Finish(t.Context(), a); text != "words" || err != nil || len(heard) != 1 || !bytes.Equal(heard[0].pcm, a.pcm) {
		t.Fatal(text, err, len(heard))
	}
}

// Every chunk restarts the watch, so doing that must not add garbage.
func TestCaptureChunksDoNotAllocate(t *testing.T) {
	watch := time.AfterFunc(time.Hour, func() {})
	defer watch.Stop()
	c := &capture{max: 1 << 20, more: func() { watch.Reset(time.Hour) }}
	c.buf.Grow(1 << 20)
	chunk := make([]byte, 64)
	if n := testing.AllocsPerRun(1000, func() { c.Write(chunk) }); n != 0 {
		t.Error("allocations per chunk", n)
	}
}
