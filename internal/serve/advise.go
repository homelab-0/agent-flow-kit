package serve

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// AdviseRequest is the body of POST /v1/afk/advise: which of a CLI's own
// models a sub-agent should use for a piece of work.
type AdviseRequest struct {
	// CLI is the CLI the sub-agent runs in. A harness key may leave it
	// out (its own CLI) and may name no other.
	CLI string `json:"cli"`
	// Task is the kind of work (coding, review, ...); guessed from
	// Prompt when empty. Prefer is balanced, cheap or best.
	Task   string `json:"task"`
	Prefer string `json:"prefer"`
	// Prompt says what the sub-agent will do.
	Prompt string `json:"prompt"`
}

// AdviseBackend is a Backend that can also advise on a sub-agent's model.
// Advice runs nothing and spends no plan.
type AdviseBackend interface {
	Advise(ctx context.Context, k apikey.Key, req AdviseRequest) (*engine.Advice, *Outcome)
}

// adviseTimeout is the longest one piece of advice may take: it reads
// usage and benchmarks, and starts no CLI.
const adviseTimeout = time.Minute

// Advise answers from AFK's engine, the way afk advise does, with the
// key's folder as the project whose route rules apply.
func (b *CoreBackend) Advise(ctx context.Context, k apikey.Key, req AdviseRequest) (*engine.Advice, *Outcome) {
	a, err := b.Core.Advise(ctx, engine.RouteFlags{Harness: req.CLI, Task: req.Task, Prefer: req.Prefer, Repo: k.Dir}, req.Prompt)
	if err == nil {
		return a, nil
	}
	o := failure(500, KindUpstream, "%v", err)
	switch core.ExitCode(err) {
	case 2:
		o = failure(400, KindInvalid, "%v", err)
	case 3, 4:
		// The CLI isn't installed, or nothing on it can be scored now.
		o = failure(503, KindOverloaded, "%v", err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		o = failure(504, KindUpstream, "the advice took longer than %s", adviseTimeout)
	}
	return nil, &o
}

// advise is POST /v1/afk/advise. Its answer is afk-advice/1, the same
// document as afk advise --json and the pick_model tool.
func (s *Server) advise(w http.ResponseWriter, r *http.Request) {
	a := apiFor(r)
	started := s.now()
	k, deny := s.auth(r)
	if deny != nil {
		a.fail(w, *deny)
		s.log("-", "-", *deny, started)
		return
	}
	fail := func(o Outcome, cli string) {
		a.fail(w, o)
		s.log(k.Name, "advise:"+cli, o, started)
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil {
		var big *http.MaxBytesError
		o := failure(400, KindInvalid, "the request body could not be read")
		if errors.As(err, &big) {
			o = failure(413, KindTooLarge, "the request is larger than %d MiB", MaxBody>>20)
		}
		fail(o, "")
		return
	}
	var req AdviseRequest
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		fail(failure(400, KindInvalid, "the body is not an advice request: a JSON object with cli, task, prefer and prompt (%v)", err), "")
		return
	}
	req.CLI, req.Task, req.Prefer = strings.TrimSpace(req.CLI), strings.TrimSpace(req.Task), strings.TrimSpace(req.Prefer)
	req.Prompt = strings.TrimSpace(req.Prompt)
	if k.Kind != apikey.KindRouter {
		if req.CLI == "" {
			req.CLI = k.Harness
		}
		if req.CLI != k.Harness {
			fail(failure(403, KindPermission, "a harness key reaches %s only; ask about %s with a router key or a %s key", k.Harness, req.CLI, req.CLI), req.CLI)
			return
		}
	}
	switch {
	case req.CLI == "":
		fail(failure(400, KindInvalid, "name the CLI the sub-agent runs in: {\"cli\": \"claude\", \"prompt\": \"...\"}"), "")
		return
	case req.Prompt == "" && req.Task == "":
		fail(failure(400, KindInvalid, "say what the sub-agent will do (prompt) or the kind of work (task)"), req.CLI)
		return
	case len(req.Prompt) > MaxPrompt:
		fail(failure(413, KindTooLarge, "the prompt is %d KiB; advice takes at most %d KiB", len(req.Prompt)>>10, MaxPrompt>>10), req.CLI)
		return
	}
	ab, ok := s.Backend.(AdviseBackend)
	if !ok {
		fail(failure(404, KindNotFound, "this AFK can't advise"), req.CLI)
		return
	}
	// Advice starts no CLI and spends no plan, so it doesn't count
	// against the key's runs; it still waits its turn among them.
	release, denied := s.Limiter.AcquireRefundable(k)
	if denied != nil {
		fail(Outcome{Status: 429, Kind: KindRateLimit, RetryAfter: denied.RetryAfter,
			Error: denied.Error() + ". The limit is set on the key in AFK and can be raised or turned off there"}, req.CLI)
		return
	}
	defer release(true)
	ctx, cancel := context.WithTimeout(r.Context(), adviseTimeout)
	defer cancel()
	adv, o := ab.Advise(ctx, k, req)
	if o != nil {
		fail(*o, req.CLI)
		return
	}
	var done Outcome
	done.OK = true
	done.Route.Harness, done.Route.Model = adv.CLI, adv.Model
	writeJSON(w, 200, adv)
	s.log(k.Name, "advise:"+req.CLI, done, started)
}
