package main

import (
	"fmt"
	"os"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

// turnContext is how full a session's context window is after a turn, as
// its CLI reported it (nil when it reported nothing), and the compactions
// it reported: during the turn, from Claude Code's stream, or in the whole
// session so far (total), from Codex's own session file, which is the only
// place Codex reports either. Nothing here is estimated.
func turnContext(home string, getenv func(string) string, r engine.Route, sess string, log *session.Log) (cx *session.Context, comp int, total bool) {
	if r.Harness == "codex" && session.ValidID(sess) {
		if home == "" {
			h, err := os.UserHomeDir()
			if err != nil {
				return nil, 0, false
			}
			home = h
		}
		cx, comp, err := session.CodexContext(home, getenv, sess)
		if err != nil {
			return nil, 0, false
		}
		return cx, comp, true
	}
	if log.Context != nil {
		c := *log.Context
		cx = &c
	}
	return cx, log.Compactions, false
}

// recordContext is the run record's context: nil when the CLI reported
// none, and a window of null when it reported no window size.
func recordContext(cx *session.Context, compactions int) *runrec.Context {
	if cx == nil {
		return nil
	}
	rc := &runrec.Context{Used: cx.Used, Source: cx.Source, Compactions: compactions}
	if cx.Window > 0 {
		w := cx.Window
		rc.Window = &w
	}
	return rc
}

// compactedNote says a CLI compacted the session itself during the turn,
// which AFK tries to prevent.
func compactedNote(cli string, n int) string {
	what := cli + " compacted this session during the turn"
	if n > 1 {
		what = fmt.Sprintf("%s compacted this session %d× during the turn", cli, n)
	}
	return what + ": it summarised earlier turns, so details from them may be gone"
}

// reopened is the conversation once you have worked in its session in the
// CLI's own screen (/open). What AFK last read is no longer the session's
// state: Codex's session file says what it is now, and the compactions
// made in its screen become part of the count without being reported as
// a turn's. A CLI that reports only in a headless turn's stream (Claude
// Code) is unknown until the next turn.
func (cv *conversation) reopened(home string, getenv func(string) string) {
	cv.growth, cv.ctxModel = 0, "" // the vendor screen may have changed models
	if cv.route.Harness == "codex" {
		if cx, comp, err := session.CodexContext(home, getenv, cv.session); err == nil {
			cv.ctx, cv.compactions = cx, comp
			return
		}
	}
	cv.ctx = nil
}
