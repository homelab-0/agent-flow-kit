package router

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Gateway models: what a gateway can say about the models it lists, and
// what AFK makes of it. A gateway's model list gives names, and a name
// says little: "chatgpt-gpt-6-luna" may be a plan login, a pay-per-token
// API or a model on your own GPU. So each listed model gets, where the
// gateway reports them, the model behind the name (its identity) and its
// price, and you can set either yourself. Routing picks a gateway model
// only when both are known (see GatewayModels).

// ModelInfo is what a gateway reported about one model it lists. Every
// field is the gateway's own answer; AFK fills in nothing.
type ModelInfo struct {
	// Upstream is the model the gateway sends the name to, as it names
	// it: "deepseek/deepseek-v4.1-flash" (LiteLLM), "Qwen/Qwen3-4B" (a
	// vLLM server's weights).
	Upstream string `json:"upstream,omitempty"`
	// Provider is who serves it, as the gateway says ("deepseek",
	// "hosted_vllm", "chatgpt").
	Provider string `json:"provider,omitempty"`
	// Mode is what it does, when the gateway says: chat, embedding, ...
	Mode string `json:"mode,omitempty"`
	// InPerMTok and OutPerMTok are the price per million tokens the
	// gateway reports, in its currency (USD for LiteLLM and OpenRouter).
	InPerMTok  *float64 `json:"in_per_mtok,omitempty"`
	OutPerMTok *float64 `json:"out_per_mtok,omitempty"`
	// SelfHosted is set when the gateway says the model runs on an engine
	// of its own (vLLM, llama.cpp, Ollama), not a vendor's API.
	SelfHosted bool `json:"self_hosted,omitempty"`
	// Context is the context window in tokens, 0 unknown.
	Context int `json:"context,omitempty"`
	// Tools says whether it can call tools, nil unknown.
	Tools *bool `json:"tools,omitempty"`
	// Pictures says whether it takes pictures, nil unknown.
	Pictures *bool `json:"pictures,omitempty"`
	// Split is set when the name's deployments disagree (on the model,
	// its price or its host), so what a call costs depends on which one
	// it reaches; AnyPaid when one of them is priced above zero.
	Split   bool `json:"split,omitempty"`
	AnyPaid bool `json:"any_paid,omitempty"`
	// Source is where the answer came from ("LiteLLM /model/info").
	Source string `json:"source,omitempty"`
}

// GatewaySettings are your settings for the gateway in use
// ([gateway.<name>] in config.toml).
type GatewaySettings struct {
	// Name is the gateway's name in config.toml ("" for one set only by
	// AFK_GATEWAY_URL).
	Name string
	// Kind is what it is (litellm, openrouter, ...), "" unknown.
	Kind string
	// Cost is the gateway's own cost = ("free", "metered" or "").
	Cost string
	// Models are your settings per model name.
	Models map[string]GatewayModelSetting
}

// GatewayModelSetting is what you said about one gateway model.
type GatewayModelSetting struct {
	// Is is the model behind the name, as you named it.
	Is string
	// Cost is free, metered, subscription or unknown; "" leaves it to the
	// gateway.
	Cost string
}

// Gateway model cost classes, as config.toml and the views write them.
const (
	GatewayCostFree         = "free"
	GatewayCostMetered      = "metered"
	GatewayCostSubscription = "subscription"
)

// GatewayCosts are the costs a gateway model can be set to.
var GatewayCosts = []string{GatewayCostFree, GatewayCostMetered, GatewayCostSubscription, CostUnknown}

// Where a gateway model's identity or cost came from.
const (
	FromYou     = "you"
	FromGateway = "gateway"
	FromCatalog = "catalog"
	// FromLeaderboards is a score a leaderboard measured for the model,
	// by its name there.
	FromLeaderboards = "leaderboards"
	// FromGatewaySetting is the gateway's own cost = in config.toml.
	FromGatewaySetting = "gateway setting"
)

