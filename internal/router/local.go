package router

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/loadtime"
)

// Local models: inference engines running on this machine (Ollama, LM
// Studio, llama.cpp, vLLM, SGLang, ...). Claude Code runs against an
// engine's Anthropic-compatible API (/v1/messages), from a config
// directory of its own, so no plan login is involved and nothing leaves
// this PC. An engine without that API can't run Claude Code and is left
// out.

const (
	// LocalPool is the pool every local model draws on.
	LocalPool = "local"
	// LocalLaunch is the launch class of a local model.
	LocalLaunch = "claude-local"
	// localEstimate is the score of a local model the catalog doesn't know.
	localEstimate = 45.0
)

// LocalEngine is one engine found on this machine.
type LocalEngine struct {
	// Engine is what serves it: ollama, lmstudio, llamacpp, vllm, sglang,
	// localai, mlx, tgi, koboldcpp, xinference, lmdeploy, tabbyapi,
	// docker, lemonade, strata, or "" when it can't tell.
	Engine string   `json:"engine"`
	URL    string   `json:"url"`
	Models []string `json:"models"`
	// State is "idle" or "loaded" when the engine says, "stopped" for one
	// that doesn't run but that AFK starts when a route picks it,
	// "sleeping" for a vLLM server in sleep mode (AFK wakes it); ""
	// unknown.
	State string `json:"state,omitempty"`
	// Loaded are its chat models in memory now, when LoadedRead: the
	// engine said which (Ollama /api/ps, llama.cpp router status, LM
	// Studio state), or it serves one model that is always loaded
	// (vLLM, SGLang, a plain llama-server). Unread, a model's state is
	// unknown, never cold.
	Loaded     []string `json:"loaded,omitempty"`
	LoadedRead bool     `json:"loaded_read,omitempty"`
	// Embedding are its models that make embeddings, which afk serve can
	// pass an embeddings call on to. They are never chat models.
	Embedding []string `json:"embedding,omitempty"`
	// Pictures are its chat models that take pictures, where the engine
	// says (Ollama, LM Studio).
	Pictures []string `json:"pictures,omitempty"`
	// Sizes are the bytes of each model's weights, where the engine says
	// (Ollama). A model takes at least that much memory to load.
	Sizes map[string]int64 `json:"sizes,omitempty"`
	// WakeNeed is the GPU memory, in bytes, a sleeping vLLM server takes
	// back when AFK wakes it (what putting it to sleep freed); 0 when not
	// known.
	WakeNeed int64 `json:"wake_need,omitempty"`
	// noMessages marks an engine found without the Anthropic Messages API.
	noMessages bool
}

