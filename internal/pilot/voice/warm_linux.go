package voice

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/procgroup"
)

// Whisper encodes 30 seconds however short the clip is. Half of that halves
// the wait. At 5 seconds it repeated and invented words, so do not go lower
// without measuring accuracy. Decoding is greedy because in
// the short window a losing beam sometimes ran on for a second after "Stop."
// From 9 seconds of speech the short window sometimes repeated a phrase or
// dropped whole sentences that the full one kept. Leave a second to spare.
const (
	window     = "768"           // positions of 20 ms, 15.36 s
	windowClip = 8 * bytesPerSec // longer clips get the full window
)

// A build that cannot do this fails on every clip. A helper that was killed or
// could not read once looks the same, but the next one works. So preloading
// ends only after this many failures with no text from a helper in between.
// Each one runs a clip twice. Until the first text, so does a clip without
// words, which proves nothing either way.
const maxFailures = 3

// warmWhisper keeps one whisper-cli started with its model loaded, blocked
// reading standard input. Each helper still serves one clip and exits, so
// cancelling can kill it. Same program and model as the measured Whisper,
// with more threads where the machine has them and a shorter window.
type warmWhisper struct {
	Whisper
	mu       sync.Mutex
	next     *helper
	works    bool // has returned text once
	failures int  // since the last text
	off      bool // stopped, or failed too often
}

type helper struct {
	cancel context.CancelFunc
	stdin  *io.PipeWriter
	out    capture
	logs   tail // only searched, never shown
	err    error
	done   chan struct{}
}

func (w Whisper) warm() (Transcriber, func()) {
	s := &warmWhisper{Whisper: w}
	s.next = s.spawn()
	return s, s.close
}

func (s *warmWhisper) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.off = true
	if s.next != nil {
		s.next.kill()
		s.next = nil
	}
}

func (h *helper) kill() {
	h.cancel()
	<-h.done
}

func (s *warmWhisper) spawn() *helper {
	ctx, cancel := context.WithCancel(context.Background())
	stdin, w := io.Pipe()
	h := &helper{cancel: cancel, stdin: w, out: capture{max: 64 << 10}, done: make(chan struct{})}
	// "-" is read only after the model has loaded. With it, whisper-cli
	// prints text only through --output-txt.
	cmd := exec.Command("/proc/self/fd/4", "--model", "/proc/self/fd/3", "--file", "-", "--language", s.language,
		"--no-gpu", "--no-timestamps", "--no-prints", "--output-txt", "--audio-ctx", window,
		"--beam-size", "1", "--best-of", "1")
	if n := min(8, runtime.NumCPU()/2); n > 4 {
		cmd.Args = append(cmd.Args, "--threads", strconv.Itoa(n))
	}
	cmd.Args[0] = s.Path
	cmd.Env = append(environment(), "LANG=C.UTF-8")
	cmd.ExtraFiles = []*os.File{s.model, s.binary}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &h.out, &h.logs
	cmd.Dir = "/"
	// Unblock exec's copy so a killed helper is reaped at once.
	context.AfterFunc(ctx, func() { stdin.CloseWithError(context.Canceled) })
	go func() {
		defer close(h.done)
		defer cancel()
		_, h.err = procgroup.Run(ctx, cmd, nil, 0)
	}()
	return h
}

func (s *warmWhisper) Transcribe(ctx context.Context, a Audio) (string, error) {
	s.mu.Lock()
	if s.off || len(a.pcm) > windowClip {
		s.mu.Unlock()
		return s.Whisper.Transcribe(ctx, a)
	}
	h := s.next
	if h == nil {
		h = s.spawn()
	}
	// Load the following one while this one works.
	s.next = s.spawn()
	s.mu.Unlock()

	defer h.kill()
	stop := context.AfterFunc(ctx, h.cancel)
	defer stop()
	limit := time.AfterFunc(transcribeLimit, h.cancel)
	defer limit.Stop()
	if short := bytesPerSec*11/10 - len(a.pcm); short > 0 {
		a.pcm = append(bytes.Clone(a.pcm), make([]byte, short)...)
	}
	_, err := h.stdin.Write(a.WAV())
	h.stdin.Close()
	<-h.done
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if !limit.Stop() {
		return "", errors.New("transcription took over two minutes. Try a smaller model")
	}
	text := h.out.buf.String()
	empty := len(bytes.TrimSpace(h.out.buf.Bytes())) == 0
	// Some versions exit 0 after failing to read the audio.
	failed := err != nil || h.err != nil || h.out.over || empty && bytes.Contains(h.logs.buf, []byte("error:"))
	s.mu.Lock()
	if !failed && !empty {
		s.works, s.failures = true, 0
	}
	// Empty output is silence only from a build known to print text.
	ok := !failed && s.works
	s.mu.Unlock()
	if ok {
		return text, nil
	}
	// Fall back to the plain invocation, which also explains failures.
	text, err = s.Whisper.Transcribe(ctx, a)
	if err != nil {
		return "", err // the helper may not be what is wrong
	}
	// A helper that stayed quiet was right if there are no words.
	if _, none := clean(text); failed || !errors.Is(none, ErrNoSpeech) {
		s.failure()
	}
	return text, nil
}

func (s *warmWhisper) failure() {
	s.mu.Lock()
	s.failures++
	last := s.failures >= maxFailures
	s.mu.Unlock()
	if last {
		s.close()
	}
}
