package voice

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// Only a failing test waits this long.
const cleanupPatience = 10 * time.Second

// ends reports whether the recorder whose process is in pidFile ends while the
// caller waits. The caller is what Listen waits for, so a recorder that Listen
// ends only afterwards never does.
func ends(pidFile string) bool {
	text, _ := os.ReadFile(pidFile)
	pid, err := strconv.Atoi(strings.TrimSpace(string(text)))
	if err != nil {
		return false
	}
	for late := time.Now().Add(cleanupPatience); alive(pid); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(late) {
			return false
		}
	}
	return true
}

// Once listening has failed, the microphone closes before anything waits for
// the transcriber. Listen still returns only after all of it has ended, and
// the caller can end meanwhile.
func TestInputListenClosesMicrophoneFirst(t *testing.T) {
	broken := errors.New("broken")
	const speech = "echo $$ > DIR/pid\n" + square
	for _, tc := range []struct {
		name    string
		slow    bool // the transcription is still running when listening fails
		cancels bool // the caller ends during the cleanup
		want    error
	}{
		{"the transcriber fails", false, false, broken},
		{"the transcriber fails, then the caller ends", false, true, context.Canceled},
		{"the source stalls", true, false, errStalled},
		{"the source stalls, then the caller ends", true, true, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := listening(t, withDefault("headset"), "")
			script(t, dir, "pw-record", strings.ReplaceAll(speech, "DIR", dir))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// Listen has to wait for both, so these need no lock.
			transcribed, stopped := 0, 0
			tr := fake(func(ctx context.Context, _ Audio) (string, error) {
				defer func() { transcribed++ }()
				if !tc.slow {
					return "", broken
				}
				<-ctx.Done()
				if !ends(dir + "/pid") {
					t.Error("the microphone stays open during a transcription")
				}
				return "", ctx.Err()
			})
			err := Input{ID: "headset"}.Listen(ctx, warmStub{tr, tr, func() {
				if transcribed == 0 {
					t.Error("stopped the helper before the transcription ended")
				}
				if !ends(dir + "/pid") {
					t.Error("the microphone stays open while a helper stops")
				}
				if tc.cancels {
					cancel()
				}
				stopped++
			}}, func(Event) {})
			if err != tc.want || transcribed == 0 || stopped != 1 {
				t.Errorf("want %v, got %v after %d transcriptions and %d stops", tc.want, err, transcribed, stopped)
			}
		})
	}
}

// leftovers returns the goroutines that still run code of Listen or of the
// recorder it started. One that has done its work can take a moment to go, but
// one that is blocked stays.
func leftovers() string {
	var left []string
	for late := time.Now().Add(cleanupPatience); ; time.Sleep(5 * time.Millisecond) {
		all := make([]byte, 1<<20)
		all = all[:runtime.Stack(all, true)]
		left = nil
		for _, g := range strings.Split(string(all), "\n\n") {
			for _, code := range []string{"voice.Input.Listen", "voice.run", "voice.floats", "voice.(*listener)", "internal/procgroup.", "os/exec.(*Cmd)"} {
				if strings.Contains(g, code) {
					left = append(left, g)
					break
				}
			}
		}
		if len(left) == 0 || time.Now().After(late) {
			return strings.Join(left, "\n\n")
		}
	}
}

// failingCallback is a name to look for in the stack of its panic.
func failingCallback(with any) { panic(with) }