// IsLoopbackURL reports whether u is an http URL on this machine
// (localhost, 127.0.0.0/8 or ::1).
func IsLoopbackURL(u string) bool {
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.User != nil {
		return false
	}
	h := p.Hostname()
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ProbeLocal looks for the engines on this machine and nothing else: no
// CLI, gateway or vendor is asked. afk serve uses it to find an engine
// for an embeddings call.
func ProbeLocal(ctx context.Context, e ProbeEnv) (usable, noAPI, embedOnly []LocalEngine) {
	if e.HTTP == nil {
		e.HTTP = &http.Client{Timeout: 4 * time.Second}
	}
	e.GPUBusy = nil
	usable, noAPI, embedOnly, _ = probeLocal(ctx, e)
	return usable, noAPI, embedOnly
}

// probeLocal looks for an engine at each address, all at once. Only
// loopback addresses are probed; two addresses that reach the same engine
// are kept once. It returns the engines Claude Code can run on, and apart
// from them the ones without the Anthropic Messages API, which need a
// gateway in front, and the ones with embedding models only.
func probeLocal(ctx context.Context, e ProbeEnv) (usable, noAPI, embedOnly []LocalEngine, busy *GPUBusy) {
	if !e.Live || len(e.LocalURLs) == 0 {
		return nil, nil, nil, nil
	}
	// The GPUs are read beside the engines (a read samples for a few
	// seconds), and the read is dropped when no engine answers.
	var busyDone chan struct{}
	var read *GPUBusy
	bctx, bcancel := context.WithTimeout(ctx, 10*time.Second)
	defer bcancel()
	if e.GPUBusy != nil {
		busyDone = make(chan struct{})
		go func() {
			defer close(busyDone)
			read = e.GPUBusy(bctx)
		}()
	}
	defer func() {
		if busyDone == nil {
			return
		}
		if len(usable) == 0 {
			// No engine to judge: the read isn't waited for.
			bcancel()
			return
		}
		select {
		case <-busyDone:
			busy = read
		case <-bctx.Done():
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	found := make([]*LocalEngine, len(e.LocalURLs))
	var wg sync.WaitGroup
	seen := map[string]bool{}
	for i, u := range e.LocalURLs {
		base := strings.TrimRight(u, "/")
		if !IsLoopbackURL(base) || seen[base] {
			continue
		}
		seen[base] = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			found[i] = probeEngine(ctx, e.HTTP, base)
		}()
	}
	wg.Wait()
	for _, f := range found {
		switch {
		case f == nil:
		case f.State == "sleeping" && (e.CanWake == nil || !e.CanWake(f.URL)):
			// Asleep, and not AFK's to wake: a run there would fail.
		case f.State == "sleeping" && e.WakeNeed != nil && len(f.Models) > 0 && !f.noMessages:
			f.WakeNeed = e.WakeNeed(f.URL)
			usable = append(usable, *f)
		case f.noMessages && len(f.Models) > 0:
			noAPI = append(noAPI, *f)
		case len(f.Models) > 0:
			usable = append(usable, *f)
		case len(f.Embedding) > 0:
			embedOnly = append(embedOnly, *f)
		case f.noMessages:
			noAPI = append(noAPI, *f)
		}
	}
	if e.Stopped != nil {
		var answered []LocalEngine
		for _, f := range found {
			if f != nil {
				answered = append(answered, *f)
			}
		}
		for _, s := range e.Stopped(answered) {
			if !IsLoopbackURL(s.URL) || answeredAt(answered, s.URL) {
				continue
			}
			s.State, s.LoadedRead, s.Loaded = "stopped", true, nil
			if len(s.Models) > 0 {
				usable = append(usable, s)
			}
		}
	}
	return usable, noAPI, embedOnly, nil
}

// answeredAt reports whether an engine answered at u.
func answeredAt(found []LocalEngine, u string) bool {
	for _, f := range found {
		if SameLocalURL(f.URL, u) {
			return true
		}
	}
	return false
}

// SameLocalURL reports whether a and b reach the same server on this
// machine: both loopback, same scheme, host, port and base path, where
// localhost, 127.0.0.1 and ::1 count as one host (127.0.0.2 is another)
// and a trailing slash doesn't count.
func SameLocalURL(a, b string) bool {
	ca, oka := CanonLocalURL(a)
	cb, okb := CanonLocalURL(b)
	return oka && okb && ca == cb
}

// CanonLocalURL is a loopback URL as scheme://host:port/path, with
// localhost and ::1 as 127.0.0.1, the default port written out and
// trailing slashes dropped; false for any other URL.
func CanonLocalURL(u string) (string, bool) {
	if !IsLoopbackURL(u) {
		return "", false
	}
	p, _ := url.Parse(u)
	host := p.Hostname()
	if ip := net.ParseIP(host); host == "localhost" || ip != nil && ip.Equal(net.IPv6loopback) {
		host = "127.0.0.1"
	} else if ip != nil {
		host = ip.String()
	}
	port := p.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[p.Scheme]
	}
	// Two prefixes on one port (local.urls) are two engines to AFK.
	return p.Scheme + "://" + net.JoinHostPort(host, port) + strings.TrimRight(p.EscapedPath(), "/"), true
}

// probeEngine finds which engine answers at base and the chat models it
// has. Nil when nothing answers there; an engine without the Anthropic
// Messages API comes back marked noMessages.
func probeEngine(ctx context.Context, c *http.Client, base string) *LocalEngine {
	// Ollama has its own API, which says which models can call tools
	// (Claude Code needs them) and which are loaded.
	var ver struct {
		Version string `json:"version"`
	}
	if getJSON(ctx, c, base+"/api/version", nil, &ver) && ver.Version != "" && !isKoboldCpp(ctx, c, base) && !isLemonade(ctx, c, base) {
		le := probeOllama(ctx, c, base)
		if le != nil && !hasMessages(ctx, c, base) {
			le.noMessages = true
		}
		return le
	}
	var list struct {
		Data []struct {
			ollamaLocation
			ID      string `json:"id"`
			OwnedBy string `json:"owned_by"`
			// Status is a llama.cpp router's: loaded, loading, unloaded.
			Status *struct {
				Value string `json:"value"`
			} `json:"status"`
		} `json:"data"`
	}
	if !getJSON(ctx, c, base+"/v1/models", nil, &list) || list.Data == nil {
		return nil
	}
	le := &LocalEngine{URL: base, Models: []string{}, noMessages: !hasMessages(ctx, c, base)}
	router, routerLoaded := false, []string{}
	ollamaOwner := false
	excluded := make(map[string]bool)
	for _, m := range list.Data {
		switch strings.ToLower(strings.TrimSpace(m.OwnedBy)) {
		case "library", "ollama":
			ollamaOwner = true
		}
		if m.remote(m.ID) {
			excluded[m.ID] = true
			continue
		}
		if le.Engine == "" {
			le.Engine = engineFromOwner(m.OwnedBy)
		}
		if m.Status != nil {
			router = true
			if m.Status.Value == "loaded" {
				routerLoaded = append(routerLoaded, m.ID)
			}
		}
		switch {
		case !okModelName(m.ID):
		case m.ID == "inactive" && le.Engine == "koboldcpp":
			// What KoboldCpp lists while it holds no model.
		case reEmbed.MatchString(m.ID) && !reRerank.MatchString(m.ID):
			le.Embedding = append(le.Embedding, m.ID)
		case !reNotChat.MatchString(m.ID):
			le.Models = append(le.Models, m.ID)
		}
	}
	if le.Engine == "" {
		le.Engine = engineFromProbe(ctx, c, base)
	}
	// Ollama's compatibility listing can outlive /api/version. Recover
	// its identity from /api/tags and apply the same per-tag checks. A
	// compatibility listing alone cannot clear an Ollama cloud warning.
	if le.Engine == "" || ollamaOwner {
		if ol := probeOllama(ctx, c, base); ol != nil {
			ol.noMessages = le.noMessages
			ol.excludeRemote(excluded)
			return ol
		}
		if ollamaOwner {
			return nil
		}
	}
	sleep := vllmAwake
	if le.Engine == "vllm" {
		sleep = vllmSleepState(ctx, c, base)
	}
	switch {
	case le.Engine == "lmstudio":
		le.Models, le.Embedding = lmStudioModels(ctx, c, base, le.Models, le.Embedding, le)
	case router:
		le.Loaded, le.LoadedRead = routerLoaded, true
	case sleep != vllmAwake:
		if sleep == vllmAsleep {
			// Put to sleep (its weights in system memory): AFK wakes the
			// ones it put to sleep for a run, so their model routes as
			// cold. Another is passed over (probeLocal).
			le.State, le.LoadedRead = "sleeping", true
		}
		// Unknown: whether its model is in memory isn't known either.
	case oneModelEngines[le.Engine]:
		// One model per server, loaded before the server answers.
		le.Loaded, le.LoadedRead = append([]string(nil), le.Models...), true
	}
	le.excludeRemote(excluded)
	sort.Strings(le.Models)
	sort.Strings(le.Embedding)
	le.Loaded = chatOnly(le.Loaded, le.Models)
	return le
}

// chatOnly keeps the loaded models that are chat models (an engine's
// list of loaded models has its embedding models too), sorted.
func chatOnly(loaded, chat []string) []string {
	var out []string
	for _, m := range loaded {
		if contains(chat, m) && !contains(out, m) {
			out = append(out, m)
		}
	}
	sort.Strings(out)
	return out
}

// oneModelEngines serve the one model they were started with, loaded
// before the server answers, so whatever they list is in memory.
var oneModelEngines = map[string]bool{"vllm": true, "sglang": true, "llamacpp": true, "tgi": true, "lmdeploy": true}

// isKoboldCpp tells KoboldCpp from Ollama, whose API it imitates
// (/api/version and /api/tags answer there too): only KoboldCpp says
// its name at /api/extra/version.
func isKoboldCpp(ctx context.Context, c *http.Client, base string) bool {
	var v struct {
		Result string `json:"result"`
	}
	return getJSON(ctx, c, base+"/api/extra/version", nil, &v) && strings.EqualFold(v.Result, "KoboldCpp")
}

// isLemonade tells Lemonade from Ollama, whose API it imitates too
// (/api/version there answers with an Ollama version): its own
// /v1/health lists the models it has loaded, which Ollama has no such
// path for.
func isLemonade(ctx context.Context, c *http.Client, base string) bool {
	var v map[string]json.RawMessage
	if !getJSON(ctx, c, base+"/v1/health", nil, &v) {
		return false
	}
	_, loaded := v["all_models_loaded"]
	_, gen := v["models_generation"]
	return loaded || gen
}

// hasMessages reports whether the server has the Anthropic Messages API.
// An empty request is refused as malformed by one that has it, and gets a
// 404 (or 405) from one that doesn't; nothing is generated either way.
func hasMessages(ctx context.Context, c *http.Client, base string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/messages", strings.NewReader("{}"))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	return resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed
}

// A loopback Ollama daemon can proxy cloud models under ordinary tags.
// Remember any nonempty or malformed remote evidence even when a later
// duplicate or case alias tries to clear it.
type ollamaRemoteField bool

func (f *ollamaRemoteField) UnmarshalJSON(b []byte) error {
	if string(b) != `""` {
		*f = true
	}
	return nil
}

type ollamaLocation struct {
	RemoteHost  ollamaRemoteField `json:"remote_host"`
	RemoteModel ollamaRemoteField `json:"remote_model"`
}

func (l ollamaLocation) remote(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	return bool(l.RemoteHost || l.RemoteModel) || strings.HasSuffix(name, ":cloud") || strings.HasSuffix(name, "-cloud")
}

func ollamaCapabilities(ctx context.Context, c *http.Client, base, name string) []string {
	var show struct {
		ollamaLocation
		Capabilities []string        `json:"capabilities"`
		Error        json.RawMessage `json:"error"`
	}
	body, _ := json.Marshal(map[string]string{"model": name})
	if !getJSON(ctx, c, base+"/api/show", body, &show) || show.remote(name) || show.Error != nil {
		return nil
	}
	return show.Capabilities
}

// ConfirmLocalOllama rechecks just the approved tag at the launch boundary.
// No task text is sent and no redirects are followed.
func ConfirmLocalOllama(ctx context.Context, base, name string) bool {
	if !IsLoopbackURL(base) || !okModelName(name) {
		return false
	}
	client := &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	return contains(ollamaCapabilities(ctx, client, strings.TrimRight(base, "/"), name), "tools")
}

func probeOllama(ctx context.Context, c *http.Client, base string) *LocalEngine {
	le := &LocalEngine{Engine: "ollama", URL: base, Models: []string{}}
	var tags struct {
		Models []struct {
			ollamaLocation
			Name string `json:"name"`
			Size int64  `json:"size"`
		} `json:"models"`
	}
	if !getJSON(ctx, c, base+"/api/tags", nil, &tags) || tags.Models == nil {
		return nil
	}
	excluded := make(map[string]bool)
	for _, m := range tags.Models {
		if m.remote(m.Name) {
			excluded[m.Name] = true
		}
		if okModelName(m.Name) && m.Size > 0 {
			if le.Sizes == nil {
				le.Sizes = map[string]int64{}
			}
			le.Sizes[m.Name] = m.Size
		}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	seen := make(map[string]bool)
	for _, m := range tags.Models {
		if !okModelName(m.Name) || m.remote(m.Name) || seen[m.Name] {
			continue
		}
		seen[m.Name] = true
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			caps := ollamaCapabilities(ctx, c, base, name)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case caps == nil:
				excluded[name] = true
			case contains(caps, "tools"):
				le.Models = append(le.Models, name)
				if contains(caps, "vision") {
					le.Pictures = append(le.Pictures, name)
				}
			case contains(caps, "embedding"):
				le.Embedding = append(le.Embedding, name)
			}
		}(m.Name)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		var ps struct {
			Models []struct {
				ollamaLocation
				Name string `json:"name"`
			} `json:"models"`
		}
		if getJSON(ctx, c, base+"/api/ps", nil, &ps) {
			mu.Lock()
			le.State = map[bool]string{true: "loaded", false: "idle"}[len(ps.Models) > 0]
			le.LoadedRead = true
			for _, m := range ps.Models {
				if m.remote(m.Name) {
					excluded[m.Name] = true
				}
				le.Loaded = append(le.Loaded, m.Name)
			}
			mu.Unlock()
		}
	}()
	wg.Wait()
	le.excludeRemote(excluded)
	sort.Strings(le.Models)
	sort.Strings(le.Embedding)
	sort.Strings(le.Pictures)
	le.Loaded = chatOnly(le.Loaded, le.Models)
	return le
}

