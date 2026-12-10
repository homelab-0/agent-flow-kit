// Package localbench measures how fast a local model reads a prompt and
// writes tokens on this machine, through the engine's own API. It is an
// opt-in action (afk local bench): it generates tokens, which a load
// check (afk local load) never does.
package localbench

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Kind is the API a target speaks.
type Kind string

const (
	// Ollama is Ollama's /api/generate, which reports its own timings.
	Ollama Kind = "ollama"
	// OpenAI is /v1/chat/completions, streamed (llama.cpp, vLLM, SGLang).
	OpenAI Kind = "openai"
)

// Target is one model on one server.
type Target struct {
	Kind  Kind
	Base  string // http://127.0.0.1:11434
	Model string
	// Ctx is the context Ollama loads the model at (num_ctx); 0 leaves
	// it to Ollama. OpenAI servers keep the context they were started
	// with.
	Ctx int
	// KeepAlive is Ollama's keep_alive for the bench's requests ("": its
	// default), so a model pinned in memory stays pinned.
	KeepAlive string
}

// Idle is how long a bench waits for the next word from the server
// (headers, a token, the end) before it gives up.
var Idle = 10 * time.Minute

// Options say how much to measure.
type Options struct {
	Prompt int // prompt tokens, roughly (default 4000)
	Gen    int // tokens to write (default 256)
	Runs   int // timed runs after a warm-up (default 2)
}

// Defaults.
const (
	DefaultPrompt = 4000
	DefaultGen    = 256
	DefaultRuns   = 2
	// MinGen is the fewest written tokens a run is timed from.
	MinGen = 16
	// MaxPrompt and MaxGen bound what a bench asks for.
	MaxPrompt = 131072
	MaxGen    = 8192
	MaxRuns   = 10
)

// Fill puts defaults in and checks bounds.
func (o Options) Fill() (Options, error) {
	if o.Prompt == 0 {
		o.Prompt = DefaultPrompt
	}
	if o.Gen == 0 {
		o.Gen = DefaultGen
	}
	if o.Runs == 0 {
		o.Runs = DefaultRuns
	}
	switch {
	case o.Prompt < 64 || o.Prompt > MaxPrompt:
		return o, fmt.Errorf("--prompt is %d; it takes 64 to %d tokens", o.Prompt, MaxPrompt)
	case o.Gen < MinGen || o.Gen > MaxGen:
		return o, fmt.Errorf("--tokens is %d; it takes %d to %d", o.Gen, MinGen, MaxGen)
	case o.Runs < 1 || o.Runs > MaxRuns:
		return o, fmt.Errorf("--runs is %d; it takes 1 to %d", o.Runs, MaxRuns)
	}
	return o, nil
}

// Sample is one timed run.
type Sample struct {
	PromptTokens int     `json:"prompt_tokens"`
	PromptMS     float64 `json:"prompt_ms"`
	GenTokens    int     `json:"gen_tokens"`
	GenMS        float64 `json:"gen_ms"`
	// FirstMS is the time from sending the request to the first token,
	// on AFK's clock (0 when the engine answered all at once).
	FirstMS float64 `json:"first_token_ms,omitempty"`
	// LoadMS is how long the engine says loading the model took for this
	// request (Ollama's load_duration; 0 when it doesn't say).
	LoadMS float64 `json:"-"`
}

// Result is what a bench measured.
type Result struct {
	PromptTokens int     `json:"prompt_tokens"`
	PromptTPS    float64 `json:"prompt_tps"`
	GenTokens    int     `json:"gen_tokens"`
	DecodeTPS    float64 `json:"decode_tps"`
	FirstMS      float64 `json:"first_token_ms,omitempty"`
	// From says whose figures they are: "engine" (timings the engine
	// reported) or "clock" (AFK timed the stream: the prompt figure then
	// includes the request's own overhead).
	From    string   `json:"from"`
	Samples []Sample `json:"samples"`
	// WarmupLoadMS is how long the engine said the warm-up request spent
	// loading the model (Ollama only; 0 when it didn't say). It is a
	// load time only when the model wasn't loaded before.
	WarmupLoadMS float64 `json:"-"`
}

// Text is the result in words.
func (r Result) Text() string {
	s := fmt.Sprintf("%.0f tok/s writing", r.DecodeTPS)
	if r.PromptTPS > 0 && r.PromptTokens > 0 {
		s += fmt.Sprintf(", %.0f tok/s reading a %d-token prompt", r.PromptTPS, r.PromptTokens)
	} else {
		s += " (no reading figure: the prompt came from the server's cache, or it didn't report it)"
	}
	if r.FirstMS > 0 {
		s += fmt.Sprintf(", first token after %.1f s", r.FirstMS/1000)
	}
	if r.From == "clock" {
		s += " (timed by AFK on the stream)"
	}
	return s
}

