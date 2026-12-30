package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// nativeSpeech is what one session hears and speaks with. All of it is on this computer.
type nativeSpeech struct {
	// transcribe is a voice.Whisper and must reach voice.Input.Listen as it is, because
	// only then are its helpers started ahead of time. So it asks for no permission,
	// and nothing here can stop its words from being used after the session. That is up
	// to the listener. It must pass a context made from the session's, and ask turn.Check
	// with that context right before it uses, shows or passes on any words. Words without
	// an error are no permission, because that can end while they are transcribed.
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

	errNoSpeechModel   = errors.New("Pilot has no speech model to use. It needs whisper-cli from whisper.cpp on your PATH, and either a ggml-tiny.en-q5_1.bin that you trust in afk/voice in your data folder, which is normally ~/.local/share, or an English model that passed afk pilot voice bench in the last 30 days. Then press Start")
	errBadSpeechModel  = errors.New("none of the speech models in your last afk pilot voice bench passed. Check that whisper-cli is on your PATH and run the benchmark again with another English model, then press Start")
	errLostSpeechModel = errors.New("Pilot can't use the speech model that passed your last afk pilot voice bench. That model or the whisper-cli on your PATH is missing or no longer the same. Check both and run the benchmark again, then press Start")
	errNoSpeechFolder  = errors.New("Pilot can't find your AFK data folder. Set HOME to an absolute path, then start Pilot again")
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
// takes a model that the person put in AFK's data folder, unless it seems to be one that
// failed there. It asks permit between the steps.
func findRecognizer(permit func() error) (nativeRecognizer, string, error) {
	return findModel(permit, unmeasuredModels)
}

// findModel is findRecognizer with another order.
func findModel(permit func() error, unmeasured []string) (nativeRecognizer, string, error) {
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
	for _, model := range unmeasured {
		if err := permit(); err != nil {
			return nil, "", err
		}
		w, err := voice.NewWhisper("", filepath.Join(dir, "voice", model), "en")
		if err != nil {
			continue
		}
		files, err := w.Stamps()
		if err == nil && !seemsToFail(board, model, files) {
			return w, "Unmeasured" + modelName(model), nil
		}
		w.Close()
	}
	switch {
	case len(board.Scores) == 0:
		return nil, "", errNoSpeechModel
	case slices.ContainsFunc(board.Scores, board.Eligible):
		return nil, "", errLostSpeechModel
	}
	return nil, "", errBadSpeechModel
}

// seemsToFail reports whether the benchmark, if it was made with this whisper-cli, speaks
// against the model called name. Its own result decides if it has one. Moving or copying
// a file changes its stamp, so otherwise a failed model of the same name and size counts.
//
// That is a guess, as two models can share both. So it may only leave a model out, and
// never makes one count as measured. A model that failed under another name is not found.
func seemsToFail(b voice.Board, name string, files voice.Stamps) bool {
	size := stampSize(files.Model)
	passed, alike := false, false
	for _, r := range b.Scores {
		failed := !b.Eligible(r)
		switch {
		case r.Files == files && failed:
			return true
		case r.Files == files:
			passed = true
		case failed && r.Files.Helper == files.Helper && filepath.Base(r.Model) == name && size != "" && stampSize(r.Files.Model) == size:
			alike = true
		}
	}
	return alike && !passed
}

// modelStamp is how voice.Stamps writes the inode, size and two times of a file.
var modelStamp = regexp.MustCompile(`^[0-9]+:([1-9][0-9]*):-?[0-9]+:-?[0-9]+$`)

// stampSize returns the size in a stamp, or nothing if that is not a complete one.
func stampSize(stamp string) string {
	if m := modelStamp.FindStringSubmatch(stamp); m != nil {
		return m[1]
	}
	return ""
}

// commonModels are the names that whisper.cpp publishes its models under.
var commonModels = strings.Fields(`
	tiny   tiny-q5_1   tiny-q8_0   tiny.en   tiny.en-q5_1   tiny.en-q8_0
	base   base-q5_1   base-q8_0   base.en   base.en-q5_1   base.en-q8_0
	small  small-q5_1  small-q8_0  small.en  small.en-q5_1  small.en-q8_0  small.en-tdrz
	medium medium-q5_0 medium-q8_0 medium.en medium.en-q5_0 medium.en-q8_0
	large-v1 large-v2 large-v2-q5_0 large-v2-q8_0 large-v3 large-v3-q5_0
	large-v3-turbo large-v3-turbo-q5_0 large-v3-turbo-q8_0`)

// modelName is the end of a label. Any name that is not common can be long or private,
// even if it only adds something to one that is.
func modelName(path string) string {
	for _, name := range commonModels {
		if filepath.Base(path) == "ggml-"+name+".bin" {
			return " · " + name
		}
	}
	return " · your own model"
}
