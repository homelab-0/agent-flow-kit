package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// nativeSpeech is what one session hears and speaks with. All of it is on this computer.
type nativeSpeech struct {
	// transcribe is a voice.Whisper and must reach voice.Input.Listen as it is, because
	// only then are its helpers started ahead of time. So it asks for no permission.
	// Whoever uses it must pass a context of the session, and ask turn.Check before
	// using any words, as nativeListener does.
	transcribe voice.Transcriber
	// speak is for live.Options.Speak. It is nil if there is nothing to speak with.
	speak func(context.Context, string) error
	// label tells the person which model hears them, and whether replies are spoken. It
	// names no folder.
	label string
	// close releases the files. Call it once listening has ended and speak has returned,
	// whether or not the session still has permission. More calls do nothing.
	close func()
}

var (
	errOtherSpeech = errors.New("Pilot speech only works for the session that opened it")

	errNoSpeechModel  = errors.New("Pilot has no speech model to use. Install whisper-cli from whisper.cpp on your PATH, and put a ggml-tiny.en-q5_1.bin that you trust in afk/voice in your data folder, which is normally ~/.local/share. Then press Start")
	errBadSpeechModel = errors.New("your speech models did not pass the last afk pilot voice bench. Run it again with another English model, then press Start")
	errNoSpeechFolder = errors.New("Pilot can't find your AFK data folder. Set HOME to an absolute path, then start Pilot again")
)

// unmeasuredModels are tried in this order, the fastest first.
var unmeasuredModels = []string{"ggml-tiny.en-q5_1.bin", "ggml-base.en-q5_1.bin"}

// nativeRecognizer is the part of voice.Whisper that a session uses.
type nativeRecognizer interface {
	voice.Transcriber
	Close()
}

// nativeReader is the part of voice.Speaker that a session uses.
type nativeReader interface {
	ReadPausable(context.Context, string, func() (bool, <-chan struct{})) error
	Close()
}

// openNativeSpeech finds the local programs and the model of the session that ctx was
// made from, and holds them open. It installs and runs nothing, and opens no microphone.
// The caller must call close of the result in the end. After an error there is nothing
// to close.
//
// Opening a file can't be interrupted. If ctx ends meanwhile, this returns after it.
func openNativeSpeech(ctx context.Context) (nativeSpeech, error) {
	return openSpeech(ctx, findRecognizer, func() (nativeReader, error) { return voice.FindSpeaker() })
}

// openSpeech is openNativeSpeech with other ways to find things, for tests. What they
// return with an error is not used, and must need no Close.
func openSpeech(ctx context.Context, recognizer func(permit func() error) (nativeRecognizer, string, error), reader func() (nativeReader, error)) (nativeSpeech, error) {
	g := grantOf(ctx)
	permit := func(ctx context.Context) error {
		if g == nil || grantOf(ctx) != g {
			return errOtherSpeech
		}
		return g.permits(ctx)
	}
	if err := permit(ctx); err != nil {
		return nativeSpeech{}, err
	}
	hears, label, err := recognizer(func() error { return permit(ctx) })
	if over := permit(ctx); over != nil {
		if err == nil {
			hears.Close()
		}
		return nativeSpeech{}, over
	}
	if err != nil {
		return nativeSpeech{}, err
	}
	reads, missing := reader()
	release := sync.OnceFunc(func() {
		hears.Close()
		if missing == nil {
			reads.Close()
		}
	})
	if err := permit(ctx); err != nil {
		release()
		return nativeSpeech{}, err
	}
	s := nativeSpeech{transcribe: hears, label: label, close: release}
	if missing != nil {
		s.label += " · Text replies only, no espeak-ng"
		return s, nil
	}
	s.speak = func(ctx context.Context, text string) error { return readPermitted(ctx, permit, reads, text) }
	return s, nil
}

// readPermitted reads text aloud once ctx is not on hold. It is silent during every later
// hold, and asks permit before it starts and after each hold. If permission ends between
// holds and ctx does not end with it, that is only noticed once the reader is done.
func readPermitted(ctx context.Context, permit func(context.Context) error, r nativeReader, text string) error {
	if err := permit(ctx); err != nil {
		return err
	}
	err := turn.Wait(ctx)
	if over := permit(ctx); over != nil {
		return over // it knows why, while turn.Wait may only say that ctx has ended
	}
	if err != nil {
		return err
	}
	reading, stop := context.WithCancel(ctx)
	defer stop()
	var refused error // the reader asks for the state from this goroutine
	err = r.ReadPausable(reading, text, func() (bool, <-chan struct{}) {
		// In this order, a hold that begins while permit runs is noticed.
		held, changed := turn.State(ctx)
		if !held && refused == nil {
			if refused = permit(ctx); refused != nil {
				stop()
			}
		}
		return held || refused != nil, changed
	})
	if refused != nil {
		return refused
	}
	if over := permit(ctx); over != nil {
		return over
	}
	return err
}

// findRecognizer prefers the model that did best in the person's own English benchmark,
// if its scores still count and neither it nor whisper-cli has changed. Otherwise it
// takes a model that the person put in AFK's data folder, unless this very file is known
// to hear badly. It asks permit between the steps.
func findRecognizer(permit func() error) (nativeRecognizer, string, error) {
	opts := voiceOptions{auto: true, language: "en"}
	if w, err := opts.recognizer(io.Discard); err == nil {
		return w, "Measured" + modelName(w.Model), nil
	}
	if err := permit(); err != nil {
		return nil, "", err
	}
	board, _ := opts.loadBoard() // empty if its scores don't count
	home, _ := os.UserHomeDir()
	dir := config.DataDir(home, os.Getenv)
	if !filepath.IsAbs(dir) {
		return nil, "", errNoSpeechFolder
	}
	why := errNoSpeechModel
	for _, model := range unmeasuredModels {
		if err := permit(); err != nil {
			return nil, "", err
		}
		w, err := voice.NewWhisper("", filepath.Join(dir, "voice", model), "en")
		if err != nil {
			continue
		}
		files, err := w.Stamps()
		failed := slices.ContainsFunc(board.Scores, func(r voice.Score) bool { return r.Files == files && !board.Eligible(r) })
		if err == nil && !failed {
			return w, "Unmeasured" + modelName(model), nil
		}
		w.Close()
		if failed {
			why = errBadSpeechModel
		}
	}
	return nil, "", why
}

var commonModel = regexp.MustCompile(`^ggml-((?:tiny|base|small|medium|large)[a-z0-9._-]{0,24})\.bin$`)

// modelName is the end of a label. Only the usual names of whisper.cpp models are shown,
// because any other can be long or private.
func modelName(path string) string {
	if m := commonModel.FindStringSubmatch(filepath.Base(path)); m != nil {
		return " · " + m[1]
	}
	return " · your own model"
}
