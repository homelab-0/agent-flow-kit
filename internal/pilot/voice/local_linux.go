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
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/procgroup"
	"golang.org/x/sys/unix"
)

const (
	startLimit      = 5 * time.Second
	transcribeLimit = 2 * time.Minute
)

// ErrNoRecorder means that there is no pw-record on PATH that can be used.
var ErrNoRecorder = errors.New("pw-record not found. Voice needs PipeWire's recorder")

var (
	errLimit   = errors.New("recording limit reached")
	errNoAudio = errors.New("the recorder delivered no audio. Check the default microphone")
	language   = regexp.MustCompile(`^([a-z]{2,3}|auto)$`)
)

// Recorder captures one microphone with pw-record. It asks pw-dump which one.
type Recorder struct {
	Path   string
	binary *os.File
	lister lister
	limit  time.Duration
}

// FindRecorder pins pw-record and pw-dump without opening the microphone.
// Call Close after the session, including when consent is declined.
func FindRecorder() (Recorder, error) {
	path, binary, err := pinCommand("pw-record")
	if err != nil {
		return Recorder{}, ErrNoRecorder
	}
	l, err := findLister()
	if err != nil {
		binary.Close()
		return Recorder{}, err
	}
	return Recorder{Path: path, binary: binary, lister: l, limit: MaxDuration}, nil
}

func (r Recorder) Close() {
	r.binary.Close()
	r.lister.Close()
}

// ListerPath is the pinned pw-dump, to show beside Path before consent.
func (r Recorder) ListerPath() string { return r.lister.path }

// command prepares pw-record for this microphone and no other. It sets all
// four properties, because without them the session manager may move the
// stream to another source or a speaker, when it starts or later.
// PIPEWIRE_NODE would name a target too, so it stays behind.
func (r Recorder) command(in Input, format string, options ...string) *exec.Cmd {
	args := append([]string{"--raw", "--rate", "16000", "--channels", "1", "--format", format}, options...)
	args = append(args, "--target", in.ID,
		"--properties", "{ node.dont-fallback = true, node.dont-reconnect = true, node.dont-move = true, stream.capture.sink = false }", "-")
	cmd := exec.Command("/proc/self/fd/3", args...)
	cmd.Args[0] = r.Path // pw-cat selects recording mode from argv[0].
	cmd.ExtraFiles = []*os.File{r.binary}
	cmd.Env = environment(pipewireEnv...)
	cmd.Dir = "/"
	return cmd
}

// Record opens the default microphone until finish closes, the limit passes
// or ctx ends. It stays with the microphone that is the default at the start
// and fails if there is no certain one. Cancellation discards the audio, and so
// does a recorder that exits by itself or, once started, delivers nothing for
// stallLimit. Silence arrives as samples and is no reason to fail. A microphone
// lost less than stallLimit before finish or the time limit can go unnoticed:
// Record then returns what came before. The recorder has exited by the time
// Record returns. The audio stays in memory. Started runs once, when the first
// samples arrive.
func (r Recorder) Record(ctx context.Context, finish <-chan struct{}, started func()) (Audio, error) {
	return r.RecordWithEarly(ctx, finish, started, nil)
}

// RecordWithEarly records exactly as Record does. With a non-nil Early it
// can also start transcribing before finish closes. On success pass the
// returned Audio to Early.Finish. On failure no recognition is left running.
func (r Recorder) RecordWithEarly(ctx context.Context, finish <-chan struct{}, started func(), early *Early) (audio Audio, err error) {
	defer func() {
		if err != nil {
			early.Cancel()
		}
	}()
	rec, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// PipeWire may open the device before it delivers the first samples.
	// Include the lookup, startup and any final flush in the advertised
	// wall-clock cap.
	limit := time.AfterFunc(r.limit, func() { cancel(errLimit) })
	defer limit.Stop()

	in, err := r.lister.defaultInput(rec)
	switch {
	case ctx.Err() != nil:
		return Audio{}, ctx.Err()
	case err != nil && rec.Err() != nil: // the limit above, not the caller
		return Audio{}, errNoList
	case err != nil:
		return Audio{}, err
	}

	// The lookup has a limit of its own. A slow one must not use up the
	// recorder's, or the error would blame the microphone.
	starting := time.AfterFunc(startLimit, func() { cancel(errNoAudio) })
	defer starting.Stop()
	pcm := &capture{max: int(r.limit * bytesPerSec / time.Second)}
	pcm.first = func() {
		starting.Stop()
		started()
	}
	pcm.full = func() { cancel(errLimit) }
	// A recorder can outlive its link to the microphone. From the first sample
	// until it exits, every chunk puts off this timer. Until then the two
	// timers above come first.
	stalled := time.AfterFunc(r.limit+stallLimit, func() { cancel(errStalled) })
	defer stalled.Stop()
	pcm.more = func() { stalled.Reset(stallLimit) }

	cmd := r.command(in, "s16")
	cmd.Stdout = pcm
	if early != nil && early.t != nil {
		probe := &pauseDetector{capture: pcm, early: early, finish: finish}
		cmd.Stdout = probe
		defer func() {
			if err == nil && probe.job != nil && (pcm.over || pcm.buf.Len()%2 != 0) {
				// Record drops incomplete samples. Don't infer silence from one.
				probe.job.stop()
			}
		}()
	}
	finished, err := procgroup.Run(rec, cmd, finish, 0)
	switch {
	case ctx.Err() != nil:
		return Audio{}, ctx.Err()
	case context.Cause(rec) == errNoAudio || context.Cause(rec) == errLimit && pcm.buf.Len() == 0:
		return Audio{}, errNoAudio
	case context.Cause(rec) == errStalled: // also when finish closed at the same time
		return Audio{}, errStalled
	case !finished && context.Cause(rec) != errLimit:
		return Audio{}, fmt.Errorf("pw-record stopped early (%s). Check that the default microphone is still connected and that pw-record supports --raw", outcome(err))
	}
	return Audio{pcm: pcm.buf.Bytes()[:pcm.buf.Len()&^1]}, nil
}