// Progress is told what a bench does, step by step.
type Progress func(string)

// Run warms the model up with a short request, then times o.Runs runs
// of a fresh prompt of about o.Prompt tokens each (a new start every
// run, so a prompt cache can't skip the reading) writing o.Gen tokens.
func Run(ctx context.Context, c *http.Client, t Target, o Options, progress Progress) (Result, error) {
	o, err := o.Fill()
	if err != nil {
		return Result{}, err
	}
	if progress == nil {
		progress = func(string) {}
	}
	if c == nil {
		c = http.DefaultClient
	}
	progress("warming up " + t.Model + " (a short request, so the load isn't part of the speeds)")
	warm, err := once(ctx, c, t, "Say hello.", 8)
	if err != nil {
		return Result{}, err
	}
	r := Result{WarmupLoadMS: warm.LoadMS}
	for i := 0; i < o.Runs; i++ {
		progress(fmt.Sprintf("run %d of %d: a %d-token prompt, then %d tokens", i+1, o.Runs, o.Prompt, o.Gen))
		s, err := once(ctx, c, t, Prompt(o.Prompt), o.Gen)
		if err != nil {
			return Result{}, err
		}
		if s.GenTokens < MinGen {
			return Result{}, fmt.Errorf("%s stopped after %d tokens, too few to time; try again, or a model that writes longer answers", t.Model, s.GenTokens)
		}
		r.Samples = append(r.Samples, s.Sample)
		if r.From == "" || s.from == "clock" {
			r.From = s.from
		}
	}
	r.summarize()
	return r, nil
}

// summarize takes the median of each figure across the runs.
func (r *Result) summarize() {
	var pt, dt, first []float64
	for _, s := range r.Samples {
		if s.PromptMS > 0 && s.PromptTokens > 0 {
			pt = append(pt, float64(s.PromptTokens)/(s.PromptMS/1000))
		}
		if s.GenMS > 0 && s.GenTokens > 1 {
			dt = append(dt, float64(s.GenTokens)/(s.GenMS/1000))
		}
		if s.FirstMS > 0 {
			first = append(first, s.FirstMS)
		}
		r.PromptTokens = max(r.PromptTokens, s.PromptTokens)
		r.GenTokens = max(r.GenTokens, s.GenTokens)
	}
	r.PromptTPS, r.DecodeTPS, r.FirstMS = median(pt), median(dt), median(first)
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sort.Float64s(xs)
	n := len(xs)
	if n%2 == 1 {
		return xs[n/2]
	}
	return (xs[n/2-1] + xs[n/2]) / 2
}

type sample struct {
	Sample
	from string
}

func once(ctx context.Context, c *http.Client, t Target, prompt string, gen int) (sample, error) {
	switch t.Kind {
	case Ollama:
		return ollamaOnce(ctx, c, t, prompt, gen)
	case OpenAI:
		s, err := openaiOnce(ctx, c, t, prompt, gen, true)
		var bad badRequest
		if errors.As(err, &bad) {
			// A server that doesn't take ignore_eos: once more without it.
			return openaiOnce(ctx, c, t, prompt, gen, false)
		}
		return s, err
	}
	return sample{}, fmt.Errorf("unknown kind %q", t.Kind)
}

// idle cancels a request when the server sends nothing for Idle: kick
// it on every line read. stop releases it.
type idle struct {
	t      *time.Timer
	cancel context.CancelFunc
	fired  bool
	mu     sync.Mutex
}

func newIdle(ctx context.Context) (context.Context, *idle) {
	ctx, cancel := context.WithCancel(ctx)
	i := &idle{cancel: cancel}
	i.t = time.AfterFunc(Idle, func() {
		i.mu.Lock()
		i.fired = true
		i.mu.Unlock()
		cancel()
	})
	return ctx, i
}

func (i *idle) kick() { i.t.Reset(Idle) }
func (i *idle) stop() { i.t.Stop(); i.cancel() }

// err names a stall in place of the cancel it caused.
func (i *idle) err(err error) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.fired {
		return fmt.Errorf("the server sent nothing for %s, so AFK gave up", Idle)
	}
	return err
}

func post(ctx context.Context, c *http.Client, url string, body any) (*http.Response, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.Do(req)
}

// lines reads a streamed body line by line, kicking the idle timer.
func lines(body io.Reader, i *idle, each func(string) (done bool, err error)) error {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		i.kick()
		done, err := each(sc.Text())
		if err != nil || done {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return i.err(fmt.Errorf("reading the stream: %w", err))
	}
	return nil
}

