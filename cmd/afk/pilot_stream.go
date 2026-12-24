package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/pilot"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

// Only the current utterance ranks routes, both here and at launch. The
// provider gets the full prompt the person reviewed, including history.
func pilotConversationReview(ctx context.Context, parent *core.Core, current, prompt string, local bool, emit func(string)) (pilot.Offer, error) {
	if err := ctx.Err(); err != nil {
		return pilot.Offer{}, err
	}
	var used atomic.Bool
	review := pilotReviewWith(parent, "", func(ctx context.Context, c *core.Core, flags engine.RouteFlags, current string, pick engine.Route) (string, error) {
		// One approval covers one attempt, even if launch fails or is cancelled.
		if used.Swap(true) {
			return "", errors.New("This offer was already used. Review again before sending.")
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		answer, err := pilotRunTurn(ctx, c, flags, current, prompt, pick, emit)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return answer, err
	})
	offer, err := review(ctx, current, local)
	if err := ctx.Err(); err != nil {
		return pilot.Offer{}, err
	}
	return offer, err
}

// BeforeAttempt permits only the reviewed launch. Core drains Line before
// Print returns, so synchronous delivery also finishes before Run returns.
func pilotAnswerLines(ctx context.Context, pick engine.Route, emit func(string)) func(engine.Route, []byte) {
	if emit == nil {
		return nil
	}
	man, ok := harness.ManifestFor(pick.Harness)
	if !ok {
		return nil
	}
	dec := session.NewDecoder(man.Stream.Format).PiecesOnly()
	if !dec.Knows() {
		return nil
	}
	var mu sync.Mutex
	var turn session.AnswerTurn
	return func(_ engine.Route, line []byte) {
		mu.Lock()
		defer mu.Unlock()
		if ctx.Err() != nil || !turn.Accept(pick.Harness, line) {
			return
		}
		for _, ev := range dec.Line(line) {
			if ev.Kind == session.Text && ev.Text != "" && ctx.Err() == nil {
				emit(ev.Text)
			}
		}
	}
}