// A callback can panic below a caller that recovers. That caller sees the
// panic itself, from where it happened, and by then the microphone is closed.
// Nothing stays blocked, although the recorder never stops writing.
func TestInputListenCallbackPanics(t *testing.T) {
	// The garbage collector closes forgotten files, which would hide a leak.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	for _, tc := range []struct {
		name  string
		panic bool
	}{{"panic", true}, {"exit of the goroutine", false}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := listening(t, withDefault("headset"), "")
			script(t, dir, "pw-record", "echo $$ > "+dir+"/pid\nexec cat /dev/zero")
			cause := errors.New("cause")
			stopped, open := false, true
			var seen any
			var stack string
			done := make(chan struct{})
			go func() { // runtime.Goexit would end the test itself
				defer close(done)
				defer func() {
					seen, stack = recover(), string(debug.Stack())
					pid, _ := os.ReadFile(dir + "/pid")
					n, err := strconv.Atoi(strings.TrimSpace(string(pid)))
					open = err != nil || alive(n) // now, not soon
				}()
				err := Input{ID: "headset"}.Listen(t.Context(), warmStub{wordless, wordless, func() { stopped = true }}, func(Event) {
					if tc.panic {
						failingCallback(cause)
					}
					runtime.Goexit()
				})
				t.Error("returned", err)
			}()
			<-done
			if tc.panic && (seen != any(cause) || !strings.Contains(stack, "voice.failingCallback")) || !tc.panic && seen != nil {
				t.Errorf("recovered %v at\n%s", seen, stack)
			}
			if open || !stopped {
				t.Error("microphone open:", open, "helper stopped:", stopped)
			}
			if left := leftovers(); left != "" {
				t.Errorf("still there:\n%s", left)
			}
			if held := stillOpen(t, dir+"/pw-dump", dir+"/pw-record"); len(held) > 0 {
				t.Error("still open", held)
			}
		})
	}
}

// A recorder that exits without an error did run, even if a process outside its
// group still holds its output. It waits until that one has left the group,
// because the rest of the group is killed with it.
func TestInputListenOutputStaysOpen(t *testing.T) {
	dir := listening(t, withDefault("headset"), "")
	script(t, dir, "pw-record", strings.ReplaceAll(`setsid sh -c 'echo > DIR/held; exec sleep 5' &
until [ -e DIR/held ]; do sleep .01; done
head -c 6400 /dev/zero; exit 0`, "DIR", dir))
	err := Input{ID: "headset"}.Listen(t.Context(), wordless, func(Event) {})
	if err == nil || !strings.Contains(err.Error(), "stopped (exit status 0)") {
		t.Error(err)
	}
}

// Without a transcriber the microphone never opens. The permission is asked
// for only once, because a second time comes just before a recorder starts.
func TestInputListenNoTranscriber(t *testing.T) {
	refusal := errors.New("no longer allowed")
	for _, want := range []error{errNoTranscriber, refusal} {
		dir := listening(t, withDefault("headset"), "exec sleep 60")
		checks := 0
		allowed := turn.WithCheck(t.Context(), func() error {
			if checks++; want == refusal {
				return refusal
			}
			return nil
		})
		if err := (Input{ID: "headset"}).Listen(allowed, nil, nil); err != want {
			t.Errorf("want %v, got %v", want, err)
		}
		if checks != 1 || starts(dir) != "" {
			t.Errorf("asked %d times, recorders %q", checks, starts(dir))
		}
	}
}

// closing is a source that notes when it is closed.
type closing struct {
	io.Reader
	closed int
}

func (c *closing) Close() error { c.closed++; return nil }

// Only a live source is closed. A recorded one belongs to the caller of
// ListenPCM, whether it ends or fails.
func TestListenPCMKeepsSourceOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lost := errors.New("lost input")
		for _, want := range []error{nil, lost} {
			var end io.Reader = bytes.NewReader(nil)
			if want != nil {
				end = readFunc(func([]byte) (int, error) { return 0, want })
			}
			recorded := &closing{Reader: io.MultiReader(bytes.NewReader(hiss(listenPause)), end)}
			if err := ListenPCM(t.Context(), recorded, wordless, func(Event) {}); err != want || recorded.closed != 0 {
				t.Errorf("want %v, got %v, closed %d times", want, err, recorded.closed)
			}
		}
		source := &closing{Reader: readFunc(func([]byte) (int, error) { return 0, lost })}
		if err := live(t.Context(), source, wordless, func(Event) {}); err != lost || source.closed != 1 {
			t.Errorf("live: %v, closed %d times", err, source.closed)
		}
	})
}
