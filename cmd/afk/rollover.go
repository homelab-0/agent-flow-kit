package main

import (
	"fmt"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/hooks"
	"github.com/homelab-0/agent-flow-kit/internal/progstat"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// rolloverPrompt is what the outgoing session is asked for when AFK rolls
// a conversation over to a fresh session of the same CLI.
const rolloverPrompt = "This session is close to its context limit, so a fresh session will carry on from what you write now. In a few short paragraphs, write what it needs: the goal, what was decided and why, what was changed and where, the state the work is in now, what is left to do, and the next step. Change no files."

// rolloverDue says why the conversation's session should roll over now,
// by the CLI's own figures and session.rollover_at or
// session.rollover_tokens; "" when it shouldn't, or the CLI reported
// nothing to measure.
func rolloverDue(s config.Settings, cv *conversation) string {
	if cv == nil || cv.ctx == nil || s.Rollover == "off" {
		return ""
	}
	if p, ok := cv.ctx.Percent(); ok && s.RolloverAt > 0 && p >= s.RolloverAt {
		return fmt.Sprintf("%s's session is at %s of %s (%d%%), past session.rollover_at (%d%%)", cv.route.Harness, tui.TokenText(cv.ctx.Used), tui.TokenText(cv.ctx.Window), p, s.RolloverAt)
	}
	if s.RolloverTokens > 0 && cv.ctx.Used >= s.RolloverTokens {
		return fmt.Sprintf("%s's session is at %s tokens, past session.rollover_tokens (%s)", cv.route.Harness, tui.TokenText(cv.ctx.Used), tui.TokenText(s.RolloverTokens))
	}
	return ""
}

// rollover writes the note that carries the conversation on in a fresh
// session of the same CLI, model and effort, and returns the handoff the
// next task goes with and the composer's notice. With summary the
// outgoing session is asked for one first; show prints the whole note
// (ask, /rollover), else one line says where it is. A nil handoff means
// nothing was written, and the conversation stays as it is.
func (h *here) rollover(dec tui.Decision, conv *conversation, why string, summary, show bool) (*tui.Handoff, string) {
	theme := h.theme
	if conv == nil {
		return nil, "no conversation to roll over"
	}
	cli := conv.route.Harness
	if why != "" {
		lipgloss.Println(theme.NoteText(why + ": AFK carries the conversation on in a fresh " + cli + " session"))
	}
	sum := ""
	if summary {
		h.status.Report(progstat.Working, "asking "+cli+" for a summary")
		sum = h.summary(dec, conv, rolloverPrompt)
		h.status.Report(progstat.Done, "note written")
	}
	text, path, err := h.writeNote(conv, cli, sum)
	if err != nil {
		lipgloss.Println(theme.WarnText("the note was not written: " + err.Error() + "; the conversation stays in its session"))
		return nil, "the conversation stays in its session"
	}
	if show {
		lipgloss.Println(theme.NoteText("note for the fresh " + cli + " session, from what passed through AFK (" + path + "):"))
		lipgloss.Println(theme.EndRuleText())
		fmt.Println(strings.TrimRight(text, "\n"))
		lipgloss.Println(theme.EndRuleText())
		fmt.Println()
	} else {
		lipgloss.Println(theme.NoteText("the note is " + path))
	}
	dir, _ := os.Getwd()
	h.c.Fire(hooks.Event{Event: "conversation.switch", Where: "here", CLI: cli, Dir: dir,
		From: &hooks.Route{CLI: cli, Model: conv.route.Model},
		Text: "the conversation rolls over to a fresh " + cli + " session"})
	link := max(conv.link, 1) + 1
	// Only the efforts a task can be pinned to go with it; past high the
	// router picks again.
	effort := conv.route.Effort
	if effort != "low" && effort != "medium" && effort != "high" {
		effort = ""
	}
	ho := &tui.Handoff{To: cli, Path: path, Rollover: true, Model: conv.route.Model, Effort: effort, Link: link, FromRun: conv.last, Task: conv.task}
	return ho, "the next task starts a fresh " + cli + " session after the note: edit " + path + " first if you like, or /new to drop it"
}

// sessionSettings are the settings the session.* keys come from; ones
// that can't be read give the defaults.
func sessionSettings(c interface {
	LoadSettings(string) (config.Settings, error)
}, repo string) config.Settings {
	s, err := c.LoadSettings(repo)
	if err != nil {
		return config.Settings{Rollover: "auto", RolloverAt: config.DefaultRolloverAt, RolloverSummary: true, SessionFollow: true, RunTitles: true, SessionNoCompact: true}
	}
	return s
}

// afterTurn is what follows a turn run here, by the session.* settings.
// A follow-up its CLI refused because the session is full rolls over to a
// fresh session, which takes the refused prompt (draft) after a note; no
// summary can be asked of a full session. A conversation whose session
// has passed session.rollover_at or session.rollover_tokens rolls over
// now (auto), and the next task starts the fresh session; with ask the
// composer only says so. rolled is whether a note was written: pend is
// then the note still waiting for a task (nil once a task took it), r,
// conv and draft what the retried turn left. notice is for the composer.
func (h *here) afterTurn(dec tui.Decision, conv *conversation, draft string, pend *tui.Handoff, s config.Settings) (waiting *tui.Handoff, notice string, r *ranHere, next *conversation, back string, rolled bool) {
	next, back = conv, draft
	if conv == nil || pend != nil || s.Rollover == "off" {
		return nil, "", nil, next, back, false
	}
	if conv.route.IsGateway() || conv.route.IsLocal() {
		// A fresh session must start on the same gateway or engine, and
		// a pinned model may be served elsewhere too: not yet.
		if h.overflow || rolloverDue(s, conv) != "" {
			return nil, "AFK can't roll a gateway or local conversation over to a fresh session yet: /new starts one", nil, next, back, false
		}
		return nil, "", nil, next, back, false
	}
	if h.overflow && draft != "" && s.Rollover == "ask" {
		return nil, conv.route.Harness + "'s session is full: /rollover carries the conversation on in a fresh session, then send the task again", nil, next, back, false
	}
	if h.overflow && draft != "" {
		ho, note := h.rollover(dec, conv, conv.route.Harness+"'s session is full", false, false)
		if ho == nil {
			return nil, note, nil, next, back, false
		}
		ho.PinHarness, ho.PinModel = dec.Flags.Harness, dec.Flags.Model
		h.handoff = ho
		again := dec
		again.Prompt = draft
		r, next, back = h.run(again, conv)
		if h.handoff != nil {
			// The fresh session didn't take it: the note waits for the
			// task, as after /switch.
			return ho, note, r, next, back, true
		}
		return nil, "", r, next, back, true
	}
	why := rolloverDue(s, conv)
	if why == "" || !h.answered {
		// A turn you stopped, or one that failed, is no time to ask the
		// session for more.
		return nil, "", nil, next, back, false
	}
	if conv.link > 1 && rolloverDue(s, &conversation{route: conv.route, ctx: conv.start}) != "" {
		// A fresh session already past the threshold on its first turn
		// would roll over again and again: the threshold is below what a
		// session starts with (its CLI's own instructions and tools).
		return nil, why + ", and it was past it on its first turn: session.rollover_at is below what a fresh session starts with, so AFK keeps this one (raise it on the Config tab)", nil, next, back, false
	}
	if s.Rollover == "ask" {
		return nil, why + ": /rollover carries the conversation on in a fresh session, from a note", nil, next, back, false
	}
	ho, note := h.rollover(dec, conv, why, s.RolloverSummary, false)
	if ho == nil {
		return nil, note, nil, next, back, false
	}
	ho.PinHarness, ho.PinModel = dec.Flags.Harness, dec.Flags.Model
	return ho, note, nil, next, back, true
}
