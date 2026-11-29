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
// each one.
type engineCache struct {
	mu      sync.Mutex
	at      time.Time
	engines []router.LocalEngine
}

const engineCacheFor = 30 * time.Second

func (b *CoreBackend) localEngines(ctx context.Context) ([]router.LocalEngine, error) {
	if b.LocalEngines != nil {
		return b.LocalEngines(ctx)
	}
	b.engines.mu.Lock()
	defer b.engines.mu.Unlock()
	if !b.engines.at.IsZero() && time.Since(b.engines.at) < engineCacheFor {
		return b.engines.engines, nil
	}
	p, err := b.Core.Probe(ctx)
	if err != nil {
		return nil, err
	}
	// An engine without the Anthropic Messages API can't run Claude Code,
	// but it can still make embeddings.
	all := append(append(append([]router.LocalEngine{}, p.Local...), p.LocalNoAPI...), p.LocalEmbed...)
	b.engines.engines, b.engines.at = all, time.Now()
	return all, nil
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
	for _, e := range engines {
		if !router.IsLoopbackURL(e.URL) {
			continue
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
	o := failure(404, KindNotFound, "no local engine here has %s (they have: %s)", name, strings.Join(have, ", "))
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
	t, fail := eb.EmbedTarget(r.Context(), k, model)
	if fail != nil {
		a.fail(w, *fail)
		s.log(k.Name, model, *fail, started)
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
	route := Outcome{}
	route.Route.Harness, route.Route.Model = "local", t.Model
	resp, err := embedClient.Do(up)
	if err != nil {
		o := failure(502, KindUpstream, "the local engine at %s didn't answer: %v", t.URL, err)
		o.Route = route.Route
		if ctx.Err() == context.DeadlineExceeded {
			o = failure(504, KindUpstream, "the local engine took longer than %s", embedTimeout)
		}
		a.fail(w, o)
		s.log(k.Name, model, o, started)
		return
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		o := failure(502, KindUpstream, "the local engine's answer could not be read: %v", err)
		a.fail(w, o)
		s.log(k.Name, model, o, started)
		return
	}
	var doc map[string]any
	if resp.StatusCode/100 != 2 || json.Unmarshal(got, &doc) != nil || doc == nil {
		status := resp.StatusCode
		if status/100 == 2 {
			status = 502
		}
		msg := engineError(got)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		o := failure(status, KindUpstream, "the local engine refused the call: %s", msg)
		if status == 404 || status == 400 || status == 422 {
			o.Kind = KindInvalid
		}
		a.fail(w, o)
		s.log(k.Name, model, o, started)
		return
	}
	// The caller sees the model by the name it asked for.
	doc["model"] = model
	w.Header().Set("X-AFK-Route", "local/"+t.Model)
	writeJSON(w, 200, doc)
	route.OK = true
	s.log(k.Name, model, route, started)
}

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
