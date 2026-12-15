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
	if s.RolloverAt > 0 && cv.ctx.Window > 0 && cv.growth > 0 && cv.growth >= cv.ctx.Window-cv.ctx.Used {
		return fmt.Sprintf("another turn growing by %s tokens like the last one could fill the window", tui.TokenText(cv.growth))
	}
	return ""
}

// A threshold below the startup cost should not loop forever, nor should
// it disable rollover for the entire session. Wait for growth of a tenth
// of the remaining window, or half a configured token budget.
func belowStartupMargin(s config.Settings, cv *conversation) bool {
	if cv.link <= 1 || cv.start == nil || cv.ctx == nil || cv.start.Window != cv.ctx.Window || rolloverDue(s, &conversation{ctx: cv.start}) == "" {
		return false
	}
	delta := cv.ctx.Used - cv.start.Used
	if s.RolloverTokens > 0 && delta >= max(1, s.RolloverTokens/2) {
		return false
	}
	if cv.ctx.Window <= 0 {
		return true
	}
	return delta < max(1, (cv.start.Window-cv.start.Used)/10) && (cv.growth == 0 || cv.growth < cv.ctx.Window-cv.ctx.Used)
}

// rollover writes the note that carries the conversation on in a fresh
// session of the same CLI, model and effort, and returns the handoff the
// next task goes with and the composer's notice. With summary the
// outgoing session is asked for one first; show prints the whole note
// (ask, /rollover), automatic transitions are quiet. A nil handoff means
// nothing was written, and the conversation stays as it is.
func (h *here) rollover(dec tui.Decision, conv *conversation, why string, summary, show bool) (*tui.Handoff, string) {
	theme := h.theme
	if conv == nil {
		return nil, "no conversation to roll over"
	}
	cli := conv.route.Harness
	if (conv.route.IsGateway() || conv.route.IsLocal()) && !conv.route.CanRestartEndpoint() {
		return nil, "No verified non-metered gateway or local route for handoff. Ask for a summary before /new."
	}
	automatic := !show && !h.overflow
	if !automatic && why != "" {
		lipgloss.Println(theme.NoteText(why + ": AFK carries the conversation on in a fresh " + cli + " session"))
	}
	sum := ""
	// Avoid adding another model turn to an almost full session.
	percent, known := conv.ctx.Percent()
	endpoint := conv.route.CanRestartEndpoint()
	if !endpoint && summary && (!known || percent < 85) {
		h.status.Report(progstat.Working, "asking "+cli+" for a summary")
		sum = h.summary(dec, conv, rolloverPrompt, automatic)
		h.status.Report(progstat.Done, "note written")
	}
	text, path, err := h.writeNote(conv, cli, sum, endpoint)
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
	} else if !automatic {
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
	ho := &tui.Handoff{Automatic: automatic, Reason: why, Original: text, To: cli, Path: path, Rollover: true, Model: conv.route.Model, Effort: effort, Link: link, FromRun: conv.last, Task: conv.task}
	if endpoint {
		origin := conv.route
		ho.Endpoint = &origin
	}
	if automatic {
		return ho, ""
	}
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
	if (conv.route.IsGateway() || conv.route.IsLocal()) && !conv.route.CanRestartEndpoint() {
		// Unknown or metered gateway costs never admit automatic handoff.
		if h.overflow || rolloverDue(s, conv) != "" {
			return nil, "No verified non-metered gateway or local route for handoff. Ask for a summary before /new.", nil, next, back, false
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
	if belowStartupMargin(s, conv) {
		if conv.turns > 1 {
			return nil, "", nil, next, back, false
		}
		// A fresh session already past the threshold on its first turn
		// would roll over again and again: the threshold is below what a
		// session starts with (its CLI's own instructions and tools).
		return nil, "The handoff threshold is below what a fresh session starts with. AFK will wait for more progress. Adjust it in /config.", nil, next, back, false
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

// contextPolicy describes configured triggers, never a promise that a
// provider will report usage in time.
func contextPolicy(s config.Settings, warnOnly bool) string {
	if !s.SessionFollow {
		return "Follow-ups are off. Each prompt starts a new conversation."
	}
	var limits []string
	if s.RolloverAt > 0 {
		limits = append(limits, fmt.Sprintf("%d%% of the window", s.RolloverAt))
	}
	if s.RolloverTokens > 0 {
		limits = append(limits, tui.TokenText(s.RolloverTokens)+" tokens")
	}
	if warnOnly {
		note := "No verified non-metered route for handoff. Ask for a summary before /new."
		if s.Rollover == "off" || len(limits) == 0 {
			return "No proactive warning is set. " + note
		}
		return "AFK warns at " + strings.Join(limits, " or ") + ". " + note
	}
	if s.Rollover == "off" {
		return "Automatic rollover is off. Use /rollover to continue from a note in a fresh session."
	}
	action := "AFK prepares a note for a fresh session automatically"
	if s.Rollover == "ask" {
		action = "AFK suggests /rollover to continue in a fresh session"
	}
	if len(limits) == 0 {
		return "No proactive rollover threshold is set. /rollover continues from a note."
	}
	return action + " when reported usage reaches " + strings.Join(limits, " or ") + "."
}