// GatewayModel is one model the gateway lists, as AFK sees it.
type GatewayModel struct {
	Name string `json:"name"`
	// Is is the model behind the name; IsFrom says who said so (you,
	// gateway, catalog). "" when nobody did.
	Is     string `json:"is,omitempty"`
	IsFrom string `json:"is_from,omitempty"`
	// Suggested is a model of AFK's catalog whose name matches. It is a
	// guess: it counts for nothing until you set it as what the model is.
	Suggested string `json:"suggested,omitempty"`
	// Cost is free, metered, subscription or unknown, and CostFrom who
	// said so.
	Cost     string `json:"cost"`
	CostFrom string `json:"cost_from,omitempty"`
	// Scored says AFK has scores for the model it is; ScoresFrom says
	// where they come from: the catalog's entry for that model, or the
	// leaderboards, which list it by name.
	Scored     bool   `json:"scored"`
	ScoresFrom string `json:"scores_from,omitempty"`
	// Routable says routing may pick it; Why says what keeps it off when
	// not.
	Routable bool   `json:"routable"`
	Why      string `json:"why,omitempty"`
	// Info is what the gateway reported about it.
	Info *ModelInfo `json:"info,omitempty"`

	scores map[string]Benchmark
	family string
}

// ListedGatewayModel resolves a single live alias, including models
// whose scores already come from the catalog. A catalog pool is not
// evidence of what the gateway currently charges.
func (r *Router) ListedGatewayModel(name string) (GatewayModel, bool) {
	if r == nil || r.Probe == nil || !okModelName(name) {
		return GatewayModel{}, false
	}
	gw := r.Probe.gateway()
	if !gw.Online || !slices.Contains(gw.Models, name) {
		return GatewayModel{}, false
	}
	g := GatewayModel{Name: name, Is: r.Gateway.Models[name].Is}
	if i, ok := gw.ModelInfo[name]; ok {
		g.Info = &i
	}
	g.Cost, g.CostFrom = gatewayCost(r.Gateway.Models[name], g.Info, r.Gateway.Cost)
	return g, true
}

