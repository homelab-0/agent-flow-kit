package voice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	startLimit      = 5 * time.Second
	flushLimit      = time.Second
	transcribeLimit = 2 * time.Minute
)

var (
	errLimit   = errors.New("recording limit reached")
	errNoAudio = errors.New("the recorder delivered no audio. Check the default microphone")
	language   = regexp.MustCompile(`^([a-z]{2,3}|auto)$`)
)

// Recorder captures the default PipeWire source with pw-record.
type Recorder struct {
	Path  string
	limit time.Duration
}

// FindRecorder looks for pw-record without opening the microphone.
func FindRecorder() (Recorder, error) {
	path, err := exec.LookPath("pw-record")
	if err != nil {
		return Recorder{}, errors.New("pw-record not found. Voice needs PipeWire's recorder")
	}
	return Recorder{Path: path, limit: MaxDuration}, nil
}

// Record opens the microphone until finish closes, the limit passes or ctx
// ends. Cancellation discards the audio. The recorder has exited by the time
// Record returns. The audio stays in memory. Started runs once, when the
// first samples arrive.
func (r Recorder) Record(ctx context.Context, finish <-chan struct{}, started func()) (Audio, error) {
	rec, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	starting := time.AfterFunc(startLimit, func() { cancel(errNoAudio) })
	defer starting.Stop()
	// PipeWire may open the device before it delivers the first samples.
	// Include startup and any final flush in the advertised wall-clock cap.
	limit := time.AfterFunc(r.limit, func() { cancel(errLimit) })
	defer limit.Stop()
	pcm := &capture{max: int(r.limit * bytesPerSec / time.Second)}
	pcm.first = func() {
		starting.Stop()
		started()
	}
	pcm.full = func() { cancel(errLimit) }

	cmd := exec.Command(r.Path, "--raw", "--rate", "16000", "--channels", "1", "--format", "s16", "-")
	cmd.Env = environment("XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "PIPEWIRE_RUNTIME_DIR", "PIPEWIRE_REMOTE", "PIPEWIRE_NODE")
	cmd.Stdout = pcm
	finished, err := run(rec, finish, cmd)
	switch {
	case ctx.Err() != nil:
		return Audio{}, ctx.Err()
	case context.Cause(rec) == errNoAudio || context.Cause(rec) == errLimit && pcm.buf.Len() == 0:
		return Audio{}, errNoAudio
	case !finished && context.Cause(rec) != errLimit:
		return Audio{}, fmt.Errorf("pw-record stopped early (%s). Voice needs a microphone and a PipeWire version with pw-record --raw", outcome(err))
	}
	return Audio{pcm: pcm.buf.Bytes()[:pcm.buf.Len()&^1]}, nil
}

// Whisper runs whisper.cpp's whisper-cli once per transcript, on the CPU.
type Whisper struct{ Path, Model, language string }

// NewWhisper checks an installed CLI and a local model. An empty path looks
// for whisper-cli on PATH. Nothing is downloaded.
func NewWhisper(path, model, lang string) (Whisper, error) {
	if !language.MatchString(lang) {
		return Whisper{}, errors.New("use a language code such as en, or auto")
	}
	if path == "" {
		path = "whisper-cli"
	}
	path, err := exec.LookPath(path)
	if err == nil {
		path, err = filepath.Abs(path)
	}
	if err != nil {
		return Whisper{}, errors.New("whisper-cli not found. Install whisper.cpp yourself or pass --whisper with its path")
	}
	model, err = filepath.Abs(model)
	if err != nil {
		return Whisper{}, err
	}
	if info, err := os.Stat(model); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return Whisper{}, errors.New("the model is not a readable file. Pass --model with a whisper.cpp model you downloaded")
	}
	return Whisper{Path: path, Model: model, language: lang}, nil
}

