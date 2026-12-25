package voice

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice/voicetest"
)

const (
	readerPatience = 10 * time.Second       // only a failing test waits this long
	readerQuiet    = 100 * time.Millisecond // a running reader answers far sooner
	readerStopped  = 5                      // CLD_STOPPED in <asm-generic/siginfo.h>
)

// silentReader stands in for espeak-ng and makes no sound. It keeps the text it
// was given, then answers each line with its process and a count that only this
// process knows.
const silentReader = `cat > 'DIR/text'
exec 4< 'DIR/ask' 5> 'DIR/answer'
n=0
echo $$ $n >&5
while read -r line <&4; do
  case $line in
  end) exit 0 ;;
  fail) echo private >&2; exit 7 ;;
  esac
  n=$((n+1))
  echo $$ $n >&5
done
`

type readback struct {
	dir     string
	speaker *Speaker
	ask     *os.File
	answers *os.File
	lines   *bufio.Reader

	ctx    context.Context // carries hold, as in a session
	cancel context.CancelFunc
	hold   *turn.Hold
	pid    int
	done   chan struct{} // closed once err is set
	err    error
}

func newReadback(t *testing.T) *readback {
	t.Helper()
	r := &readback{dir: t.TempDir()}
	path := script(t, r.dir, "espeak-ng", strings.ReplaceAll(silentReader, "DIR", r.dir))
	t.Setenv("PATH", r.dir+":"+os.Getenv("PATH"))
	if err := voicetest.Check(deniedDir, path); err != nil {
		t.Fatal(err)
	}
	var err error
	if r.speaker, err = FindSpeaker(); err != nil || r.speaker.Path != path {
		t.Fatal(r.speaker, err)
	}
	t.Cleanup(r.speaker.Close)
	pipe := func(name string) *os.File {
		name = filepath.Join(r.dir, name)
		if err := unix.Mkfifo(name, 0o600); err != nil {
			t.Fatal(err)
		}
		// Holding both ends means that no open blocks. Reads have deadlines.
		f, err := os.OpenFile(name, os.O_RDWR|unix.O_NONBLOCK, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	r.ask, r.answers = pipe("ask"), pipe("answer")
	r.lines = bufio.NewReader(r.answers)
	ctx, cancel := context.WithCancel(t.Context())
	r.cancel = cancel
	r.ctx, r.hold = turn.New(ctx)
	return r
}

func (r *readback) state() (bool, <-chan struct{}) { return turn.State(r.ctx) }

// start reads in the background. The reader is gone before the test ends.
func (r *readback) start(t *testing.T, read func() error) {
	t.Helper()
	done := make(chan struct{})
	r.done = done
	go func() {
		defer close(done)
		r.err = read()
	}()
	t.Cleanup(func() { r.cancel(); r.wait(t) })
}

func (r *readback) wait(t *testing.T) {
	t.Helper()
	select {
	case <-r.done:
	case <-time.After(readerPatience):
		t.Fatal("reading did not return")
	}
}

func (r *readback) answer(within time.Duration) (string, error) {
	if err := r.answers.SetReadDeadline(time.Now().Add(within)); err != nil {
		return "", err
	}
	return r.lines.ReadString('\n')
}

// started waits for the first answer and learns the process from it.
func (r *readback) started(t *testing.T) {
	t.Helper()
	line, err := r.answer(readerPatience)
	n := -1
	if _, scanErr := fmt.Sscan(line, &r.pid, &n); err != nil || scanErr != nil || r.pid < 2 || n != 0 {
		t.Fatalf("reader did not start: %q, %v", line, err)
	}
}

func (r *readback) say(t *testing.T, line string) {
	t.Helper()
	if _, err := r.ask.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}

// wantAnswer checks that the process seen at the start is the one that answers.
func (r *readback) wantAnswer(t *testing.T, n int) {
	t.Helper()
	want := fmt.Sprintln(r.pid, n)
	if line, err := r.answer(readerPatience); line != want {
		t.Fatalf("got %q, %v, want %q", line, err, want)
	}
}

func (r *readback) silent(t *testing.T) {
	t.Helper()
	if line, err := r.answer(readerQuiet); line != "" || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("reader went on: %q, %v", line, err)
	}
}

// stopped waits until the kernel reports the reader stopped, without taking the
// report away from the code that reaps it. A question then stays unanswered.
func (r *readback) stopped(t *testing.T) {
	t.Helper()
	code := make(chan int32, 1)
	go func() {
		var info unix.Siginfo
		for unix.Waitid(unix.P_PID, r.pid, &info, unix.WSTOPPED|unix.WEXITED|unix.WNOWAIT, nil) == unix.EINTR {
		}
		code <- info.Code
	}()
	select {
	case got := <-code:
		if got != readerStopped {
			t.Fatal("reader ended instead of stopping")
		}
	case <-time.After(readerPatience):
		t.Fatal("reader never stopped")
	}
	r.say(t, "?")
	r.silent(t)
}

// notStarted looks for any child of this process, so it also finds a reader that
// has not run a single instruction yet. No other test leaves one behind.
func (r *readback) notStarted(t *testing.T) {
	t.Helper()
	if err := unix.Waitid(unix.P_ALL, 0, nil, unix.WEXITED|unix.WSTOPPED|unix.WNOHANG|unix.WNOWAIT, nil); err != unix.ECHILD {
		t.Error("a reader was started:", err)
	}
	if exists(r.dir + "/text") {
		t.Error("the text was handed over")
	}
}

// reaped looks for the reader without signalling it. ECHILD means that this
// process has no such child any more, not even a zombie.
func (r *readback) reaped(t *testing.T) {
	t.Helper()
	if err := unix.Waitid(unix.P_PID, r.pid, nil, unix.WEXITED|unix.WSTOPPED|unix.WNOHANG|unix.WNOWAIT, nil); err != unix.ECHILD {
		t.Error("reader is still there:", err)
	}
}

func TestReadPausableResumesTheSameReader(t *testing.T) {
	r := newReadback(t)
	r.start(t, func() error { return r.speaker.ReadPausable(r.ctx, "hello", r.state) })
	r.started(t)
	for n := 1; n <= 2; n++ {
		r.hold.Set(true)
		r.stopped(t)
		r.hold.Set(false)
		r.wantAnswer(t, n)
	}
	r.say(t, "end")
	r.wait(t)
	if r.err != nil {
		t.Error(r.err)
	}
	r.reaped(t)
}

// watch passes the hold on and tells the test what each look at it found. Before
// that, at runs with the number of the look, while the reading waits for the
// result. What at changes is therefore news to the reading.
func (r *readback) watch(at func(look int)) (func() (bool, <-chan struct{}), func(*testing.T, bool)) {
	looks := make(chan bool, 100)
	n := 0
	state := func() (bool, <-chan struct{}) {
		held, changed := r.state()
		n++
		at(n)
		looks <- held
		return held, changed
	}
	return state, func(t *testing.T, want bool) {
		t.Helper()
		select {
		case held := <-looks:
			if held != want {
				t.Fatalf("a look found held %v, want %v", held, want)
			}
		case <-time.After(readerPatience):
			t.Fatal("the hold was not looked at")
		}
	}
}

// The first hold keeps the reader from starting. One that comes back as the
// reader starts can only stop it, here after its first answer.
func TestReadPausableHeldFromTheStart(t *testing.T) {
	r := newReadback(t)
	answered := make(chan struct{})
	r.hold.Set(true)
	state, looked := r.watch(func(look int) {
		if look <= 3 {
			r.notStarted(t)
		}
		switch look {
		case 1: // the release is over before the reading hears of it
			r.hold.Set(false)
			r.hold.Set(true)
		case 3: // too late to keep the reader from starting
			r.hold.Set(true)
		case 4: // let it get that far
			select {
			case <-answered:
			case <-r.ctx.Done():
			}
		}
	})
	r.start(t, func() error { return r.speaker.ReadPausable(r.ctx, "hello", state) })
	looked(t, true)
	looked(t, true)
	r.silent(t)
	r.notStarted(t)

	r.hold.Set(false)
	looked(t, false)
	r.started(t)
	if got, err := os.ReadFile(r.dir + "/text"); err != nil || string(got) != "hello" {
		t.Errorf("text %q, %v", got, err)
	}
	close(answered)
	looked(t, true)
	r.stopped(t)
	r.hold.Set(false)
	r.wantAnswer(t, 1)
	r.say(t, "end")
	r.wait(t)
	if r.err != nil {
		t.Error(r.err)
	}
	r.reaped(t)
}

func TestCancelBeforeTheHoldEnds(t *testing.T) {
	r := newReadback(t)
	r.hold.Set(true)
	state, looked := r.watch(func(int) { r.notStarted(t) })
	r.start(t, func() error { return r.speaker.ReadPausable(r.ctx, "hello", state) })
	looked(t, true)
	r.cancel()
	r.wait(t)
	if r.err != context.Canceled {
		t.Error(r.err)
	}
	// Nothing is left that a late release could start.
	r.hold.Set(false)
	r.silent(t)
	r.notStarted(t)
}

func TestCancelAsTheHoldEnds(t *testing.T) {
	r := newReadback(t)
	r.hold.Set(true)
	state, looked := r.watch(func(look int) {
		r.notStarted(t)
		if look == 2 {
			r.cancel()
		}
	})
	r.start(t, func() error { return r.speaker.ReadPausable(r.ctx, "hello", state) })
	looked(t, true)
	r.hold.Set(false)
	looked(t, false)
	r.wait(t)
	if r.err != context.Canceled {
		t.Error(r.err)
	}
	r.silent(t)
	r.notStarted(t)
}

// The wait for the first release counts towards the limit of the whole reading.
func TestReadPausableLimitsTheFirstHold(t *testing.T) {
	r := newReadback(t)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ctx, hold := turn.New(ctx)
		hold.Set(true)
		began := time.Now()
		err := r.speaker.ReadPausable(ctx, "hello", func() (bool, <-chan struct{}) {
			if r.notStarted(t); t.Failed() {
				cancel() // the clock stands still while a reader runs
			}
			return turn.State(ctx)
		})
		if err == nil || err.Error() != "readback failed or timed out" || time.Since(began) != 8*time.Minute {
			t.Error(err, time.Since(began))
		}
	})
	r.notStarted(t)
}