// Identity binds a handoff to the gateway's reported upstream and
// provider and any user mapping without persisting untrusted labels.
func (g GatewayModel) Identity() string {
	var i ModelInfo
	if g.Info != nil {
		i = *g.Info
	}
	b, _ := json.Marshal([]any{g.Is, i.Source, i.Upstream, i.Provider, i.InPerMTok != nil, i.OutPerMTok != nil})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// CanCarryHistory requires a fresh, consistent listing. If LiteLLM
// no longer describes this alias, a gateway default is insufficient.
func (g GatewayModel) CanCarryHistory(kind string) bool {
	i := g.Info
	if strings.EqualFold(kind, "litellm") && (i == nil || i.Source != sourceLiteLLM) {
		return false
	}
	if i == nil {
		return true
	}
	cost, _ := gatewayCost(GatewayModelSetting{}, i, "")
	return !i.Split && cost != GatewayCostMetered && (i.Mode == "" || i.Mode == "chat" || i.Mode == "responses")
}

// GatewayModels are the gateway's models, as routing sees them: what
// each one is, what it costs, and whether routing may pick it. A model
// the catalog lists for the gateway by name keeps the catalog's entry and
// isn't here; an embedding model isn't either.
func (r *Router) GatewayModels() []GatewayModel { return r.gatewayModels(r.Probe) }

func (r *Router) gatewayModels(probe *Probe) []GatewayModel {
	if probe == nil {
		return nil
	}
	gw := probe.gateway()
	if !gw.Online {
		return nil
	}
	covered := map[string]bool{}
	byKey := map[string]Candidate{}
	if r.Catalog != nil {
		for _, c := range r.Catalog.Candidates {
			if c.RequiresGateway {
				covered[c.Model] = true
			}
			for _, n := range []string{c.Model, c.CanonicalModel} {
				if k := modelKey(n); k != "" {
					if _, dup := byKey[k]; !dup {
						byKey[k] = c
					}
				}
			}
		}
	}
	var boards boardIndex
	if r.Catalog != nil {
		boards = indexBoards(r.Catalog.Models)
	}
	var out []GatewayModel
	for _, m := range gw.Models {
		if covered[m] || !okModelName(m) {
			continue
		}
		var info *ModelInfo
		if i, ok := gw.ModelInfo[m]; ok {
			i := i
			info = &i
		}
		if isEmbedding(m, info) {
			continue
		}
		set := r.Gateway.Models[m]
		g := GatewayModel{Name: m, Info: info}
		switch {
		case set.Is != "":
			g.Is, g.IsFrom = set.Is, FromYou
		case info != nil && info.Upstream != "":
			g.Is, g.IsFrom = info.Upstream, FromGateway
		}
		if g.Is != "" {
			if c, ok := byKey[modelKey(g.Is)]; ok && len(c.Benchmarks) > 0 {
				g.scores, g.family, g.Scored, g.ScoresFrom = c.Benchmarks, c.ModelFamily, true, FromCatalog
			} else if sm, ok := boards.find(modelKey(g.Is)); ok {
				g.scores, g.Scored, g.ScoresFrom = sm.Benchmarks, true, FromLeaderboards
			}
			if g.family == "" {
				g.family = FamilyOf(g.Is)
			}
		} else {
			g.Suggested = suggestModel(m, byKey)
		}
		g.Cost, g.CostFrom = gatewayCost(set, info, r.Gateway.Cost)
		switch {
		case info != nil && info.Mode != "" && info.Mode != "chat" && info.Mode != "responses":
			g.Why = "the gateway says it is a " + info.Mode + " model"
		case g.Is == "" && g.Suggested != "":
			g.Why = "AFK can't tell what model it is; it looks like " + g.Suggested + ", which counts once you confirm it"
		case g.Is == "":
			g.Why = "AFK can't tell what model it is; set what it is to make it routable"
		case g.Cost == CostUnknown:
			g.Why = "AFK can't tell what it costs; set its cost to make it routable"
		default:
			g.Routable = true
		}
		out = append(out, g)
	}
	return out
}

// ProbeGateway asks the gateway alone for its models and what it reports
// about them: no CLI and no local engine is asked. The Config tab uses it
// for its rows of gateway models.
func ProbeGateway(ctx context.Context, e ProbeEnv) *Probe {
	if e.HTTP == nil {
		e.HTTP = &http.Client{Timeout: 4 * time.Second}
	}
	return &Probe{Harnesses: map[string]HarnessState{GatewayKey: probeGateway(ctx, e)}}
}

// isEmbedding is a model that makes embeddings, never a chat model.
func isEmbedding(name string, info *ModelInfo) bool {
	if info != nil && info.Mode == "embedding" {
		return true
	}
	return strings.Contains(strings.ToLower(name), "embed")
}

// gatewayCost is what a gateway model costs and who said so: you, then
// the gateway's own report, then the gateway's cost = in config.toml.
func gatewayCost(set GatewayModelSetting, info *ModelInfo, gwCost string) (cost, from string) {
	if set.Cost != "" {
		return set.Cost, FromYou
	}
	if info != nil {
		priced := info.InPerMTok != nil || info.OutPerMTok != nil
		paid := (info.InPerMTok != nil && *info.InPerMTok > 0) || (info.OutPerMTok != nil && *info.OutPerMTok > 0)
		switch {
		case info.AnyPaid:
			// Some of its deployments bill per token, and a call may
			// reach one of them.
			return GatewayCostMetered, FromGateway
		case info.Split:
			// Deployments that disagree: the gateway's own cost = says
			// nothing about which one a call reaches.
			return CostUnknown, ""
		case paid:
			return GatewayCostMetered, FromGateway
		case priced && info.Source == sourceOpenRouter:
			// OpenRouter prices every model; a zero price is a free one.
			return GatewayCostFree, FromGateway
		}
	}
	switch gwCost {
	case "free":
		return GatewayCostFree, FromGatewaySetting
	case "metered":
		return GatewayCostMetered, FromGatewaySetting
	}
	return CostUnknown, ""
}

// suggestModel is the catalog model a gateway name looks like: the
// longest catalog name contained in it ("chatgpt-gpt-6-astra" looks like
// gpt-6-astra). Short names don't count; they match too much.
func suggestModel(name string, byKey map[string]Candidate) string {
	k := modelKey(name)
	best, bestKey := "", ""
	for ck, c := range byKey {
		if len(ck) < 6 || !strings.Contains(k, ck) {
			continue
		}
		if len(ck) > len(bestKey) || (len(ck) == len(bestKey) && c.Model < best) {
			best, bestKey = c.Model, ck
		}
	}
	return best
}

// CostClass is the cost class a route to the model has, as the gateway
// model's cost is now.
func (g GatewayModel) CostClass() string {
	switch g.Cost {
	case GatewayCostFree:
		return "free"
	case GatewayCostMetered:
		return MeteredPool
	case GatewayCostSubscription:
		// Its own class: the plan is the gateway's, reached with the
		// gateway's key, never a CLI's own plan login sent to a gateway.
		return CostGatewaySubscription
	}
	return CostUnknown
}

// gatewayCandidate is a routable gateway model as a candidate.
func (g GatewayModel) candidate() Candidate {
	c := Candidate{
		ID: "gateway-" + g.Name, Harness: "claude", LaunchClass: "claude-gateway", EntitlementPool: "litellm-local",
		Tier: "gateway", Model: g.Name, CanonicalModel: "gateway/" + g.Name, ModelFamily: g.family,
		SupportedEfforts: []string{}, RequiresGateway: true,
	}
	if c.ModelFamily == "" {
		c.ModelFamily = "gateway"
	}
	free := g.Cost == GatewayCostFree
	c.IsFree = &free
	c.CostClass = g.CostClass()
	if g.scores != nil {
		c.Benchmarks, c.measuredOnly = g.scores, g.ScoresFrom == FromLeaderboards
	} else {
		c.Benchmarks, c.unrated = map[string]Benchmark{}, true
	}
	return c
}

// --- what the gateway reports -------------------------------------------

const (
	sourceModels     = "the gateway's model list"
	sourceLiteLLM    = "LiteLLM /model/info"
	sourceOpenRouter = "OpenRouter's model list"
)

// listedModel is one entry of a /v1/models answer, with the fields some
// servers add: vLLM's root and max_model_len, OpenRouter's pricing,
// context_length and supported_parameters, llama.cpp's meta.
type listedModel struct {
	ID         string `json:"id"`
	OwnedBy    string `json:"owned_by"`
	Root       string `json:"root"`
	MaxModel   int    `json:"max_model_len"`
	ContextLen int    `json:"context_length"`
	Pricing    *struct {
		Prompt     json.RawMessage `json:"prompt"`
		Completion json.RawMessage `json:"completion"`
	} `json:"pricing"`
	SupportedParameters []string `json:"supported_parameters"`
	Architecture        struct {
		Input []string `json:"input_modalities"`
	} `json:"architecture"`
	Meta *struct {
		NCtxTrain int `json:"n_ctx_train"`
	} `json:"meta"`
}

// infoFromList is what a /v1/models entry says beyond the name.
func infoFromList(m listedModel) (ModelInfo, bool) {
	var i ModelInfo
	switch {
	case m.Pricing != nil:
		// OpenRouter: the name is the model, and the price is per token.
		i.Source, i.Upstream = sourceOpenRouter, m.ID
		i.InPerMTok, i.OutPerMTok = perMTok(m.Pricing.Prompt), perMTok(m.Pricing.Completion)
		i.Context = m.ContextLen
		if m.SupportedParameters != nil {
			t := slices.Contains(m.SupportedParameters, "tools")
			i.Tools = &t
		}
		if in := m.Architecture.Input; in != nil {
			p := slices.Contains(in, "image")
			i.Pictures = &p
		}
		return i, true
	case m.Root != "" && (m.OwnedBy == "vllm" || m.MaxModel > 0):
		// vLLM (and SGLang): root is the weights it serves.
		i.Source, i.SelfHosted, i.Provider, i.Upstream, i.Context = sourceModels, true, "vllm", m.Root, m.MaxModel
		return i, true
	case m.Meta != nil && m.OwnedBy == "llamacpp":
		i.Source, i.SelfHosted, i.Provider, i.Context = sourceModels, true, "llamacpp", m.Meta.NCtxTrain
		return i, true
	}
	return i, false
}

// perMTok reads a per-token price (a number or a string of one) as a
// price per million tokens; nil when it isn't one.
func perMTok(raw json.RawMessage) *float64 {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if s == "" || s == "null" {
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return pricePerMillion(f)
}

// Rounding for display must never turn a positive price into free.
func pricePerMillion(f float64) *float64 {
	price := math.Round(f*1e6*1e4) / 1e4
	if f > 0 && price == 0 {
		price = f * 1e6
	}
	return f64(price)
}

// selfHostedProviders are LiteLLM providers that run a model on an
// engine of your own. AFK shows it, but it never decides the cost: the
// engine may be someone else's, and billed.
var selfHostedProviders = []string{"hosted_vllm", "vllm", "ollama", "ollama_chat", "llamafile", "lm_studio", "xinference", "sglang"}

// liteLLMInfo asks LiteLLM what each of its model names is
// (GET /model/info): the model it sends the name to, its price and what
// it does. A name with deployments that disagree on the model, price or
// host keeps only what they agree on: AFK can't say which one a call
// reaches. The map is nil when the gateway gave no such answer; answered
// is false when it didn't answer at all (no connection, or no answer in
// time), and true when it answered something else (not LiteLLM, or the
// key may not read it).
func liteLLMInfo(ctx context.Context, c *http.Client, base, key string) (info map[string]ModelInfo, answered bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/model/info", nil)
	if err != nil {
		return nil, false
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		// A refused key may be fixed soon: that is asked again sooner.
		return nil, resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden
	}
	var bad []string
	type deployment struct {
		ModelName     string `json:"model_name"`
		LiteLLMParams struct {
			Model string `json:"model"`
		} `json:"litellm_params"`
		ModelInfo struct {
			BaseModel       string   `json:"base_model"`
			Mode            string   `json:"mode"`
			InputCost       *float64 `json:"input_cost_per_token"`
			OutputCost      *float64 `json:"output_cost_per_token"`
			MaxInputTokens  int      `json:"max_input_tokens"`
			FunctionCalling *bool    `json:"supports_function_calling"`
			Vision          *bool    `json:"supports_vision"`
			Provider        string   `json:"litellm_provider"`
		} `json:"model_info"`
	}
	var body struct {
		Data []json.RawMessage `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&body) != nil || body.Data == nil {
		return nil, true
	}
	var deps []deployment
	for _, raw := range body.Data {
		var d deployment
		if json.Unmarshal(raw, &d) != nil {
			// One entry AFK can't read leaves that name unknown, never
			// the whole answer. Its name, when readable, is mixed: the
			// other deployments may not say all about it.
			var n struct {
				ModelName string `json:"model_name"`
			}
			if json.Unmarshal(raw, &n) == nil && n.ModelName != "" {
				bad = append(bad, n.ModelName)
			}
			continue
		}
		deps = append(deps, d)
	}
	out := map[string]ModelInfo{}
	mixed, unpriced, paid := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, d := range deps {
		if d.ModelName == "" {
			continue
		}
		mi := d.ModelInfo
		up := d.LiteLLMParams.Model
		if mi.BaseModel != "" {
			up = mi.BaseModel
		}
		prov := mi.Provider
		if prov == "" {
			if p, _, ok := strings.Cut(d.LiteLLMParams.Model, "/"); ok {
				prov = p
			}
		}
		i := ModelInfo{Upstream: up, Provider: prov, Mode: mi.Mode, Context: mi.MaxInputTokens, Tools: mi.FunctionCalling, Pictures: mi.Vision, Source: sourceLiteLLM}
		if mi.InputCost != nil && *mi.InputCost >= 0 {
			i.InPerMTok = pricePerMillion(*mi.InputCost)
		}
		if mi.OutputCost != nil && *mi.OutputCost >= 0 {
			i.OutPerMTok = pricePerMillion(*mi.OutputCost)
		}
		i.SelfHosted = slices.Contains(selfHostedProviders, prov)
		if (i.InPerMTok != nil && *i.InPerMTok > 0) || (i.OutPerMTok != nil && *i.OutPerMTok > 0) {
			paid[d.ModelName] = true
		}
		if have, ok := out[d.ModelName]; ok {
			if have.Pictures != nil && (i.Pictures == nil || *have.Pictures != *i.Pictures) {
				// A call may reach the deployment that takes none.
				have.Pictures = nil
				out[d.ModelName] = have
			}
			if have.Upstream != i.Upstream {
				mixed[d.ModelName] = true
			}
			if !samePrice(have.InPerMTok, i.InPerMTok) || !samePrice(have.OutPerMTok, i.OutPerMTok) || have.Provider != i.Provider || have.SelfHosted != i.SelfHosted {
				unpriced[d.ModelName] = true
			}
			continue
		}
		out[d.ModelName] = i
	}
	for _, n := range bad {
		mixed[n] = true
	}
	for n := range mixed {
		i, ok := out[n]
		if !ok {
			// Only entries AFK couldn't read: nothing is known of it,
			// and the gateway's own cost = can't speak for it either.
			i = ModelInfo{Source: sourceLiteLLM}
		}
		// Deployments that send the name to different models: what it
		// is and what it costs depend on which one a call reaches.
		i.Upstream, i.InPerMTok, i.OutPerMTok, i.SelfHosted, i.Provider = "", nil, nil, false, ""
		i.Split, i.AnyPaid, i.Pictures = true, paid[n], nil
		out[n] = i
	}
	for n := range unpriced {
		i := out[n]
		// The same model on deployments that price or host it
		// differently: LiteLLM spreads calls over them, so what a call
		// costs depends on which one it reaches.
		i.InPerMTok, i.OutPerMTok, i.SelfHosted, i.Provider = nil, nil, false, ""
		i.Split, i.AnyPaid = true, paid[n]
		out[n] = i
	}
	return out, true
}

// samePrice is two prices that are both unknown or both the same.
func samePrice(a, b *float64) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

// Preserve a known paid warning until new evidence covers the
// previously priced fields. Never replace a new split deployment
// warning with an old zero price.
func keepPaidWarning(old, fresh ModelInfo) bool {
	prev, _ := gatewayCost(GatewayModelSetting{}, &old, "")
	now, _ := gatewayCost(GatewayModelSetting{}, &fresh, "")
	if prev != GatewayCostMetered || now == GatewayCostMetered {
		return false
	}
	return (old.InPerMTok != nil && fresh.InPerMTok == nil) ||
		(old.OutPerMTok != nil && fresh.OutPerMTok == nil) ||
		(old.AnyPaid && (fresh.InPerMTok == nil || fresh.OutPerMTok == nil))
}

// describeGateway fills in what the gateway reports about its models:
// from its model list, and from LiteLLM's /model/info for a LiteLLM
// gateway (or one of unknown kind). LiteLLM's answer is kept for an hour
// while the model list is the same, so routing doesn't ask each time.
func describeGateway(ctx context.Context, e ProbeEnv, c *http.Client, key string, listed []listedModel) map[string]ModelInfo {
	out := map[string]ModelInfo{}
	names := make([]string, 0, len(listed))
	for _, m := range listed {
		names = append(names, m.ID)
		if i, ok := infoFromList(m); ok {
			out[m.ID] = i
		}
	}
	kind := strings.ToLower(e.GatewayKind)
	if kind != "" && kind != "litellm" {
		return out
	}
	sort.Strings(names)
	cache := gatewayInfoCache{path: gatewayInfoPath(e)}
	now := e.Now
	if now.IsZero() {
		now = time.Now()
	}
	info, ok := cache.get(e.GatewayURL, names, now)
	if !ok || e.RefreshGatewayInfo {
		// Its own time limit: the model list may have used up most of
		// the probe's, and the answer is kept for an hour.
		// A Ctrl-C still stops it.
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		stop := context.AfterFunc(ctx, func() {
			if errors.Is(ctx.Err(), context.Canceled) {
				cancel()
			}
		})
		defer stop()
		var answered bool
		previous := info
		if !ok {
			// A change to the listing or cache expiry must not clear
			// a paid warning on a model the gateway still serves.
			previous = cache.read()[gatewayCacheKey(e.GatewayURL)].Info
		}
		info, answered = liteLLMInfo(lctx, c, e.GatewayURL, key)
		incomplete := false
		for n, old := range previous {
			if !slices.Contains(names, n) || !keepPaidWarning(old, info[n]) {
				continue
			}
			if info == nil {
				info = map[string]ModelInfo{}
			}
			info[n] = old
			incomplete = true
		}
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
		case incomplete:
			cache.put(e.GatewayURL, names, info, now, gatewayInfoRetry)
		case info != nil:
			cache.put(e.GatewayURL, names, info, now, gatewayInfoTTL)
		case answered:
			// Not LiteLLM: don't ask again for an hour either.
			cache.put(e.GatewayURL, names, nil, now, gatewayInfoTTL)
		default:
			// No answer in time, or the key was refused: ask again in
			// a few minutes.
			cache.put(e.GatewayURL, names, nil, now, gatewayInfoRetry)
		}
	}
	for n, i := range info {
		if slices.Contains(names, n) {
			out[n] = i
		}
	}
	return out
}

// gatewayInfoTTL is how long a LiteLLM /model/info answer is kept.
const gatewayInfoTTL = time.Hour

// gatewayInfoRetry is how long AFK waits to ask again after /model/info
// didn't answer in time.
const gatewayInfoRetry = 5 * time.Minute

// gatewayInfoCache keeps LiteLLM's last /model/info answer per gateway,
// in the state folder. It holds model names, prices and upstream model
// names, never a key.
type gatewayInfoCache struct{ path string }

type gatewayInfoEntry struct {
	At     int64                `json:"at"`
	TTL    int64                `json:"ttl,omitempty"`
	Models []string             `json:"models"`
	Info   map[string]ModelInfo `json:"info"`
}

func gatewayInfoPath(e ProbeEnv) string {
	if e.Home == "" && e.getenv("AFK_STATE_DIR") == "" {
		return ""
	}
	return filepath.Join(statedir.Dir(e.Home, e.getenv), "gateway-models.json")
}

func (g gatewayInfoCache) read() map[string]gatewayInfoEntry {
	all := map[string]gatewayInfoEntry{}
	if g.path == "" {
		return all
	}
	if b, err := os.ReadFile(g.path); err == nil {
		_ = json.Unmarshal(b, &all)
	}
	return all
}

func (g gatewayInfoCache) get(u string, names []string, now time.Time) (map[string]ModelInfo, bool) {
	e, ok := g.read()[gatewayCacheKey(u)]
	ttl := e.TTL
	if ttl <= 0 || ttl > int64(gatewayInfoTTL/time.Second) {
		ttl = int64(gatewayInfoTTL / time.Second)
	}
	if !ok || now.Unix()-e.At > ttl || now.Unix() < e.At || !slices.Equal(e.Models, names) {
		return nil, false
	}
	return e.Info, true
}

func (g gatewayInfoCache) put(u string, names []string, info map[string]ModelInfo, now time.Time, ttl time.Duration) {
	if g.path == "" {
		return
	}
	all := g.read()
	all[gatewayCacheKey(u)] = gatewayInfoEntry{At: now.Unix(), TTL: int64(ttl / time.Second), Models: names, Info: info}
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(g.path), 0o700)
	_ = statefile.WriteFile(g.path, b)
}

// gatewayCacheKey is a gateway's address without user info, so a password
// in it is never written down.
func gatewayCacheKey(u string) string {
	if p, err := url.Parse(u); err == nil {
		p.User = nil
		return strings.TrimRight(p.String(), "/")
	}
	return ""
}

// reDated is a board id's release date at its end: "deepseek v4.1 flash
// 20261017" or "gpt 5 2025 08 07". The id keeps its spaces, so a name that
// ends in a digit ("gpt 5") still parts from its date.
var reDated = regexp.MustCompile(`^(.*?) (20\d{2} ?(?:0[1-9]|1[0-2]) ?(?:0[1-9]|[12]\d|3[01]))$`)

// boardIndex finds the board entry for a model key: the same name, or else
// the newest dated release of it, since boards list "DeepSeek-V4.1-Flash-
// 20261017" where a gateway names "deepseek-v4.1-flash".
type boardIndex struct {
	byKey  map[string]ScoredModel
	newest map[string]map[string]datedBoard
}

type datedBoard struct {
	date      string
	benchmark Benchmark
}

func indexBoards(models []ScoredModel) boardIndex {
	ix := boardIndex{byKey: map[string]ScoredModel{}, newest: map[string]map[string]datedBoard{}}
	var scored []ScoredModel
	for _, sm := range models {
		if len(sm.Benchmarks) > 0 {
			scored = append(scored, sm)
		}
	}
	// Every id first, by the name the boards were matched on; then the
	// names as listed, for a catalog synced before ids. A listed name never
	// takes another entry's id ("Kimi K2 (Thinking)" is not "Kimi K2
	// Thinking").
	for _, sm := range scored {
		id := strings.TrimPrefix(sm.ID, "board:")
		if k := modelKey(id); k != "" {
			if _, dup := ix.byKey[k]; !dup {
				ix.byKey[k] = sm
			}
		}
		if m := reDated.FindStringSubmatch(id); m != nil {
			base, date := modelKey(m[1]), strings.ReplaceAll(m[2], " ", "")
			if base == "" {
				continue
			}
			if ix.newest[base] == nil {
				ix.newest[base] = map[string]datedBoard{}
			}
			for task, bm := range sm.Benchmarks {
				if date > ix.newest[base][task].date && bm.Score != nil {
					if bm.Basis == "measured" {
						bm.Basis = "inferred"
						bm.Name += " · dated match " + sm.Name
					}
					ix.newest[base][task] = datedBoard{date, bm}
				}
			}
		}
	}
	for _, sm := range scored {
		if k := modelKey(sm.Name); k != "" {
			if _, dup := ix.byKey[k]; !dup {
				ix.byKey[k] = sm
			}
		}
	}
	return ix
}

func (ix boardIndex) find(key string) (ScoredModel, bool) {
	sm, ok := ix.byKey[key]
	dated := ix.newest[key]
	if len(dated) == 0 {
		return sm, ok
	}
	// A new undated row for one board must not hide a dated result
	// from another. Never mutate the exact board shared by lookups.
	if ok {
		sm.Benchmarks = maps.Clone(sm.Benchmarks)
	} else {
		sm.Benchmarks = map[string]Benchmark{}
	}
	for task, d := range dated {
		if sm.Benchmarks[task].Score == nil {
			sm.Benchmarks[task] = d.benchmark
		}
	}
	return sm, true
}
