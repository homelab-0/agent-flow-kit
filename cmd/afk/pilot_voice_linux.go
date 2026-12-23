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

const voiceFallback = "To type instead, run afk pilot."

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
	// and in both helpers. Privileged crash collectors can ignore this.
	var original unix.Rlimit
	if unix.Getrlimit(unix.RLIMIT_CORE, &original) != nil ||
		unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{Max: original.Max}) != nil {
		return fail(errors.New("could not disable core files for voice"))
	}
	defer unix.Setrlimit(unix.RLIMIT_CORE, &original)
	if o.wav != "" {
		whisper, err := voice.NewWhisper(o.whisper, o.model, o.language)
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
	// A pipe could carry unreviewed speech straight into another command.
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		return fail(errors.New("the microphone needs an interactive terminal"))
	}
	fd, err := unix.Open("/dev/tty", unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return fail(errors.New("the microphone needs a controlling terminal"))
	}
	tty := &writerTerminal{fd: fd}
	defer tty.close()
	if o.model == "" {
		path, ok := tty.line(ctx, "Pilot · Voice · English on this CPU · microphone off\nRequires whisper-cli on PATH. Enter a trusted whisper.cpp model path (e.g. ~/models/ggml-tiny.en-q5_1.bin) or press Enter to cancel")
		if !ok || path == "" {
			return 0
		}
		if rest, found := strings.CutPrefix(path, "~/"); found {
			home, err := os.UserHomeDir()
			if err != nil {
				return fail(errors.New("enter an absolute model path"))
			}
			path = home + "/" + rest // preserve symlink/.. traversal
		}
		o.model = path
	}
	whisper, err := voice.NewWhisper(o.whisper, o.model, o.language)
	if err != nil {
		return fail(err)
	}
	defer whisper.Close()
	return voiceSession(parent, ctx, tty, recorder, whisper)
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
		"Recorder     %q\nTranscriber  %q\nModel        %q\n"+
		"The default microphone opens for up to %d seconds. AFK uploads and saves nothing.\n"+
		"The transcript stays in terminal scrollback.",
		recorder.Path, whisper.Path, whisper.Model, int(voice.MaxDuration/time.Second)), "record", "") {
		report("Cancelled. The microphone was not opened.")
		return 0
	}
	audio, err := recordVoice(ctx, tty, recorder)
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
func recordVoice(parent context.Context, tty *writerTerminal, recorder voice.Recorder) (voice.Audio, error) {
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
		audio, err = recorder.Record(ctx, finish, func() { close(started) })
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
