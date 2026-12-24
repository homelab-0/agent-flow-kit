// Package voice turns one short recording into text on this computer. It
// grants no authority: a transcript is untrusted text for a person to
// review, never an instruction, an approval or a message to send.
package voice

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrNoSpeech means there was nothing to transcribe.
var ErrNoSpeech = errors.New("no speech recognized")

const maxTranscript = 8 << 10

// A Transcriber turns bounded audio into raw text. It must stop its own
// work before returning when the context ends. Call it through Transcribe,
// which checks the text.
type Transcriber interface {
	Transcribe(context.Context, Audio) (string, error)
}

// Transcribe runs t and returns one line of printable text. Silent audio
// never reaches t, since speech models tend to invent words for it.
func Transcribe(ctx context.Context, t Transcriber, a Audio) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if a.silent() {
		return "", ErrNoSpeech
	}
	raw, err := t.Transcribe(ctx, a)
	// A result that raced with cancellation is no longer wanted.
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", err
	}
	return clean(raw)
}

// A cough can yield "(gunshot)" or "(upbeat music)" depending on the
// speech model. Discard standalone annotations, not words beside one.
var annotations = regexp.MustCompile(`^(\[[^\[\]]+\]|\([^()]+\)|\*[^*]+\*|[♪♫]|[ \p{P}])+$`)

func clean(raw string) (string, error) {
	if len(raw) > maxTranscript {
		return "", errors.New("the transcript is too long")
	}
	if !utf8.ValidString(raw) {
		return "", errors.New("the transcriber returned invalid text")
	}
	words := false
	text := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case r == '\u200c' || r == '\u200d':
			return r // joiners are part of ordinary spelling in some scripts
		case unicode.In(r, unicode.C, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
			return -1 // terminal controls, direction overrides, hidden tags
		}
		words = words || unicode.IsLetter(r) || unicode.IsNumber(r)
		return r
	}, raw)
	text = strings.Join(strings.Fields(text), " ")
	// Keep the ordinary silence marker separate from other sound labels.
	if words && text != "[BLANK_AUDIO]" && annotations.MatchString(text) {
		return "", fmt.Errorf("%w (only sound annotations)", ErrNoSpeech)
	}
	if !words || text == "[BLANK_AUDIO]" {
		return "", ErrNoSpeech
	}
	return text, nil
}
