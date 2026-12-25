package voice

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// Listening stays with its microphone until the caller mutes it, and leaves
// nothing running.
func TestInputListen(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "secret")
	t.Setenv("PIPEWIRE_NODE", "laptop")
	t.Setenv("PIPEWIRE_REMOTE", "stand-in")
	dir := listening(t, withDefault("laptop"), "")
	script(t, dir, "pw-record", "echo \"$*\" >> "+dir+"/starts; env > "+dir+"/env\nsleep 60 & echo $$ $! > "+dir+"/pids\nhead -c 128000 /dev/zero; wait")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	levels := 0
	var muted time.Time
	err := Input{"headset", "Headset"}.Listen(ctx, wordless, func(e Event) {
		if e != (Event{}) {
			t.Errorf("silence gave %+v", e)
		}
		switch levels++; levels {
		case 1:
			writeGraph(t, dir, withDefault("speakers")) // of no concern by now
		case 20:
			muted = time.Now()
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || levels != 20 || time.Since(muted) > 900*time.Millisecond {
		t.Fatal(err, levels, time.Since(muted))
	}
	gone(t, dir+"/pids")
	if got := starts(dir); got != opened("headset") {
		t.Errorf("recorders %q", got)
	}
	if lookups, _ := os.ReadFile(dir + "/lookups"); string(lookups) != "x\n" {
		t.Errorf("lookups %q", lookups)
	}
	env, _ := os.ReadFile(dir + "/env")
	if strings.Contains(string(env), "secret") || strings.Contains(string(env), "PIPEWIRE_NODE") || !strings.Contains(string(env), "PIPEWIRE_REMOTE=stand-in\n") {
		t.Error("wrong environment")
	}
}

// A 200 Hz square wave between silences, as floats of four equal bytes: 0.747
// and, beyond full scale, -1.498.
const square = `head -c 64000 /dev/zero
high=$(printf %160s | tr ' ' '?'); low=$(printf %160s | tr ' ' '\277')
for i in $(seq 60); do printf %s%s "$high" "$low"; done
head -c 64000 /dev/zero; exec sleep 60`

// The transcriber gets each sample once, converted.
func TestInputListenHearsSpeech(t *testing.T) {
	listening(t, withDefault("headset"), square)
	ctx, mute := context.WithCancel(t.Context())
	defer mute()
	var clip Audio
	var events []Event
	err := Input{ID: "headset"}.Listen(ctx, fake(func(_ context.Context, a Audio) (string, error) {
		clip = a
		return "words", nil
	}), func(e Event) {
		if e != (Event{Level: e.Level}) {
			events = append(events, e)
		}
		if e.Final != "" {
			mute()
		}
	})
	if err != context.Canceled || len(events) < 2 || events[0] != (Event{Onset: true}) || events[len(events)-1] != (Event{Final: "words"}) {
		t.Fatal(events, err)
	}
	count := map[int16]int{}
	for pcm := range slices.Chunk(clip.pcm, 2) {
		count[int16(binary.LittleEndian.Uint16(pcm))]++
	}
	if len(count) != 3 || count[24479] != 2400 || count[-32767] != 2400 || count[0] == 0 {
		t.Error("other samples than those delivered:", count)
	}
}

// Every failure is reported, starts at most one recorder, shows nothing that
// the programs print and lets go of both.
func TestInputListenFails(t *testing.T) {
	// The garbage collector closes forgotten files, which would hide a leak.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	sound, list := "head -c 6400 /dev/zero; echo private >&2; ", withDefault("laptop")
	const missing = "the microphone you chose is not connected"
	for _, tc := range []struct {
		name, id, graph, record string
		opens                   bool
		want                    string
	}{
		{"no ID", "", list, "", false, missing},
		{"a speaker", "speakers", list, "", false, missing},
		{"a monitor", "speakers.monitor", list, "", false, missing},
		{"a name for people", "Headset", list, "", false, missing},
		{"automatic", "auto", "[" + node("Audio/Source", `"node.name":"auto"`) + "]", "", false, missing},
		{"a serial", "42", "[" + node("Audio/Source", `"node.name":"42"`) + "]", "", false, missing},
		{"an unreadable list", "headset", "private", "", false, "could not read PipeWire's device list"},

		{"exits without a sample", "headset", list, "exit 0", true, "the microphone you chose stopped (exit status 0)"},
		{"exits", "headset", list, sound + "exit 1", true, "the microphone you chose stopped (exit status 1)"},
		{"stalls", "headset", list, sound + "exec sleep 60", true, errStalled.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := listening(t, tc.graph, tc.record)
			err := Input{ID: tc.id}.Listen(t.Context(), wordless, func(Event) {})
			if err == nil || !strings.HasPrefix(err.Error(), tc.want) || strings.Contains(err.Error(), "private") {
				t.Errorf("want %q, got %v", tc.want, err)
			}
			want := ""
			if tc.opens {
				want = opened(tc.id)
			}
			if got := starts(dir); got != want {
				t.Errorf("recorders %q, want %q", got, want)
			}
			if held := stillOpen(t, dir+"/pw-dump", dir+"/pw-record"); len(held) > 0 {
				t.Error("still open", held)
			}
		})
	}

	in := Input{ID: "headset"}
	dir := listening(t, list, "")
	put(t, dir+"/pw-record", "#!"+dir+"/nothing\n") // found, but cannot start
	if err := in.Listen(t.Context(), wordless, nil); err == nil || !strings.Contains(err.Error(), "stopped (could not run it)") {
		t.Error(err)
	}
	script(t, dir, "pw-dump", "cat "+dir+"/graph; echo private >&2; exit 1")
	if err := in.Listen(t.Context(), wordless, nil); err != errNoList {
		t.Error(err)
	}
	t.Setenv("PATH", t.TempDir())
	if err := in.Listen(t.Context(), wordless, nil); err == nil || !strings.HasPrefix(err.Error(), "pw-record not found") {
		t.Error(err)
	}
}

// The recorder that was found is the one that runs, whatever has its name
// after the lookup.
func TestInputListenPinned(t *testing.T) {
	dir := listening(t, withDefault("headset"), "exit 3")
	script(t, dir, "other", "echo >> "+dir+"/replaced")
	script(t, dir, "pw-dump", "mv "+dir+"/other "+dir+"/pw-record; cat "+dir+"/graph")
	err := Input{ID: "headset"}.Listen(t.Context(), wordless, func(Event) {})
	if err == nil || !strings.Contains(err.Error(), "stopped (exit status 3)") || starts(dir) != opened("headset") {
		t.Error(err, starts(dir))
	}
	if exists(dir+"/other") || exists(dir+"/replaced") {
		t.Error("not replaced, or ran the replacement")
	}
}

// Muting during the lookup ends it and opens nothing.
func TestInputListenCanceledLookup(t *testing.T) {
	dir := listening(t, withDefault("headset"), "exec sleep 60")
	script(t, dir, "pw-dump", "sleep 60 & echo $$ $! > "+dir+"/pids; wait")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	time.AfterFunc(300*time.Millisecond, cancel)
	began := time.Now()
	if err := (Input{ID: "headset"}).Listen(ctx, wordless, nil); err != context.Canceled || time.Since(began) > 3*time.Second {
		t.Error(err, time.Since(began))
	}
	gone(t, dir+"/pids")
	if got := starts(dir); got != "" {
		t.Errorf("recorders %q", got)
	}
}

// The permission can end while Listen looks for the microphone, or between that
// and the start of the recorder. Then none may start, whether the check also
// ends the context, as that of a session does, or only refuses.
func TestInputListenChecksPermission(t *testing.T) {
	refusal := errors.New("no longer allowed")
	for _, tc := range []struct {
		name    string
		refuse  int32 // from this check on, or never if 0
		cancels bool
		want    error
	}{
		{"allowed", 0, false, context.Canceled}, // muted once sound arrived
		{"ended during the lookup", 1, true, context.Canceled},
		{"refused after the lookup", 1, false, refusal},
		{"ended before the recorder starts", 2, true, context.Canceled},
		{"refused before the recorder starts", 2, false, refusal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := listening(t, withDefault("laptop"), "head -c 64000 /dev/zero; exec sleep 60")
			ctx, end := context.WithCancel(t.Context())
			defer end()
			var checks atomic.Int32
			allowed := turn.WithCheck(ctx, func() error {
				n := checks.Add(1)
				if !exists(dir + "/lookups") {
					t.Error("asked before the lookup")
				}
				if tc.refuse == 0 || n < tc.refuse {
					return nil
				}
				if tc.cancels {
					end()
				}
				return refusal
			})
			began := time.Now()
			err := Input{ID: "headset"}.Listen(allowed, wordless, func(Event) { end() })
			if err != tc.want {
				t.Errorf("want %v, got %v", tc.want, err)
			}
			if took := time.Since(began); took >= firstLimit {
				t.Error("waited for a recorder that never started:", took)
			}
			want := ""
			if tc.refuse == 0 {
				want = opened("headset")
			}
			if got := starts(dir); got != want {
				t.Errorf("recorders %q, want %q", got, want)
			}
			if want := max(tc.refuse, 1); checks.Load() < want {
				t.Errorf("asked %d times, not %d", checks.Load(), want)
			}
		})
	}

	// Listening that fails by itself also stops the recorder, perhaps before it
	// has started. That is no refusal, so the error stays. A real one counts more.
	dir := listening(t, withDefault("headset"), "exec sleep 60")
	var wg sync.WaitGroup
	for _, second := range []error{nil, refusal} {
		wg.Go(func() {
			failed := make(chan struct{})
			var checks atomic.Int32
			allowed := turn.WithCheck(t.Context(), func() error {
				if checks.Add(1) < 2 {
					return nil
				}
				<-failed // there is no sample until then
				return second
			})
			err := Input{ID: "headset"}.Listen(allowed, warmStub{wordless, wordless, func() { close(failed) }}, nil)
			if want := cmp.Or(second, errNoFirst); err != want {
				t.Errorf("want %v, got %v", want, err)
			}
		})
	}
	wg.Wait()
	if got := starts(dir); got != "" {
		t.Errorf("recorders %q", got)
	}
}