// Transcribe implements Transcriber. The audio is handed over in an
// anonymous memory file, so it has no name on disk and disappears with the
// last process holding it, even if AFK is killed.
func (w Whisper) Transcribe(ctx context.Context, a Audio) (string, error) {
	fd, err := unix.MemfdCreate("afk-voice", unix.MFD_CLOEXEC)
	if err != nil {
		return "", errors.New("could not create a private audio buffer")
	}
	file := os.NewFile(uintptr(fd), "afk-voice")
	defer file.Close()
	// Older whisper.cpp versions ignore clips under a second. Pad a copy so
	// a short "yes" still counts.
	if short := bytesPerSec*11/10 - len(a.pcm); short > 0 {
		a.pcm = append(bytes.Clone(a.pcm), make([]byte, short)...)
	}
	if _, err := file.Write(a.WAV()); err != nil {
		return "", errors.New("could not fill the private audio buffer")
	}
	limited, cancel := context.WithTimeout(ctx, transcribeLimit)
	defer cancel()
	cmd := exec.Command(w.Path, "--model", w.Model, "--file", "/proc/self/fd/3", "--language", w.language,
		"--no-gpu", "--no-timestamps", "--no-prints")
	cmd.Env = append(environment(), "LANG=C.UTF-8")
	cmd.ExtraFiles = []*os.File{file}
	out, logs := &capture{max: 64 << 10}, &tail{}
	cmd.Stdout, cmd.Stderr = out, logs
	_, err = run(limited, nil, cmd)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case limited.Err() != nil:
		return "", errors.New("transcription took over two minutes. Try a smaller model")
	case out.over:
		return "", errors.New("whisper-cli printed too much text")
	case err != nil:
		return "", fmt.Errorf("whisper-cli failed (%s). Check that the model works with your whisper.cpp version", outcome(err))
	case out.buf.Len() == 0 && bytes.Contains(logs.buf, []byte("error:")):
		// Some versions exit 0 after failing to read the audio.
		return "", errors.New("whisper-cli could not read the recording")
	}
	return out.buf.String(), nil
}

// environment passes on what these programs need to start. API keys and the
// rest of AFK's environment stay behind.
func environment(names ...string) []string {
	var env []string
	for _, name := range append([]string{"PATH", "HOME", "LD_LIBRARY_PATH"}, names...) {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// run owns cmd's whole process group. Closing finish asks it to flush and
// exit; ctx kills it. Nothing in the group outlives the call.
func run(ctx context.Context, finish <-chan struct{}, cmd *exec.Cmd) (finished bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// The kernel ties Pdeathsig to the thread that started the child, so
	// keep that thread until the child is gone. This closes the microphone
	// even when AFK itself is killed.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cmd.Dir = "/"
	cmd.WaitDelay = flushLimit
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	pid := cmd.Process.Pid
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		// Leave the leader unreaped so its group ID can't be reused
		// before the group is killed below.
		for unix.Waitid(unix.P_PID, pid, nil, unix.WEXITED|unix.WNOWAIT, nil) == unix.EINTR {
		}
	}()
	var force <-chan time.Time
wait:
	for {
		select {
		case <-exited:
			break wait
		case <-ctx.Done():
			break wait
		case <-force:
			break wait
		case <-finish:
			finish, finished = nil, true
			_ = unix.Kill(-pid, unix.SIGINT)
			force = time.After(flushLimit)
		}
	}
	_ = unix.Kill(-pid, unix.SIGKILL)
	<-exited
	return finished, cmd.Wait()
}

// outcome omits program output and paths, which could carry private text.
func outcome(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.Error()
	}
	if err == nil {
		return "exit status 0"
	}
	return "could not run it"
}

// capture keeps up to max bytes and reports the first and the excess ones.
type capture struct {
	buf         bytes.Buffer
	max         int
	first, full func()
	over        bool
}

func (c *capture) Write(p []byte) (int, error) {
	if len(p) > 0 && c.buf.Len() == 0 && c.first != nil {
		c.first()
	}
	if room := c.max - c.buf.Len(); len(p) > room {
		c.buf.Write(p[:room])
		c.over = true
		if c.full != nil {
			c.full()
		}
		return room, errLimit
	}
	return c.buf.Write(p)
}

// tail drains a stream, keeping the end of it.
type tail struct{ buf []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	t.buf = t.buf[max(0, len(t.buf)-4096):]
	return len(p), nil
}