// errText is a server's error answer, cut short.
func errText(resp *http.Response) string {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	var e struct {
		Error any `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error != nil {
		switch v := e.Error.(type) {
		case string:
			return clean(v)
		case map[string]any:
			if m, ok := v["message"].(string); ok {
				return clean(m)
			}
		}
	}
	return clean(strings.TrimSpace(string(b)))
}

// Clean keeps a server's text to one printable line.
func Clean(s string) string { return clean(s) }

func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return ' '
		}
		return r
	}, s)
	s = strings.ToValidUTF8(s, "?")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return strings.TrimSpace(s)
}

func ollamaOnce(ctx context.Context, c *http.Client, t Target, prompt string, gen int) (sample, error) {
	opts := map[string]any{"num_predict": gen, "temperature": 0}
	if t.Ctx > 0 {
		opts["num_ctx"] = t.Ctx
	}
	body := map[string]any{"model": t.Model, "prompt": prompt, "stream": true, "options": opts}
	if t.KeepAlive != "" {
		body["keep_alive"] = t.KeepAlive
	}
	ctx, idl := newIdle(ctx)
	defer idl.stop()
	start := time.Now()
	resp, err := post(ctx, c, strings.TrimRight(t.Base, "/")+"/api/generate", body)
	if err != nil {
		return sample{}, idl.err(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return sample{}, fmt.Errorf("Ollama answered %s: %s", clean(resp.Status), errText(resp))
	}
	var (
		first time.Time
		end   struct {
			Done               bool   `json:"done"`
			Response           string `json:"response"`
			Thinking           string `json:"thinking"`
			PromptEvalCount    int    `json:"prompt_eval_count"`
			PromptEvalDuration int64  `json:"prompt_eval_duration"` // ns
			EvalCount          int    `json:"eval_count"`
			EvalDuration       int64  `json:"eval_duration"`
			LoadDuration       int64  `json:"load_duration"`
			Error              string `json:"error"`
		}
	)
	err = lines(resp.Body, idl, func(l string) (bool, error) {
		end.Response, end.Thinking = "", ""
		if json.Unmarshal([]byte(l), &end) != nil {
			return false, nil
		}
		if end.Error != "" {
			return true, fmt.Errorf("Ollama says: %s", clean(end.Error))
		}
		if first.IsZero() && (end.Response != "" || end.Thinking != "") {
			first = time.Now()
		}
		return end.Done, nil
	})
	if err != nil {
		return sample{}, err
	}
	if !end.Done {
		return sample{}, errors.New("Ollama's answer ended before it said it was done; the model may have been unloaded or the server stopped")
	}
	s := Sample{PromptTokens: end.PromptEvalCount, PromptMS: float64(end.PromptEvalDuration) / 1e6,
		GenTokens: end.EvalCount, GenMS: float64(end.EvalDuration) / 1e6, LoadMS: float64(end.LoadDuration) / 1e6}
	if !first.IsZero() {
		s.FirstMS = ms(first.Sub(start))
	}
	return sample{Sample: s, from: "engine"}, nil
}

type badRequest struct{ error }

// openaiOnce streams one chat completion. llama.cpp puts its own timings
// in the last chunk; other servers are timed on AFK's clock: the prompt
// from sending to the first token, writing from the first token to the
// last, over the token count the server reports in usage.
func openaiOnce(ctx context.Context, c *http.Client, t Target, prompt string, gen int, ignoreEOS bool) (sample, error) {
	body := map[string]any{
		"model":          t.Model,
		"messages":       []map[string]string{{"role": "user", "content": prompt}},
		"max_tokens":     gen,
		"temperature":    0,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	if ignoreEOS {
		body["ignore_eos"] = true
	}
	ctx, idl := newIdle(ctx)
	defer idl.stop()
	start := time.Now()
	resp, err := post(ctx, c, strings.TrimRight(t.Base, "/")+"/v1/chat/completions", body)
	if err != nil {
		return sample{}, idl.err(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Errorf("the server answered %s: %s", clean(resp.Status), errText(resp))
		if ignoreEOS && (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity) {
			return sample{}, badRequest{msg}
		}
		return sample{}, msg
	}
	var (
		first, last time.Time
		chunks      int
		usage       struct{ Prompt, Completion int }
		tm          *timings
	)
	finished := false // [DONE], or a choice with a finish_reason
	err = lines(resp.Body, idl, func(l string) (bool, error) {
		if e, ok := strings.CutPrefix(l, "error:"); ok {
			// llama.cpp sends a stream's error as its own event.
			var v struct {
				Message string `json:"message"`
				Error   *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			msg := strings.TrimSpace(e)
			if json.Unmarshal([]byte(msg), &v) == nil {
				if v.Error != nil && v.Error.Message != "" {
					msg = v.Error.Message
				} else if v.Message != "" {
					msg = v.Message
				}
			}
			return true, fmt.Errorf("the server says: %s", clean(msg))
		}
		data, ok := strings.CutPrefix(l, "data:")
		if !ok {
			return false, nil
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			finished = true
			return true, nil
		}
		var ch chunk
		if json.Unmarshal([]byte(data), &ch) != nil {
			return false, nil
		}
		if ch.Error != nil {
			return true, fmt.Errorf("the server says: %s", clean(ch.Error.Message))
		}
		for _, c := range ch.Choices {
			if c.Delta.Content != "" || c.Delta.ReasoningContent != "" || c.Delta.Reasoning != "" {
				now := time.Now()
				if first.IsZero() {
					first = now
				}
				last = now
				chunks++
			}
			if c.FinishReason != nil && *c.FinishReason != "" {
				finished = true
			}
		}
		if ch.Usage != nil {
			usage.Prompt, usage.Completion = ch.Usage.PromptTokens, ch.Usage.CompletionTokens
		}
		if ch.Timings != nil {
			tm = ch.Timings
		}
		return false, nil
	})
	if err != nil {
		return sample{}, err
	}
	if !finished {
		return sample{}, errors.New("the server's answer ended before it said it was done; the model may have been unloaded or the server stopped")
	}
	if tm != nil && tm.PredictedN > 0 && tm.PredictedMS > 0 {
		s := Sample{PromptTokens: tm.PromptN, PromptMS: tm.PromptMS, GenTokens: tm.PredictedN, GenMS: tm.PredictedMS}
		if !first.IsZero() {
			s.FirstMS = ms(first.Sub(start))
		}
		if usage.Prompt > 0 && tm.PromptN < usage.Prompt/2 {
			// Most of the prompt came from llama.cpp's cache: the
			// reading figure would be a guess.
			s.PromptTokens, s.PromptMS = 0, 0
		}
		return sample{Sample: s, from: "engine"}, nil
	}
	if first.IsZero() {
		return sample{}, fmt.Errorf("the server wrote nothing back")
	}
	n := usage.Completion
	if n == 0 {
		n = chunks // no usage: one token a chunk, near enough
	}
	s := Sample{PromptTokens: usage.Prompt, PromptMS: ms(first.Sub(start)), FirstMS: ms(first.Sub(start)), GenTokens: n}
	if n > 1 && last.After(first) {
		// The first token came with the prompt: the n-1 after it were
		// written from first to last. GenMS is that pace for all n.
		s.GenMS = ms(last.Sub(first)) * float64(n) / float64(n-1)
	}
	return sample{Sample: s, from: "clock"}, nil
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

type chunk struct {
	Choices []struct {
		FinishReason *string `json:"finish_reason"`
		Delta        struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Timings *timings `json:"timings"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// timings are llama.cpp's own figures for a completion.
type timings struct {
	PromptN     int     `json:"prompt_n"`
	PromptMS    float64 `json:"prompt_ms"`
	PredictedN  int     `json:"predicted_n"`
	PredictedMS float64 `json:"predicted_ms"`
}

// words are what a bench prompt is made of: short common English words,
// one token each in most tokenizers (the engine's own count is what a
// result shows).
var words = strings.Fields(`the river ran past an old mill where a miller kept
records of every sack of grain that came through his door in spring and
autumn while his daughter counted coins and wrote letters to traders in
distant towns about prices weather roads and the slow carts that carried
flour across the hills toward markets near the coast`)

// Prompt is a fresh prompt of about n tokens: a random start (so no
// prompt cache holds it), filler text, and a request for a long story.
func Prompt(n int) string {
	var b strings.Builder
	var r [8]byte
	_, _ = rand.Read(r[:])
	fmt.Fprintf(&b, "Note %s. Here are some notes from a ledger.\n\n", hex.EncodeToString(r[:]))
	// About a token a word, less the punctuation and the request.
	want := max(n*15/16-40, 8)
	for i := 0; i < want; i++ {
		if i > 0 {
			if i%16 == 0 {
				b.WriteString(".\n")
			} else {
				b.WriteByte(' ')
			}
		}
		// Step through the list at an odd stride so lines differ.
		b.WriteString(words[(i*7+i/len(words))%len(words)])
	}
	b.WriteString(".\n\nUsing these notes, write a very long story about the miller and his daughter. Keep writing; don't stop early.")
	return b.String()
}
