package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// Embeddings. No agent CLI makes them, so a subscription can't answer an
// embeddings call. afk serve passes one on, unchanged but for the model
// name, to a local engine on this machine (Ollama, LM Studio, llama.cpp,
// vLLM, ...) that has the model. The caller names it local/<model>, the
// model as the engine lists it. Only a router key may: a harness key
// reaches its one CLI and nothing else.

// LocalPrefix is how a caller names a model on a local engine.
const LocalPrefix = "local/"

// EmbedTarget is the engine an embeddings call goes to.
type EmbedTarget struct {
	Engine string // ollama, lmstudio, ... or ""
	URL    string // the engine's base address, on this machine
	Model  string // the model as the engine names it
}

// EmbedBackend is a Backend that can also find a local engine for an
// embeddings call.
type EmbedBackend interface {
	EmbedTarget(ctx context.Context, k apikey.Key, model string) (EmbedTarget, *Outcome)
}

// embedTimeout is the longest an engine may take over one embeddings call.
const embedTimeout = 2 * time.Minute

// engineCache keeps the local engines found for a short while, so a run
// of embeddings calls (indexing a folder) doesn't probe the machine for
// each one. One probe runs at a time; a caller waiting on it can give up.
type engineCache struct {
	mu      sync.Mutex
	at      time.Time
	ttl     time.Duration
	engines []router.LocalEngine
	running chan struct{} // closed when the probe that is running ends
}

const (
	engineCacheFor = 30 * time.Second
	// An empty answer is kept only briefly: an engine that is starting
	// up should be found soon after.
	engineCacheEmpty = 3 * time.Second
)

// probeEngines runs the one probe and lets the callers waiting on it go,
// whatever happens to it.
func (b *CoreBackend) probeEngines(ctx context.Context, done chan struct{}) (engines []router.LocalEngine, err error) {
	c := &b.engines
	defer func() {
		c.mu.Lock()
		if err == nil {
			c.engines, c.at, c.ttl = engines, time.Now(), engineCacheFor
			if len(engines) == 0 {
				c.ttl = engineCacheEmpty
			}
		}
		c.running = nil
		close(done)
		c.mu.Unlock()
	}()
	// The probe is the server's, not this caller's: a caller that hangs
	// up doesn't cut it short for the others. It has its own time limit.
	return b.Core.LocalEngines(context.WithoutCancel(ctx))
}

