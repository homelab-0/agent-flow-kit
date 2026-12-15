package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/failsig"
	"github.com/homelab-0/agent-flow-kit/internal/gitstat"
	"github.com/homelab-0/agent-flow-kit/internal/handoff"
	"github.com/homelab-0/agent-flow-kit/internal/hooks"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// summaryPrompt is what /switch --summary asks the outgoing CLI.
const summaryPrompt = "Another assistant is taking over this conversation. In a few short paragraphs, write what it needs to carry on: the goal, what was decided and why, what was changed, and what is left to do. Change no files."

// summaryTimeout bounds the turn /switch --summary spends on the summary.
const summaryTimeout = 5 * time.Minute

// switchTo writes the handoff note for /switch: the conversation conv
// moves to dec.Switch. It prints the note and returns the handoff the
// next task goes with, and the composer's notice. A nil handoff means
// nothing was written; the notice says why, and the conversation stays.
func (h *here) switchTo(dec tui.Decision, conv *conversation) (*tui.Handoff, string) {
	to, theme := dec.Switch, h.theme
	if conv == nil {
		return nil, "no conversation to move: /harness " + to + " sends the next task there"
	}
	if installed := h.c.InstalledRoutable(); !slices.Contains(installed, to) {
		return nil, fmt.Sprintf("%s (found: %s); the conversation stays with %s", h.c.NotRoutableReason(to), strings.Join(installed, ","), conv.route.Harness)
	}
	sum := ""
	if dec.SwitchSummary {
		sum = h.summary(dec, conv, summaryPrompt, false)
	}
	text, path, err := h.writeNote(conv, to, sum, false)
	if err != nil {
		lipgloss.Println(theme.WarnText("the handoff note was not written: " + err.Error()))
		return nil, "the conversation stays with " + conv.route.Harness
	}
	lipgloss.Println(theme.NoteText("handoff note for " + to + ", from what passed through AFK (" + path + "):"))
	lipgloss.Println(theme.EndRuleText())
	fmt.Println(strings.TrimRight(text, "\n"))
	lipgloss.Println(theme.EndRuleText())
	fmt.Println()
	dir, _ := os.Getwd()
	ev := hooks.Event{Event: "conversation.switch", Where: "here", CLI: to, Dir: dir,
		From: &hooks.Route{CLI: conv.route.Harness, Model: conv.route.Model},
		Text: "the conversation moves from " + tui.RouteLabel(conv.route) + " to " + to}
	h.c.Fire(ev)
	return &tui.Handoff{To: to, Path: path, FromRun: conv.last, Task: conv.task}, "the next task goes to " + to + " after this note: edit " + path + " first if you like, or /new to drop it"
}

// writeNote writes the handoff note that carries conv on to the CLI to,
// with the outgoing CLI's summary when there is one, and returns its text
// and where it was written.
func (h *here) writeNote(conv *conversation, to, summary string, endpoint bool) (text, path string, err error) {
	note := handoff.Note{Goal: conv.goal, From: tui.RouteLabel(conv.route), To: to, Turns: conv.log, Earlier: conv.earlier, Summary: summary}
	note.Dir, _ = os.Getwd()
	note.Files, note.FilesKnown = conv.base.ChangedFiles()
	if note.FilesKnown && !endpoint {
		note.Diff, note.DiffCut = conv.base.Diff(note.Files, handoff.MaxDiff)
	}
	if endpoint {
		text = note.EndpointText()
	} else {
		text = note.Text()
	}
	home, herr := os.UserHomeDir()
	dir := handoff.Dir(home, os.Getenv)
	if !filepath.IsAbs(dir) {
		// Never a folder relative to here: the note would land in the
		// repository.
		if herr == nil {
			herr = errors.New("no absolute state folder")
		}
		return "", "", errors.New("no home folder to keep it in (" + herr.Error() + ")")
	}
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	id := time.Now().UTC().Format("20060102T150405Z") + "-" + conv.route.Harness + "-to-" + to + "-" + hex.EncodeToString(rnd[:])
	path, err = handoff.Write(dir, id, text)
	return text, path, err
}

// summary asks the outgoing CLI for a summary of the conversation, one
// more turn on its session. "" when it gave none; the note is made
// without it.
func (h *here) summary(dec tui.Decision, conv *conversation, prompt string, quiet bool) string {
	if !quiet {
		lipgloss.Println(h.theme.NoteText("asking " + conv.route.Harness + " for a summary first (one more turn there, billed as the conversation is; ctrl+c skips it)"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, summaryTimeout)
	defer cancel()
	res, err := h.c.Print(ctx, core.PrintRequest{Where: "switch",
		Flags:    engine.RouteFlags{Repo: dec.Flags.Repo, Perm: "read-only"},
		Prompt:   prompt,
		Pass:     h.pass,
		Continue: &core.Conversation{Route: conv.route, Session: conv.session},
	}, func(line string) {
		// What the turn costs, if not the plan, is said before it runs.
		lipgloss.Println(h.theme.NoteText(strings.TrimPrefix(line, "afk: ")))
	})
	switch {
	case err != nil:
		lipgloss.Println(h.theme.WarnText("no summary: " + strings.TrimSpace(err.Error()) + "; the note is made without one"))
	case !res.OK:
		why := strings.TrimSpace(tui.CleanOutput(res.Error))
		if why == "" {
			why = "the CLI gave no answer"
		}
		lipgloss.Println(h.theme.WarnText("no summary: " + cutLine(why, 200) + "; the note is made without one"))
	default:
		return tui.CleanOutput(res.Output)
	}
	return ""
}

// switchOffer is the line said when a follow-up failed on a limit: the
// conversation can move to another CLI with /switch. route.failover
// decides whether AFK offers it: none never does, and same-pool doesn't
// either, since another CLI draws on another plan.
func (h *here) switchOffer(repo string, follow *conversation, errText string) string {
	if follow == nil || !failsig.Quota(errText) {
		return ""
	}
	if s, err := h.c.LoadSettings(repoOr(repo, h.c.Cwd)); err == nil && s.Failover != "any" {
		return ""
	}
	var others []string
	for _, name := range h.c.InstalledRoutable() {
		if name != follow.route.Harness {
			others = append(others, name)
		}
	}
	if len(others) == 0 {
		return ""
	}
	line := follow.route.Harness + " hit a limit. /switch " + others[0] + " carries this conversation on there, from a handoff note AFK writes from it (no model is asked) and shows you first"
	if len(others) > 1 {
		line += "; or /switch " + strings.Join(others[1:], ", ")
	}
	return line
}

func repoOr(repo, cwd string) string {
	if repo == "" {
		return cwd
	}
	return repo
}

func cutLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return gitstat.TrimPartialRune(s[:n]) + "…"
	}
	return s
}

// switchPins moves the pins in f for a conversation that /switch is
// taking to the CLI to: a pin to another CLI, or a model alone, would take
// the next task away from the conversation the note starts. It returns
// what the notice adds about it.
func switchPins(f *engine.RouteFlags, to string) string {
	switch {
	case f.Harness != "" && f.Harness != to:
		f.Harness, f.Model = to, ""
		return "; your /harness pin moves to " + to
	case f.Harness == "" && f.Model != "":
		f.Model = ""
		return "; your /model pin is lifted"
	}
	return ""
}