// Whisper runs whisper.cpp's whisper-cli once per transcript, on the CPU.
type Whisper struct {
	Path, Model, language string
	binary, model         *os.File
}

func (w Whisper) Close() {
	w.binary.Close()
	w.model.Close()
}

// Search PATH with the kernel's path semantics. LookPath joins and cleans
// PATH entries, so "link/.." can silently select a different executable.
// As with LookPath, never implicitly run from a relative PATH entry.
func pinCommand(name string) (string, *os.File, error) {
	if strings.Contains(name, "/") {
		path, err := fromCWD(name)
		if err != nil {
			return "", nil, err
		}
		f, err := pinExecutable(path)
		return path, f, err
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		path := dir + "/" + name
		f, err := pinExecutable(path)
		if err != nil {
			continue
		}
		if !filepath.IsAbs(path) {
			f.Close()
			return "", nil, exec.ErrDot
		}
		return path, f, nil
	}
	return "", nil, exec.ErrNotFound
}

func pinExecutable(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		unix.Access(fmt.Sprintf("/proc/self/fd/%d", fd), unix.X_OK) != nil {
		unix.Close(fd)
		return nil, exec.ErrNotFound
	}
	return os.NewFile(uintptr(fd), path), nil
}

// The helper runs from /. Prefix relative paths without cleaning them.
// In link/../file the kernel resolves link before stepping up a directory.
func fromCWD(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return cwd + "/" + path, nil
}

// NewWhisper checks an installed CLI and a local model. An empty path looks
// for whisper-cli on PATH. Call Close to release both pinned files.
func NewWhisper(path, model, lang string) (Whisper, error) {
	if !language.MatchString(lang) {
		return Whisper{}, errors.New("use a language code such as en, or auto")
	}
	if path == "" {
		path = "whisper-cli"
	}
	path, binary, err := pinCommand(path)
	if err != nil {
		return Whisper{}, errors.New("whisper-cli not found. Install whisper.cpp yourself or pass --whisper with its path")
	}
	model, err = fromCWD(model)
	if err != nil {
		binary.Close()
		return Whisper{}, err
	}
	f, err := openRegular(model)
	if err != nil {
		binary.Close()
		return Whisper{}, errors.New("the model is not a readable file. Pass --model with a whisper.cpp model you downloaded")
	}
	return Whisper{Path: path, Model: model, language: lang, binary: binary, model: f}, nil
}

// O_PATH pins the target without invoking a device driver or pairing with
// a FIFO writer. Reopen only the verified inode, never the name.
func openRegular(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size <= 0 {
		return nil, errors.New("expected a nonempty regular file")
	}
	return os.Open(fmt.Sprintf("/proc/self/fd/%d", fd))
}

// ReadWAVFile validates a local regular file before reading any samples.
func ReadWAVFile(path string) (Audio, error) {
	f, err := openRegular(path)
	if err != nil {
		return Audio{}, errors.New("the WAV input must be a readable regular file")
	}
	defer f.Close()
	return ReadWAV(f)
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
	// ExtraFiles become descriptors 3, 4 and 5 in the child. No approved
	// path is resolved a second time after the user starts recording.
	cmd := exec.Command("/proc/self/fd/5", "--model", "/proc/self/fd/4", "--file", "/proc/self/fd/3", "--language", w.language,
		"--no-gpu", "--no-timestamps", "--no-prints")
	cmd.Args[0] = w.Path
	cmd.Env = append(environment(), "LANG=C.UTF-8")
	cmd.ExtraFiles = []*os.File{file, w.model, w.binary}
	out, logs := &capture{max: 64 << 10}, &tail{}
	cmd.Stdout, cmd.Stderr = out, logs
	cmd.Dir = "/"
	_, err = procgroup.Run(limited, cmd, nil, 0)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case limited.Err() != nil:
		return "", errors.New("transcription took over two minutes. Try a smaller model")
	case out.over:
		return "", errors.New("whisper-cli printed too much text")
	case err != nil:
		return "", fmt.Errorf("whisper-cli failed (%s). Check that the model works with your whisper.cpp version", outcome(err))
	case len(bytes.TrimSpace(out.buf.Bytes())) == 0 && bytes.Contains(logs.buf, []byte("error:")):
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

// capture keeps up to max bytes and reports the first, all and the excess ones.
type capture struct {
	buf               bytes.Buffer
	max               int
	first, more, full func()
	over              bool
}

func (c *capture) Write(p []byte) (int, error) {
	if len(p) > 0 && c.buf.Len() == 0 && c.first != nil {
		c.first()
	}
	if len(p) > 0 && c.more != nil {
		c.more()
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
