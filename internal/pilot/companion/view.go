// Package companion prepares what a small ESC panel for Pilot displays: a
// View reduced to safe plain text and, on Linux, pictures of ESC. On Linux it
// can also run a separate panel process and report button presses. The panel
// has no authority to act. A bare afk pilot opens it on Sway and Hyprland.
package companion

import (
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// View is the panel's display data. All strings are plain text.
type View struct {
	// State is Ready, Starting, Listening, Hearing, Thinking, Speaking,
	// Working, Interrupted or Unavailable. Empty means Ready.
	State string `json:"state"`
	// Microphone names the selected source.
	Microphone string `json:"microphone"`
	// Scope is the consent text.
	Scope      string `json:"scope"`
	Transcript string `json:"transcript"`
	Detail     string `json:"detail"`
	Route      string `json:"route"`
	// Approval is the question to approve, empty when there is none. clean
	// spells out hidden characters and backslashes, and cuts long text.
	// ApprovalID identifies the question and is left out of the JSON.
	//
	// Pass the original text to FitsApproval first, and never take an empty
	// Approval as consent. Tie the decision to ApprovalID and the original
	// text, not the displayed one. Display it as plain text, left to right,
	// without trimming or joining spaces. Quotes are not escaped and don't
	// mark where the text ends. Text that is already quoted shows its
	// backslashes doubled. Lookalike letters are not marked.
	//
	// That is not enough for right-to-left letters: "1 \u05d0" and "\u05d0 1"
	// differ but have the same visual order. Nor is it for spaces at either
	// end, next to a line break or in a run, or for line breaks at either end
	// or in a run, which can all go unnoticed. A long run of line breaks can
	// also keep words out of view, even between two runs. Show such text in its
	// stored order as well before it can be approved, with a code for every line
	// break and every one of those spaces, the first of a run included. Only a
	// single space between words has no code: it can't be seen where a full line
	// wraps.
	ApprovalID int    `json:"-"`
	Approval   string `json:"approval"`
	// ConsentID offers Start, or Retry while State is Unavailable, for exactly
	// this State, Scope and Microphone. Zero offers nothing, and the button is
	// off. It is left out of the JSON. See offersStart for the views that can
	// offer it, and run for what the caller must do when it is pressed.
	ConsentID int `json:"-"`
	// Level is the microphone level, 0 to 1. clean zeroes it unless the
	// session is Active and not Muted.
	Level   float64 `json:"level"`
	Active  bool    `json:"active"`
	Muted   bool    `json:"muted"`
	Working bool    `json:"working"`
}

const (
	maxLine = 160
	maxText = 6000
	maxAsk  = 2000 // FitsApproval rejects a longer Approval
)

var states = map[string]bool{
	"Ready": true, "Starting": true, "Listening": true, "Hearing": true, "Thinking": true,
	"Speaking": true, "Working": true, "Interrupted": true, "Unavailable": true,
}

// clean makes a view safe to display: known state, bounded plain text with
// no controls or direction overrides, and a finite level. Call it once, on the
// original view: a second call would double an approval's backslashes again.
func (v View) clean() View {
	if v.State == "" {
		v.State = "Ready"
	}
	if !states[v.State] {
		v.State = "Unavailable"
	}
	v.Microphone = plain(v.Microphone, maxLine, false)
	v.Route = plain(v.Route, maxLine, false)
	v.Scope = plain(v.Scope, maxText, true)
	v.Transcript = plain(v.Transcript, maxText, true)
	v.Detail = plain(v.Detail, maxText, true)
	v.Approval = cut(reveal(v.Approval), maxAsk)
	if strings.TrimSpace(v.Approval) == "" {
		v.Approval = "" // nothing to ask
	}
	if math.IsNaN(v.Level) || v.Level < 0 || !v.Active || v.Muted {
		v.Level = 0
	}
	v.Level = min(v.Level, 1)
	return v
}

// hidden reports control, formatting, blank and undecodable characters, which
// an approval would otherwise hide. Spaces and line breaks are shown as they are.
func hidden(r rune) bool {
	return r != '\n' && r != ' ' && (r == utf8.RuneError || !unicode.IsGraphic(r) || unicode.In(r, unicode.Variation_Selector, unicode.Zs) ||
		strings.ContainsRune("\u034f\u115f\u1160\u17b4\u17b5\u2800\u2d7f\u3164\uffa0\ufffc\U0001107f\U00013440\U00013441\U00013442\U00016fe4\U0001d159", r))
}

// reveal spells out hidden characters. It doubles a literal backslash, so
// different valid texts never give the same result.
func reveal(s string) string {
	var out strings.Builder
	for _, r := range s {
		if r == '\\' || hidden(r) {
			q := strconv.QuoteRuneToASCII(r)
			out.WriteString(q[1 : len(q)-1])
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// cut bounds s to limit runes, marking any cut with an ellipsis.
func cut(s string, limit int) string {
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}

// plain drops controls and formatting characters, cuts s to limit and trims it.
func plain(s string, limit int, lines bool) string {
	var out strings.Builder
	for _, r := range strings.ReplaceAll(s, "\r\n", "\n") {
		switch {
		case r == '\n' && lines:
		case unicode.IsSpace(r):
			r = ' '
		case r == '\u200c' || r == '\u200d': // needed by some scripts and emoji
		case r == utf8.RuneError, unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co):
			continue
		}
		out.WriteRune(r)
	}
	return strings.TrimSpace(cut(out.String(), limit))
}

// offersStart reports whether Start, or Retry, can be accepted for v. There must
// be a consent ID that the panel can hold, terms that are shown whole and
// exactly as they are, and nothing else going on: no session, no browser work
// and no question, not even a blank one. Only Unavailable can do without a
// microphone, and then Retry may do no more than look for one.
func (v View) offersStart() bool {
	switch v.State {
	case "", "Ready":
		if v.Microphone == "" {
			return false
		}
	case "Unavailable":
	default:
		return false
	}
	return v.ConsentID > 0 && v.ConsentID <= math.MaxInt32 && !v.Active && !v.Working && v.Approval == "" &&
		legible(v.Scope, maxText, true) && (v.Microphone == "" || legible(v.Microphone, maxLine, false))
}

// legible reports whether plain keeps s as it is and there is something to see.
// It refuses hidden characters, except those that join or style their neighbors.
func legible(s string, limit int, lines bool) bool {
	visible := false
	for _, r := range s {
		switch {
		case r == ' ' || r == '\n' || r == '\u200c' || r == '\u200d' || unicode.Is(unicode.Variation_Selector, r):
		case hidden(r):
			return false
		default:
			visible = true
		}
	}
	return visible && plain(s, limit, lines) == s
}

// FitsApproval reports whether text can be shown whole and exactly as an
// Approval, counting hidden characters and backslashes as they are spelled out.
// It refuses invalid UTF-8, whose bytes would all look alike, and text with
// nothing but spaces, line breaks and hidden characters. Empty text fits
// because a View without a question is valid, not because it can be approved.
func FitsApproval(text string) bool {
	visible := func(r rune) bool { return r != ' ' && r != '\n' && !hidden(r) }
	return text == "" || utf8.ValidString(text) && strings.ContainsFunc(text, visible) &&
		utf8.RuneCountInString(reveal(text)) <= maxAsk
}