func TestCancelEndsPausedReader(t *testing.T) {
	r := newReadback(t)
	r.start(t, func() error { return r.speaker.ReadPausable(r.ctx, "hello", r.state) })
	r.started(t)
	r.hold.Set(true)
	r.stopped(t)
	r.cancel()
	r.wait(t)
	if r.err != context.Canceled {
		t.Error(r.err)
	}
	r.reaped(t)
	// Nothing is left that a late release could wake.
	r.hold.Set(false)
	r.silent(t)
}

func TestCancelledReadingNeverStarts(t *testing.T) {
	for _, held := range []bool{false, true} {
		r := newReadback(t)
		r.hold.Set(held)
		r.cancel()
		// The first look at the hold comes before any reader.
		looked := false
		r.start(t, func() error {
			return r.speaker.ReadPausable(r.ctx, "hello", func() (bool, <-chan struct{}) {
				looked = true
				return r.state()
			})
		})
		r.wait(t)
		if r.err != context.Canceled || looked {
			t.Errorf("held %v: %v, looked %v", held, r.err, looked)
		}
		r.silent(t)
		if exists(r.dir + "/text") {
			t.Error("the text was handed over")
		}
	}
}

// Both ways to read start the same program in the same way.
func TestReadAndReadPausableAgree(t *testing.T) {
	const dirty = "say [[h@l'oU]] \x1b[31mnow\u202e\r\nnext\t--flag $HOME"
	const clean = "say h@l'oU 31mnow next --flag $HOME ."
	longest := dirty + strings.Repeat(" ", 4096-len(dirty)-1) + "."
	for _, tc := range []struct {
		name string
		read func(*readback, context.Context, string) error
	}{
		{"Read", func(r *readback, ctx context.Context, text string) error {
			// It has no pause, not even with a hold in its context.
			r.hold.Set(true)
			return r.speaker.Read(ctx, text)
		}},
		{"ReadPausable", func(r *readback, ctx context.Context, text string) error {
			return r.speaker.ReadPausable(ctx, text, r.state)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			own := t.TempDir()
			for _, name := range []string{"HOME", "LD_LIBRARY_PATH", "XDG_RUNTIME_DIR", "PIPEWIRE_RUNTIME_DIR"} {
				t.Setenv(name, own+"/"+name)
			}
			t.Setenv("AFK_TEST_PRIVATE_VALUE", "private")
			t.Setenv("PIPEWIRE_NODE", "laptop")
			r := newReadback(t)
			env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + own + "/HOME", "LD_LIBRARY_PATH=" + own + "/LD_LIBRARY_PATH",
				"XDG_RUNTIME_DIR=" + own + "/XDG_RUNTIME_DIR", "PIPEWIRE_RUNTIME_DIR=" + own + "/PIPEWIRE_RUNTIME_DIR", "LANG=C.UTF-8"}

			short, stop := context.WithTimeout(r.ctx, readerPatience)
			defer stop()
			if err := tc.read(r, short, longest+" "); err == nil || err.Error() != "answer too long for readback" || exists(r.dir+"/text") {
				t.Fatal("oversized answer:", err)
			}

			// Another program under the same name must not be the one that runs.
			original, err := os.Stat(r.speaker.Path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(script(t, r.dir, "new", "exit 3"), r.speaker.Path); err != nil {
				t.Fatal(err)
			}
			r.start(t, func() error { return tc.read(r, r.ctx, longest) })
			r.started(t)
			if got, err := os.ReadFile(r.dir + "/text"); err != nil || string(got) != clean {
				t.Errorf("text %q, %v", got, err)
			}
			proc := fmt.Sprintf("/proc/%d/", r.pid)
			if got, err := os.Stat(proc + "fd/3"); err != nil || !os.SameFile(got, original) {
				t.Error("not the pinned program:", err)
			}
			if got, err := os.Readlink(proc + "cwd"); err != nil || got != "/" {
				t.Error("folder", got, err)
			}
			list := func(name string) []string {
				data, err := os.ReadFile(proc + name)
				if err != nil {
					t.Error(err)
				}
				return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
			}
			// The kernel puts the shell in front of the program.
			if got := list("cmdline"); !slices.Equal(got, []string{"/bin/sh", "/proc/self/fd/3", "--stdin"}) {
				t.Errorf("command line %q", got)
			}
			if got := list("environ"); !slices.Equal(got, env) {
				t.Errorf("environment %q, want %q", got, env)
			}
			r.say(t, "?")
			r.wantAnswer(t, 1)
			r.say(t, "fail")
			r.wait(t)
			if r.err == nil || r.err.Error() != "readback failed or timed out" {
				t.Error("failed reader:", r.err)
			}
			r.reaped(t)

			r.start(t, func() error { return tc.read(r, r.ctx, "again") })
			r.started(t)
			r.cancel()
			r.wait(t)
			if r.err != context.Canceled {
				t.Error("cancelled reader:", r.err)
			}
			r.reaped(t)
		})
	}
}
