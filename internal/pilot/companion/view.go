// Package companion prepares what a small ESC panel for Pilot displays: a
// View reduced to safe plain text and, on Linux, pictures of ESC. It opens
// no window, starts no process and holds no authority to act. No command
// uses it yet.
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
	// Approval is the question to approve, with hidden characters spelled
	// out by clean. Check FitsApproval first, since clean cuts longer text.
	// ApprovalID identifies the question and is left out of the JSON.
	ApprovalID int    `json:"-"`
	Approval   string `json:"approval"`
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
// no controls or direction overrides, and a finite level.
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
	v.Approval = plain(reveal(v.Approval), maxAsk, true)
	if math.IsNaN(v.Level) || v.Level < 0 || !v.Active || v.Muted {
		v.Level = 0
	}
	v.Level = min(v.Level, 1)
	return v
}

// reveal spells out control, formatting, blank and undecodable characters,
// which an approval would otherwise hide.
func reveal(s string) string {
	var out strings.Builder
	for _, r := range strings.ReplaceAll(s, "\r\n", "\n") {
		if r != '\n' && r != ' ' && (r == utf8.RuneError || !unicode.IsGraphic(r) || unicode.In(r, unicode.Variation_Selector, unicode.Zs) ||
			strings.ContainsRune("\u034f\u115f\u1160\u17b4\u17b5\u2800\u3164\uffa0", r)) {
			q := strconv.QuoteRuneToASCII(r)
			out.WriteString(q[1 : len(q)-1])
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// plain bounds s to limit runes, marking any cut with an ellipsis.
func plain(s string, limit int, lines bool) string {
	var out strings.Builder
	n := 0
	for _, r := range strings.ReplaceAll(s, "\r\n", "\n") {
		switch {
		case r == '\n' && lines:
		case unicode.IsSpace(r):
			r = ' '
		case r == '\u200c' || r == '\u200d': // needed by some scripts and emoji
		case r == utf8.RuneError, unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co):
			continue
		}
		if n == limit {
			out.WriteRune('…')
			break
		}
		out.WriteRune(r)
		n++
	}
	return strings.TrimSpace(out.String())
}

// FitsApproval reports whether text can be shown whole as an Approval, counting
// hidden characters as they are spelled out.
func FitsApproval(text string) bool { return utf8.RuneCountInString(reveal(text)) <= maxAsk }
