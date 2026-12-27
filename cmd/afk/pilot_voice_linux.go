package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
	"golang.org/x/sys/unix"
)

const voiceFallback = "To type instead, run afk pilot --text."

func runPilotVoice(o voiceOptions, out, errs io.Writer) int {
	// Suspending AFK would leave the microphone open, so Ctrl+Z cancels too.
	parent, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGTSTP, syscall.SIGQUIT)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	fail := func(err error) int {
		fmt.Fprintf(errs, "afk pilot voice: %v.\n%s\n", err, voiceFallback)
		return 1
	}
	// Voice runs as a standalone CLI. Suppress ordinary core files here
	// and in the helpers. Privileged crash collectors can ignore this.
	var original unix.Rlimit
	if unix.Getrlimit(unix.RLIMIT_CORE, &original) != nil ||
		unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{Max: original.Max}) != nil {
		return fail(errors.New("could not disable core files for voice"))
	}
	defer unix.Setrlimit(unix.RLIMIT_CORE, &original)
	var tty *writerTerminal
	if o.action == "" && o.wav == "" {
		// A pipe could carry unreviewed speech straight into another command.
		if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
			return fail(errors.New("the microphone needs an interactive terminal"))
		}
		fd, err := unix.Open("/dev/tty", unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != nil {
			return fail(errors.New("the microphone needs a controlling terminal"))
		}
		tty = &writerTerminal{fd: fd}
		defer tty.close()
		if o.model == "" && !o.auto {
			path, ok := tty.line(ctx, "Pilot · Voice · English on this CPU · microphone off\nEnter bench to compare models, scores to see results, auto to use the best,\na trusted model path (e.g. ~/models/ggml-tiny.en-q5_1.bin) or press Enter to cancel")
			if !ok || path == "" {
				return 0
			}
			switch path {
			case "bench":
				if !o.promptBench(ctx, tty) {
					return 0
				}
				o.action = path
			case "scores":
				o.action = path
			case "auto":
				o.auto = true
			default:
				o.model = voicePath(path)
				if o.model == "" {
					return fail(errors.New("enter an absolute model path"))
				}
			}
		}
	}
	if o.action == "bench" {
		bench, finish := context.WithTimeout(parent, 15*time.Minute)
		defer finish()
		if err := o.benchmark(bench, out, errs); err != nil {
			if errors.Is(err, context.Canceled) {
				return fail(errors.New("speech benchmark cancelled"))
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return fail(errors.New("speech benchmark exceeded 15 minutes. Try fewer models or clips"))
			}
			return fail(err)
		}
		return 0
	}
	if o.action == "scores" {
		b, err := o.loadBoard()
		if err != nil {
			return fail(err)
		}
		if err := printVoiceBoard(out, b); err != nil {
			return fail(err)
		}
		return 0
	}
	if o.wav != "" {
		whisper, err := o.recognizer(errs)
		if err != nil {
			return fail(err)
		}
		defer whisper.Close()
		text, err := transcribeFile(ctx, whisper, o.wav)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(errs, "Local transcript. It may be wrong. Check it before use.")
		if _, err := fmt.Fprintln(out, text); err != nil {
			return fail(errors.New("could not write the transcript"))
		}
		return 0
	}
	recorder, err := voice.FindRecorder()
	if err != nil {
		return fail(err)
	}
	defer recorder.Close()
	whisper, err := o.recognizer(errs)
	if err != nil {
		return fail(err)
	}
	defer whisper.Close()
	return voiceSession(parent, ctx, tty, recorder, whisper)
}

func voicePath(s string) string {
	if rest, found := strings.CutPrefix(s, "~/"); found {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		return home + "/" + rest // preserve symlink/.. traversal
	}
	return s
}

func (o *voiceOptions) promptBench(ctx context.Context, tty *writerTerminal) bool {
	dir, ok := tty.line(ctx, "Use a trusted folder with at least 3 speech clips and matching .txt files.\nRequires whisper-cli on PATH. Enter the samples folder or press Enter to cancel")
	if !ok || dir == "" {
		return false
	}
	o.samples = voicePath(dir)
	for len(o.models) < voice.MaxModels {
		prompt := "Enter a trusted whisper.cpp model path or press Enter to cancel"
		if len(o.models) > 0 {
			prompt = "Another model path or press Enter to benchmark and save scores"
		}
		model, ok := tty.line(ctx, prompt)
		if !ok {
			return false
		}
		if model == "" {
			break
		}
		o.models = append(o.models, voicePath(model))
	}
	return len(o.models) > 0
}

// Opening a FIFO or device must not block or have side effects.
func transcribeFile(ctx context.Context, t voice.Transcriber, path string) (string, error) {
	audio, err := voice.ReadWAVFile(path)
	if err != nil {
		return "", err
	}
	return voice.Transcribe(ctx, t, audio)
}

func voiceSession(ctx, prompt context.Context, tty *writerTerminal, recorder voice.Recorder, whisper voice.Whisper) int {
	report := func(s string) {
		ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
		defer cancel()
		tty.message(ctx, s)
	}
	if !tty.confirm(prompt, fmt.Sprintf("Pilot · Voice · one recording, transcribed on this computer\n"+
		"Mic finder   %q\nRecorder     %q\nTranscriber  %q\nModel        %q\n"+
		"The default microphone opens for up to %d seconds. AFK uploads and saves nothing.\n"+
		"The transcript stays in terminal scrollback.",
		recorder.ListerPath(), recorder.Path, whisper.Path, whisper.Model, int(voice.MaxDuration/time.Second)), "record", "") {
		report("Cancelled. The microphone was not opened.")
		return 0
	}
	audio, err := recordVoice(ctx, tty, recorder, nil)
	if err == nil {
		report(fmt.Sprintf("Recorded %.1f seconds. Transcribing on the CPU. Ctrl+C cancels.", audio.Duration().Seconds()))
		var text string
		if text, err = voice.Transcribe(ctx, whisper, audio); err == nil {
			if tty.message(ctx, "\nTranscript (may be wrong)\n  "+text+"\n\nNothing was sent or saved. Check the text, then copy what you want.") {
				return 0
			}
			err = errors.New("could not display the transcript")
		}
	}
	if errors.Is(err, context.Canceled) {
		report("Cancelled. The recording was discarded.")
		return 0
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("the session timed out")
	}
	report(fmt.Sprintf("Pilot voice stopped: %v.\n%s", err, voiceFallback))
	return 1
}

// The signal must be on screen before the microphone opens, and the
// recorder must be gone before the terminal says it is off.
func recordVoice(parent context.Context, tty *writerTerminal, recorder voice.Recorder, early *voice.Early) (voice.Audio, error) {
	ctx, discard := context.WithCancel(parent)
	defer discard()
	if !tty.message(ctx, "\a\n● MICROPHONE ON · starting") {
		return voice.Audio{}, errors.New("could not show the recording signal")
	}
	var audio voice.Audio
	var err error
	finish, started, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	waiting, stopWaiting := context.WithCancel(ctx)
	defer stopWaiting()
	go func() {
		defer close(done)
		defer stopWaiting()
		audio, err = recorder.RecordWithEarly(ctx, finish, func() { close(started) }, early)
	}()
	select {
	case <-started:
		line, ok := tty.line(waiting, "● RECORDING · speak now. Enter finishes, Ctrl+C discards")
		if ok && line == "" {
			close(finish)
		} else if ok || waiting.Err() == nil {
			// Other input, a closed terminal or a stalled one.
			discard()
		}
	case <-done:
	}
	<-done
	off, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	tty.message(off, "\n○ Microphone off")
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return audio, err
}