func (le *LocalEngine) excludeRemote(excluded map[string]bool) {
	if len(excluded) == 0 {
		return
	}
	for name := range excluded {
		delete(le.Sizes, name)
	}
	skip := func(name string) bool { return excluded[name] }
	le.Models = slices.DeleteFunc(le.Models, skip)
	le.Embedding = slices.DeleteFunc(le.Embedding, skip)
	le.Loaded = slices.DeleteFunc(le.Loaded, skip)
}

// lmStudioModels sorts LM Studio's models by what its own API says they
// are: language models for chat, embeddings models for embeddings. When
// it doesn't answer, the lists are left as the names suggest.
func lmStudioModels(ctx context.Context, c *http.Client, base string, models, embed []string, le *LocalEngine) (chat, embedding []string) {
	chat = lmStudioChat(ctx, c, base, models, &embedding, le)
	if embedding == nil {
		embedding = embed
	}
	return chat, embedding
}

// lmStudioChat keeps the models LM Studio lists as language models (its
// own API says which are embeddings); all of them when it doesn't answer.
// The embeddings models it lists go to embed.
func lmStudioChat(ctx context.Context, c *http.Client, base string, models []string, embed *[]string, le *LocalEngine) []string {
	var v0 struct {
		Data []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
			// State is loaded or not-loaded.
			State string `json:"state"`
		} `json:"data"`
	}
	if !getJSON(ctx, c, base+"/api/v0/models", nil, &v0) || v0.Data == nil {
		return models
	}
	if le != nil {
		le.LoadedRead = true
	}
	llm := map[string]bool{}
	*embed = []string{}
	for _, m := range v0.Data {
		switch m.Type {
		case "llm", "vlm":
			llm[m.ID] = true
			if le != nil && m.Type == "vlm" {
				le.Pictures = append(le.Pictures, m.ID)
			}
			if le != nil && m.State == "loaded" {
				le.Loaded = append(le.Loaded, m.ID)
			}
		case "embeddings":
			if okModelName(m.ID) {
				*embed = append(*embed, m.ID)
			}
		}
	}
	var out []string
	for _, m := range models {
		if llm[m] {
			out = append(out, m)
		}
	}
	return out
}