func (b *CoreBackend) localEngines(ctx context.Context) ([]router.LocalEngine, error) {
	if b.LocalEngines != nil {
		return b.LocalEngines(ctx)
	}
	c := &b.engines
	for {
		c.mu.Lock()
		if !c.at.IsZero() && time.Since(c.at) < c.ttl {
			e := c.engines
			c.mu.Unlock()
			return e, nil
		}
		if c.running == nil {
			done := make(chan struct{})
			c.running = done
			c.mu.Unlock()
			return b.probeEngines(ctx, done)
		}
		wait := c.running
		c.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// EmbedTarget finds the local engine that has the model the call names.
func (b *CoreBackend) EmbedTarget(ctx context.Context, k apikey.Key, model string) (EmbedTarget, *Outcome) {
	if k.Kind != apikey.KindRouter {
		o := failure(403, KindPermission, "a harness key reaches %s only; send embeddings calls with a router key (afk keys add <name>)", k.Harness)
		return EmbedTarget{}, &o
	}
	name, ok := strings.CutPrefix(model, LocalPrefix)
	if !ok || name == "" {
		o := failure(404, KindNotFound, "embeddings come from a local engine on this machine: name the model local/<model>, as the engine lists it (not %q)", model)
		return EmbedTarget{}, &o
	}
	engines, err := b.localEngines(ctx)
	if err != nil {
		o := failure(500, KindUpstream, "AFK couldn't look for local engines: %v", err)
		return EmbedTarget{}, &o
	}
	var have []string
	chat := ""
	for _, e := range engines {
		if !router.IsLoopbackURL(e.URL) {
			continue
		}
		for _, m := range e.Models {
			if m == name || (!strings.Contains(name, ":") && m == name+":latest") {
				chat = e.Engine
			}
		}
		for _, m := range e.Embedding {
			// Ollama tags a model it pulled without one as :latest.
			if m == name || (!strings.Contains(name, ":") && m == name+":latest") {
				return EmbedTarget{Engine: e.Engine, URL: strings.TrimRight(e.URL, "/"), Model: m}, nil
			}
			have = append(have, LocalPrefix+m)
		}
	}
	if len(engines) == 0 {
		o := failure(503, KindOverloaded, "no local engine is running on this machine (Ollama, LM Studio, llama.cpp, vLLM, ...), so there is nothing to make embeddings with")
		o.RetryAfter = time.Minute
		return EmbedTarget{}, &o
	}
	sort.Strings(have)
	list := strings.Join(have, ", ")
	if list == "" {
		list = "none"
	}
	if chat != "" {
		o := failure(404, KindNotFound, "%s on %s is a chat model, not one that makes embeddings (embedding models here: %s)", name, chat, list)
		return EmbedTarget{}, &o
	}
	o := failure(404, KindNotFound, "no local engine here has %s (embedding models here: %s)", name, list)
	return EmbedTarget{}, &o
}

// embeddings is POST /v1/embeddings, OpenAI's format.
func (s *Server) embeddings(w http.ResponseWriter, r *http.Request) {
	a := openAI{}
	started := s.now()
	k, deny := s.auth(r)
	if deny != nil {
		a.fail(w, *deny)
		s.log("-", "-", *deny, started)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil {
		var big *http.MaxBytesError
		o := failure(400, KindInvalid, "the request body could not be read")
		if errors.As(err, &big) {
			o = failure(413, KindTooLarge, "the request is larger than %d MiB", MaxBody>>20)
		}
		a.fail(w, o)
		s.log(k.Name, "-", o, started)
		return
	}
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil || req == nil {
		o := failure(400, KindInvalid, "the body is not a JSON object")
		a.fail(w, o)
		s.log(k.Name, "-", o, started)
		return
	}
	model, _ := req["model"].(string)
	if _, ok := req["input"]; !ok || model == "" {
		o := failure(400, KindInvalid, "an embeddings call needs model and input")
		a.fail(w, o)
		s.log(k.Name, model, o, started)
		return
	}
	eb, ok := s.Backend.(EmbedBackend)
	if !ok {
		o := failure(404, KindNotFound, "this AFK can't pass embeddings on")
		a.fail(w, o)
		s.log(k.Name, model, o, started)
		return
	}
	// A call that can't go anywhere is refused before it counts against
	// the key's limits.
	if k.Kind != apikey.KindRouter {
		o := failure(403, KindPermission, "a harness key reaches %s only; send embeddings calls with a router key (afk keys add <name>)", k.Harness)
		a.fail(w, o)
		s.log(k.Name, model, o, started)
		return
	}
	if name, ok := strings.CutPrefix(model, LocalPrefix); !ok || name == "" {
		o := failure(404, KindNotFound, "embeddings come from a local engine on this machine: name the model local/<model>, as the engine lists it (not %q)", model)
		a.fail(w, o)
		s.log(k.Name, model, o, started)
		return
	}
	release, denied := s.Limiter.Acquire(k)
	if denied != nil {
		o := Outcome{Status: 429, Kind: KindRateLimit, RetryAfter: denied.RetryAfter,
			Error: denied.Error() + ". The limit is set on the key in AFK and can be raised or turned off there"}
		a.fail(w, o)
		s.log(k.Name, model, o, started)
		return
	}
	defer release()
	t, fail := eb.EmbedTarget(r.Context(), k, model)
	if fail != nil {
		a.fail(w, *fail)
		s.log(k.Name, model, *fail, started)
		return
	}

	req["model"] = t.Model
	out, _ := json.Marshal(req)
	ctx, cancel := context.WithTimeout(r.Context(), embedTimeout)
	defer cancel()
	up, err := http.NewRequestWithContext(ctx, "POST", t.URL+"/v1/embeddings", bytes.NewReader(out))
	if err != nil {
		o := failure(500, KindUpstream, "the call to the engine could not be made: %v", err)
		a.fail(w, o)
		s.log(k.Name, model, o, started)
		return
	}
	up.Header.Set("Content-Type", "application/json")
	var route Outcome
	route.Route.Harness, route.Route.Model = "local", t.Model
	fail502 := func(format string, args ...any) {
		o := failure(502, KindUpstream, format, args...)
		o.Route = route.Route
		a.fail(w, o)
		s.log(k.Name, model, o, started)
	}
	resp, err := embedClient.Do(up)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			o := failure(504, KindUpstream, "the local engine took longer than %s", embedTimeout)
			o.Route = route.Route
			a.fail(w, o)
			s.log(k.Name, model, o, started)
			return
		}
		fail502("the local engine at %s didn't answer: %v", t.URL, err)
		return
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(io.LimitReader(resp.Body, maxEmbedAnswer+1))
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			o := failure(504, KindUpstream, "the local engine took longer than %s", embedTimeout)
			o.Route = route.Route
			a.fail(w, o)
			s.log(k.Name, model, o, started)
			return
		}
		fail502("the local engine's answer could not be read: %v", err)
		return
	}
	if len(got) > maxEmbedAnswer {
		fail502("the local engine's answer is larger than %d MiB; send fewer inputs in one call", maxEmbedAnswer>>20)
		return
	}
	if resp.StatusCode/100 != 2 {
		msg := engineError(got)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		// The engine's own status says what went wrong with the call
		// only for a 4xx about the call itself. Its sign-in, its limits
		// and everything else are the engine's trouble, not the key's.
		o := failure(502, KindUpstream, "the local engine refused the call (%d): %s", resp.StatusCode, msg)
		switch resp.StatusCode {
		case 400, 404, 422:
			o.Status, o.Kind = resp.StatusCode, KindInvalid
		case 413:
			o.Status, o.Kind = 413, KindTooLarge
		case 408, 504:
			o.Status = 504
		case 429, 503:
			o.Status, o.Kind, o.RetryAfter = 503, KindOverloaded, 10*time.Second
		}
		o.Route = route.Route
		a.fail(w, o)
		s.log(k.Name, model, o, started)
		return
	}
	// Only the model name is changed; the vectors pass through as the
	// engine wrote them, never decoded.
	var doc map[string]json.RawMessage
	if json.Unmarshal(got, &doc) != nil || doc == nil {
		fail502("the local engine's answer is not a JSON object")
		return
	}
	if _, ok := doc["data"]; !ok {
		msg := engineError(got)
		if msg == "" {
			msg = "it has no data"
		}
		fail502("the local engine gave no embeddings: %s", msg)
		return
	}
	doc["model"], _ = json.Marshal(model)
	w.Header().Set("X-AFK-Route", "local/"+t.Model)
	writeJSON(w, 200, doc)
	route.OK = true
	s.log(k.Name, model, route, started)
}

// maxEmbedAnswer is the largest answer an engine may give one call. The
// answer is held about twice over while it is passed on.
const maxEmbedAnswer = 128 << 20

// embedClient talks only to engines on this machine; it follows no
// redirect, so a call can't be sent anywhere else.
var embedClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// engineError is the message in an engine's error document, cut short.
func engineError(b []byte) string {
	var e struct {
		Error any `json:"error"`
	}
	if json.Unmarshal(b, &e) != nil {
		return ""
	}
	switch v := e.Error.(type) {
	case string:
		return cutText(v, 300)
	case map[string]any:
		if m, ok := v["message"].(string); ok {
			return cutText(m, 300)
		}
	}
	return ""
}