// A process outside the recorder's group keeps its output open, so waiting
// for the recorder takes about a second after listening is over.
func TestInputListenCallerEndsAsRecorderExits(t *testing.T) {
	const stalls = "setsid sleep 5 & head -c 6400 /dev/zero; exec sleep 60"
	for _, tc := range []struct {
		name, record string
		ends         bool
		want         string
	}{
		{"stall", stalls, false, errStalled.Error()},
		{"stall, then the caller ends", stalls, true, context.Canceled.Error()},
		{"exit", "head -c 6400 /dev/zero; exit 3", false, "stopped (exit status 3)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := listening(t, withDefault("laptop"), tc.record)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var over time.Time
			err := Input{ID: "headset"}.Listen(ctx, warmStub{wordless, wordless, func() {
				if over = time.Now(); tc.ends {
					time.AfterFunc(300*time.Millisecond, cancel)
				}
			}}, func(Event) {})
			waited := time.Since(over)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %s", err, tc.want)
			}
			if tc.record == stalls && waited < 500*time.Millisecond {
				t.Error("the recorder did not take long to exit:", waited)
			}
			if got := starts(dir); got != opened("headset") {
				t.Errorf("recorders %q", got)
			}
		})
	}
}

func TestFloats(t *testing.T) {
	var raw, want []byte
	for _, tc := range []struct {
		in  float64
		out int16
	}{
		{0, 0}, {math.Copysign(0, -1), 0}, {0.5, 16384}, {-0.5, -16384}, {1. / 32767, 1}, {0.4 / 32767, 0}, {-0.6 / 32767, -1}, {math.SmallestNonzeroFloat32, 0},
		{32766. / 32767, 32766}, {1, 32767}, {-1, -32767}, {1.0001, 32767}, {-1.0001, -32767}, {7, 32767}, {-math.MaxFloat32, -32767},
		{math.Inf(1), 32767}, {math.Inf(-1), -32767}, {math.NaN(), 0},
	} {
		raw = binary.NativeEndian.AppendUint32(raw, math.Float32bits(float32(tc.in)))
		want = binary.LittleEndian.AppendUint16(want, uint16(tc.out))
	}
	// Short reads and a cut-off sample, as from a pipe that closes.
	for cut := range 4 {
		for name, short := range map[string]func(io.Reader) io.Reader{"whole": func(r io.Reader) io.Reader { return r }, "bytes": iotest.OneByteReader, "halves": iotest.HalfReader, "end with data": iotest.DataErrReader} {
			got, err := io.ReadAll(floats{short(bytes.NewReader(append(slices.Clone(raw), []byte{1, 2, 3}[:cut]...)))})
			if err != nil || !bytes.Equal(got, want) {
				t.Error(name, cut, got, want, err)
			}
		}
	}
	// An error keeps the whole samples before it, and is not the end.
	broken := errors.New("broken")
	for _, whole := range []int{8, 11} {
		b := make([]byte, 8)
		if n, err := io.ReadFull(floats{io.MultiReader(bytes.NewReader(raw[8:8+whole]), iotest.ErrReader(broken))}, b); n != 4 || err != broken || !bytes.Equal(b[:4], want[4:8]) {
			t.Error(whole, n, b, err)
		}
	}
}