// engineFromOwner reads the engine from a model's owned_by.
func engineFromOwner(o string) string {
	switch strings.ToLower(o) {
	case "vllm":
		return "vllm"
	case "sglang":
		return "sglang"
	case "llamacpp", "llama.cpp":
		return "llamacpp"
	case "organization_owner":
		return "lmstudio"
	case "localai":
		return "localai"
	case "mlx", "mlx-lm":
		return "mlx"
	case "tgi", "text-generation-inference":
		return "tgi"
	case "koboldcpp":
		return "koboldcpp"
	case "xinference":
		return "xinference"
	case "lmdeploy":
		return "lmdeploy"
	case "tabbyapi":
		return "tabbyapi"
	case "docker":
		return "docker"
	case "lemonade":
		return "lemonade"
	case "strata":
		return "strata"
	}
	return ""
}

// engineFromProbe asks the endpoints only one engine has.
func engineFromProbe(ctx context.Context, c *http.Client, base string) string {
	var any map[string]any
	switch {
	case getJSON(ctx, c, base+"/api/v0/models", nil, &any):
		return "lmstudio"
	case getJSON(ctx, c, base+"/props", nil, &any):
		return "llamacpp"
	case getJSON(ctx, c, base+"/get_server_info", nil, &any):
		return "sglang"
	case isLemonade(ctx, c, base):
		// With no model downloaded its list is empty and names nobody.
		return "lemonade"
	}
	return ""
}

