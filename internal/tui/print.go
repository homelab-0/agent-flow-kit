package tui

import (
	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// Styled strings for the lines afk prints straight to scrollback around
// the session.

// WithTranscript supplies the image writer for one-off scrollback lines.
func (t Theme) WithTranscript(o *Overlay) Theme {
	t.transcript = o
	return t
}

// LaunchText is the receipt line printed as the CLI starts.
func (t Theme) LaunchText(r engine.Route, where, id string, yolo bool, width int) string {
	return t.transcript.stamp(t.LaunchLine(r, where, id, yolo, width).render())
}

// SessionRuleText is the rule printed just before the CLI takes over.
func (t Theme) SessionRuleText(r engine.Route) string {
	return t.transcript.stamp(t.SessionRule(r).render())
}

// EndRuleText is the rule printed when the CLI is done.
func (t Theme) EndRuleText() string { return t.EndRule().render() }

// ReceiptPlain is the receipt line without colour (plain output).
func ReceiptPlain(r Receipt) string {
	return ansi.Strip(NewTheme(true).ReceiptLine(r).render())
}

// RatingPlain is the rating prompt without colour.
func RatingPlain() string { return ansi.Strip(NewTheme(true).ratingLine().render()) }
