// Package voice turns a short recording or a caller's stream of samples into
// text on this computer. It grants no authority: a transcript is untrusted
// text for a person to review, never an instruction, an approval or a message
// to send.
package voice

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrNoSpeech means there was nothing to transcribe.
var ErrNoSpeech = errors.New("no speech recognized")

// ErrStillOn is what listening ends with, whatever else ended it, if nobody can tell
// whether the microphone is off.
var ErrStillOn = errors.New("the microphone may still be on, as Windows did not answer when AFK turned it off. Close AFK's window to be sure")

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
// Consume whole delimiters so **a** Stop **b** cannot be reinterpreted
// as three single-star labels separated by punctuation.
func annotationsOnly(s string) bool {
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		s = s[size:]
		switch r {
		case '[', '(':
			open, close := "[", "]"
			if r == '(' {
				open, close = "(", ")"
			}
			body, rest, ok := strings.Cut(s, close)
			if !ok || strings.Contains(body, open) {
				return false
			}
			s = rest
		case '*':
			body := strings.TrimLeft(s, "*")
			width := 1 + len(s) - len(body)
			end := strings.IndexByte(body, '*')
			if end < 1 {
				return false
			}
			s = strings.TrimLeft(body[end:], "*")
			if len(body[end:])-len(s) != width {
				return false
			}
		default:
			if r != ' ' && r != '♪' && r != '♫' && !unicode.IsPunct(r) {
				return false
			}
		}
	}
	return true
}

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
	if words && text != "[BLANK_AUDIO]" && annotationsOnly(text) {
		return "", fmt.Errorf("%w (only sound annotations)", ErrNoSpeech)
	}
	if !words || text == "[BLANK_AUDIO]" {
		return "", ErrNoSpeech
	}
	return text, nil
}

// readable drops what a voice could take for phonemes or a command.
func readable(text string) string {
	return strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return r == '[' || r == ']' || unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}), " ")
}
