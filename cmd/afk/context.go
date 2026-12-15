package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
	"github.com/homelab-0/agent-flow-kit/internal/router"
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
		// Claude Code can report its own 1M default even when the
		// model it is running in Ollama has only 32K loaded.
		if r.IsLocal() && r.Engine == "ollama" {
			c.Window = ollamaWindow(r)
			c.Source = session.SourceClaudeStream
			if c.Window > 0 {
				c.Source = session.SourceClaudeStream + " and ollama /api/ps"
			}
		}
		cx = &c
	}
	return cx, log.Compactions, false
}

// ollamaWindow reads the running model after the turn so cold starts
// and changes in load settings are reflected in the rollover decision.
// No credentials, proxies, redirects or model-loading requests.
func ollamaWindow(r engine.Route) int {
	if r.Model == "" || !router.IsLoopbackURL(r.EngineURL) {
		return 0
	}
	client := &http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		Timeout:       400 * time.Millisecond,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	m, loaded, err := ollamaLoaded(context.Background(), localstore.Ollama{Base: r.EngineURL, Client: client}, r.Model)
	if err != nil || !loaded || m.Context <= 0 {
		return 0
	}
	return m.Context
}

// A stopped CLI may have no result and therefore no window. An Ollama
// model can reload with different settings even between adjacent turns.
func retainTurnWindow(r engine.Route, current, previous *session.Context, previousModel string) {
	if current == nil || current.Window > 0 || previous == nil || previous.Window <= 0 || (r.IsLocal() && r.Engine == "ollama") {
		return
	}
	if previous.Source == current.Source && r.Model != "" && r.Model == previousModel {
		current.Window = previous.Window
	}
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