var reNotChat = regexp.MustCompile(`(?i)embed|rerank|whisper|tts|bge-|e5-`)

// reEmbed are names of embedding models, for an engine that doesn't say
// which models make embeddings.
var reEmbed = regexp.MustCompile(`(?i)embed|bge-|e5-|gte-|minilm`)

// reRerank are reranker models, which make no embeddings.
var reRerank = regexp.MustCompile(`(?i)rerank`)

func okModelName(n string) bool {
	return n != "" && len(n) <= 120 && !strings.ContainsAny(n, "\x00\n\r\x1b")
}

// getJSON GETs (or, with a body, POSTs) u and decodes a 2xx answer.
func getJSON(ctx context.Context, c *http.Client, u string, body []byte, v any) bool {
	method := http.MethodGet
	var r io.Reader
	if body != nil {
		method, r = http.MethodPost, bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, r)
	if err != nil {
		return false
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return false
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(v) == nil
}

// localPool is the pool of the local engines: available while one
// answers. There is no quota, so it carries no usage figures.
func localPool(found []LocalEngine) Pool {
	p := Pool{PoolID: LocalPool, Provider: "this machine", CostClass: "local", State: "offline", QuotaSource: "local_probe"}
	if len(found) > 0 {
		p.State = "available"
	}
	return p
}

var reModelKey = regexp.MustCompile(`[^a-z0-9]+`)

// modelKey reduces a model name to letters and digits: "qwen3.6:27b",
// "Qwen/Qwen3.6-27B" and "local/qwen3.6-27b" all become "qwen3627b". A
// GGUF file's quantisation suffix is dropped.
func modelKey(s string) string {
	s = strings.ToLower(s)
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSuffix(s, ".gguf")
	s = strings.TrimSuffix(s, ":latest")
	for i := 0; i < 3; i++ {
		s = reQuant.ReplaceAllString(s, "")
	}
	return reModelKey.ReplaceAllString(s, "")
}

var reQuant = regexp.MustCompile(`[-_.:](q\d[\w]*|iq\d[\w]*|f16|bf16|fp16|fp8|awq|gptq|int4|int8|mlx|gguf|instruct)$`)

// localCandidates are the local engines' models as candidates. A model the
// catalog knows takes the catalog's scores. Direct board measurements
// can fill gaps and replace estimates for individual tasks.
func (r *Router) localCandidates(probe *Probe) []Candidate {
	if len(probe.Local) == 0 {
		return nil
	}
	known := map[string]map[string]Benchmark{}
	if r.Catalog != nil {
		for _, c := range r.Catalog.Candidates {
			if c.RequiresGateway || c.ModelFamily == "local-cluster" {
				for _, n := range []string{c.Model, c.CanonicalModel} {
					if k := modelKey(n); k != "" {
						if _, dup := known[k]; !dup {
							known[k] = c.Benchmarks
						}
					}
				}
			}
		}
	}
	free := true
	var boards boardIndex
	if r.Catalog != nil && len(probe.Local) > 0 {
		boards = indexBoards(r.Catalog.Models)
	}
	var out []Candidate
	for _, le := range probe.Local {
		for _, m := range le.Models {
			bm := maps.Clone(known[modelKey(m)])
			// A matching board can supply evidence for a local model too.
			// Keep local estimates for tasks the board didn't measure.
			if bm == nil {
				bm = map[string]Benchmark{}
				for _, tc := range taskClasses {
					bm[tc] = Benchmark{Score: f64(localEstimate), Name: "Local model estimate"}
				}
			}
			if sm, ok := boards.find(modelKey(m)); ok {
				for tc, b := range sm.Benchmarks {
					prev := bm[tc]
					if (b.Basis == "measured" || b.Basis == "inferred") && b.Score != nil && (prev.Score == nil || prev.Basis == "" || prev.Basis == "estimate") {
						bm[tc] = b
					}
				}
			}
			out = append(out, Candidate{
				ID: "local-" + le.Engine + "-" + m, Harness: "claude", LaunchClass: LocalLaunch, EntitlementPool: LocalPool,
				CostClass: "local", IsFree: &free, Tier: "local", Model: m, CanonicalModel: le.Engine + "/" + m,
				ModelFamily: "local", SupportedEfforts: []string{}, Benchmarks: bm, engineURL: le.URL,
			})
		}
	}
	return out
}

// gatewayCandidates are the models the gateway lists that no catalog
// candidate covers. One AFK knows (the gateway reported, or you set, what
// model it is and what it costs) is routable: it takes the catalog's
// scores for that model, else what the leaderboards measured for it by
// name, else ranks as unrated below every scored route.
// Any other one can only be pinned (--model, /model, a served call
// naming it): AFK can't tell what it is (a chat model, speech, images) or
// what it costs upstream, so routing never picks it, and its cost is
// shown as unknown, never as free; it shows the scores AFK has for it,
// or none (unrated), never a made-up one. An embedding model is left out
// altogether.
func (r *Router) gatewayCandidates(probe *Probe) []Candidate {
	known := map[string]map[string]Benchmark{}
	if r.Catalog != nil {
		for _, c := range r.Catalog.Candidates {
			if c.RequiresGateway || c.ModelFamily == "local-cluster" {
				for _, n := range []string{c.Model, c.CanonicalModel} {
					if k := modelKey(n); k != "" {
						if _, dup := known[k]; !dup {
							known[k] = c.Benchmarks
						}
					}
				}
			}
		}
	}
	var out []Candidate
	for _, g := range r.gatewayModels(probe) {
		if g.Routable {
			out = append(out, g.candidate())
			continue
		}
		// Pin-only: shown with the scores AFK has for what it is, else
		// unrated, never a made-up score.
		c := g.candidate()
		c.pinOnly = true
		if bm := known[modelKey(g.Name)]; c.unrated && bm != nil {
			c.Benchmarks, c.unrated = bm, false
		}
		out = append(out, c)
	}
	return out
}

// CostUnknown is the cost class of a model whose cost AFK can't tell:
// a gateway model the catalog doesn't know. It is never shown as free.
const CostUnknown = "unknown"

// CostGatewaySubscription is the cost class of a gateway model on a plan
// behind the gateway, reached with the gateway's own key. It is apart
// from "subscription", the class of a CLI's own plan login, which AFK
// never sends to a gateway.
const CostGatewaySubscription = "gateway-subscription"

// localEngineAt is the engine found at u.
func (p *Probe) localEngineAt(u string) (LocalEngine, bool) {
	for _, le := range p.Local {
		if le.URL == u {
			return le, true
		}
	}
	return LocalEngine{}, false
}

// taskClasses are the classes a task is scored on.
var taskClasses = []string{"frontier_synthesis", "architecture", "coding_complex", "coding_standard", "coding_review", "research", "security", "webdev"}

// AllCandidates is every model the router can choose from with this
// probe: the catalog, the models CLIs reported, the local engines', and
// the gateway models AFK knows well enough to route to.
// A catalog model a CLI didn't list for this account is left out, as
// routing leaves it out, so no view offers a model the plan lacks.
func (r *Router) AllCandidates(allowMetered bool) []Candidate {
	probe := r.Probe
	if probe == nil {
		probe = &Probe{}
	}
	out := r.scoreReported(withReported(append(r.candidates(allowMetered), r.localCandidates(probe)...), probe))
	// The gateway models routing may pick on its own, as it would.
	for _, c := range r.gatewayCandidates(probe) {
		if !c.pinOnly && (allowMetered || c.CostClass != MeteredPool) {
			out = append(out, c)
		}
	}
	return out
}

// EngineURL is the local engine a local candidate runs on.
func (c Candidate) EngineURL() string { return c.engineURL }

// ProbeAt asks the one address base what serves there, for the Local
// tab's Engines view: found is false when nothing answers as an engine,
// and messages says whether it has the Anthropic Messages API. Unlike
// ProbeLocal it keeps an engine that has no models yet.
func ProbeAt(ctx context.Context, c *http.Client, base string) (le LocalEngine, found, messages bool) {
	if c == nil {
		c = &http.Client{Timeout: 4 * time.Second}
	}
	base = strings.TrimRight(base, "/")
	if !IsLoopbackURL(base) {
		return LocalEngine{}, false, false
	}
	f := probeEngine(ctx, c, base)
	if f == nil {
		return LocalEngine{}, false, false
	}
	return *f, true, !f.noMessages
}

// modelState is a local candidate's model state (warm, cold, or ""
// when its engine didn't say) and how long AFK timed it to load here.
func (r *Router) modelState(probe *Probe, c Candidate) (string, *loadtime.Estimate) {
	le, ok := probe.localEngineAt(c.engineURL)
	if !ok {
		return "", nil
	}
	var lt *loadtime.Estimate
	eng := le.Engine
	if le.State == "sleeping" {
		eng = loadtime.Wake(eng)
	}
	if e, ok := r.LoadTimes[loadtime.Key{Engine: eng, Model: strings.ToLower(c.Model)}]; ok {
		lt = &e
	}
	if !le.LoadedRead {
		return "", lt
	}
	for _, m := range le.Loaded {
		if strings.EqualFold(m, c.Model) {
			return "warm", lt
		}
	}
	return "cold", lt
}

// fastLoad is a load short enough not to count against a quick task:
// a model still in the page cache.
const fastLoad = 3.0

// coldPoints are what a cold load costs a quick task: a measured fast
// load little, any other (slow, or never timed) as much as a plan near
// its limit, so a warm model or a plan model takes the task when there
// is one.
func coldPoints(lt *loadtime.Estimate) float64 {
	if lt != nil && lt.Seconds < fastLoad {
		return -3
	}
	return -15
}

func coldLabel(lt *loadtime.Estimate) string {
	if lt == nil {
		return "cold load on a quick task (load not timed yet)"
	}
	return "cold load on a quick task (loads in " + loadtime.Text(lt.Seconds) + ")"
}

type vllmSleep int

const (
	vllmAwake vllmSleep = iota
	vllmAsleep
	vllmSleepUnknown
)

// vllmSleepState says whether a vLLM server is in sleep mode: started
// with --enable-sleep-mode and VLLM_SERVER_DEV_MODE=1, it answers
// GET /is_sleeping. A server without that endpoint (404) is awake; a
// failed read leaves it unknown.
func vllmSleepState(ctx context.Context, c *http.Client, base string) vllmSleep {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/is_sleeping", nil)
	if err != nil {
		return vllmSleepUnknown
	}
	resp, err := c.Do(req)
	if err != nil {
		return vllmSleepUnknown
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return vllmAwake
	}
	var st struct {
		IsSleeping *bool `json:"is_sleeping"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&st) != nil || st.IsSleeping == nil {
		return vllmSleepUnknown
	}
	if *st.IsSleeping {
		return vllmAsleep
	}
	return vllmAwake
}
