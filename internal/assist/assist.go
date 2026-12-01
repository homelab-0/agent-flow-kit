// Package assist is AFK's optional assist model: a local engine, a
// gateway or (for jobs you start yourself) a CLI on its own plan, asked
// to help where AFK's rules are weakest, such as rewriting text.
//
// The model advises and AFK's code decides. Every answer says which
// model gave it, every job has a deterministic fallback (with assist
// off AFK works as it did), nothing is written without the usual plan
// and yes, and no number AFK shows as measured comes from the model.
package assist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// The two slots.
const (
	Fast      = "fast"
	Reasoning = "reasoning"
)

// Timeouts for one answer: a fast job is in the routing path, a
// reasoning job is one you wait on, and a plan's CLI takes seconds to
// start.
const (
	FastTimeout      = 3 * time.Second
	ReasoningTimeout = 3 * time.Minute
	PlanTimeout      = 10 * time.Minute
)

// ErrOff is a slot that is off: the caller uses its deterministic way.
var ErrOff = errors.New("assist is off")

// Source is where a slot's answers come from.
type Source struct {
	// Kind is off, local, gateway or plan.
	Kind string
	// Name is the gateway's name or the plan's CLI.
	Name  string
	Model string
}

// SourceFor is a slot's source in settings.
func SourceFor(a config.AssistSettings, slot string) (Source, error) {
	v, model := a.Fast, a.FastModel
	if slot == Reasoning {
		v, model = a.Reasoning, a.ReasoningModel
	}
	if err := config.AssistSource(v, slot == Reasoning); err != nil {
		return Source{}, fmt.Errorf("assist.%s: %w", slot, err)
	}
	if v == "" {
		v = "off"
	}
	kind, name, _ := strings.Cut(v, ":")
	return Source{Kind: kind, Name: name, Model: model}, nil
}

// String is the source as config writes it.
func (s Source) String() string {
	if s.Name != "" {
		return s.Kind + ":" + s.Name
	}
	return s.Kind
}

// Where says where a slot's text goes, for the switch and the status.
func (s Source) Where(gw map[string]config.Gateway) string {
	switch s.Kind {
	case "local":
		return "an engine on this machine; your text stays here"
	case "gateway":
		g := gw[s.Name]
		host := g.URL
		if i := strings.Index(host, "://"); i >= 0 {
			host = host[i+3:]
		}
		host, _, _ = strings.Cut(host, "/")
		return "the gateway " + s.Name + " (" + host + ") and whatever it sends your text on to"
	case "plan":
		return s.Name + " on its own sign-in, as an AFK run on that plan; your text goes to its vendor"
	}
	return "nowhere: it is off"
}

// Request is one question for the assist model.
type Request struct {
	Slot   string
	Job    string // what it is for, for the label and the run record
	System string
	Prompt string
}

// Answer is the model's answer, always with who gave it.
type Answer struct {
	Text string `json:"text"`
	// By names the model and where it ran, for the "suggested by" label.
	By string `json:"by"`
	// Tokens are what the engine or gateway reported; nil when it
	// reported none (never an estimate).
	Tokens *Tokens `json:"tokens"`
	// Run is the AFK run of a plan answer.
	Run string `json:"run,omitempty"`
}

// Tokens is reported usage.
type Tokens struct {
	Input  int `json:"input"`
	Output int `json:"output"`
}

// PlanFunc runs the prompt on a CLI on its own sign-in, as an AFK run
// in answer mode (no tools, no files), and returns the answer, the
// model that gave it and the run's id.
type PlanFunc func(ctx context.Context, cli, model, job, prompt string) (text, usedModel, run string, err error)

// Deps is what Ask needs.
type Deps struct {
	Settings  config.AssistSettings
	Gateways  map[string]config.Gateway
	LocalURLs []string
	Getenv    func(string) string
	// Home is the home folder, for a key = "file:~/...".
	Home string
	// RunSecret runs a cmd:, op:// or keychain: lookup; nil runs it for
	// real.
	RunSecret func(ctx context.Context, name string, args ...string) ([]byte, error)
	HTTP      *http.Client
	// State is AFK's state folder: the metered month's count is kept
	// there.
	State string
	Now   func() time.Time
	Plan  PlanFunc
}

func (d Deps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d Deps) client() *http.Client {
	if d.HTTP != nil {
		return d.HTTP
	}
	return &http.Client{}
}

// Ask asks the slot's source. ErrOff when the slot is off.
func Ask(ctx context.Context, d Deps, req Request) (Answer, error) {
	src, err := SourceFor(d.Settings, req.Slot)
	if err != nil {
		return Answer{}, err
	}
	timeout := FastTimeout
	if req.Slot == Reasoning {
		timeout = ReasoningTimeout
	}
	switch src.Kind {
	case "off":
		return Answer{}, ErrOff
	case "plan":
		if req.Slot != Reasoning {
			return Answer{}, errors.New("a plan can only be the reasoning slot")
		}
		if d.Plan == nil {
			return Answer{}, errors.New("this AFK can't run a CLI for assist here")
		}
		ctx, cancel := context.WithTimeout(ctx, PlanTimeout)
		defer cancel()
		prompt := req.Prompt
		if req.System != "" {
			prompt = req.System + "\n\n" + req.Prompt
		}
		text, used, run, err := d.Plan(ctx, src.Name, src.Model, req.Job, prompt)
		if err != nil {
			return Answer{}, fmt.Errorf("%s: %w", src.Name, err)
		}
		by := src.Name
		if used != "" {
			by += " " + used
		}
		by += " on your plan"
		if run != "" {
			by += " (run " + run + ")"
		}
		return Answer{Text: text, By: by, Run: run}, nil
	}
	if src.Model == "" {
		return Answer{}, fmt.Errorf("assist.%s_model isn't set: name the model %s should ask", req.Slot, src)
	}
	// A gateway's meter is checked before its key is read, so a call
	// that would be refused never runs a lookup (1Password asking to
	// unlock, say). The key is read before the call's own time starts.
	var g config.Gateway
	var key string
	var m *meter
	if src.Kind == "gateway" {
		if g, err = d.gatewayFor(src.Name); err != nil {
			return Answer{}, err
		}
		if g.Cost != "free" {
			if m, err = d.openMeter(ctx); err != nil {
				return Answer{}, err
			}
			defer m.close()
			if err := m.allow(d.Settings, src.Name); err != nil {
				return Answer{}, err
			}
		}
		if key, err = d.gatewayKey(ctx, src.Name, g); err != nil {
			return Answer{}, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var base, by string
	switch src.Kind {
	case "local":
		base, err = d.localWith(ctx, src.Model)
		if err != nil {
			return Answer{}, err
		}
		by = src.Model + " on this machine"
	case "gateway":
		base, by = g.URL, src.Model+" through gateway "+src.Name
	}
	// The call is counted as unreported before it goes out, so one that
	// AFK never hears back from (the process killed mid-call) still
	// stops metered assist; its usage replaces that mark when it comes.
	if m != nil {
		if err := m.begin(); err != nil {
			return Answer{}, fmt.Errorf("AFK couldn't record the metered call before making it, so it didn't: %w", err)
		}
	}
	text, tok, sent, err := chat(ctx, d.client(), base, key, src.Model, req.System, req.Prompt)
	if m != nil {
		if merr := m.end(tok, sent); merr != nil && err == nil {
			err = merr
		}
	}
	if err != nil {
		return Answer{}, err
	}
	return Answer{Text: text, By: by, Tokens: tok}, nil
}

// gatewayFor is the [gateway.<name>] assist would call.
func (d Deps) gatewayFor(name string) (config.Gateway, error) {
	g, ok := d.Gateways[name]
	if !ok {
		return g, fmt.Errorf("there is no [gateway.%s]", name)
	}
	if len(g.Formats) > 0 && !containsStr(g.Formats, "openai-chat") {
		return g, fmt.Errorf("gateway %s doesn't list openai-chat in its formats, the one assist speaks", name)
	}
	return g, nil
}

// gatewayKey reads the gateway's key ("" when it has none) from wherever
// key = points.
func (d Deps) gatewayKey(ctx context.Context, name string, g config.Gateway) (string, error) {
	if g.Key == "" {
		return "", nil
	}
	ref, err := config.ParseSecretRef(g.Key)
	if err != nil {
		return "", fmt.Errorf("gateway %s: key: %w", name, err)
	}
	key, err := config.ResolveSecret(ctx, ref, config.SecretEnv{Home: d.Home, Getenv: d.getenv, Run: d.RunSecret})
	if err != nil {
		return "", fmt.Errorf("gateway %s: AFK couldn't read its key: %w", name, err)
	}
	return key, nil
}

// GatewayKeyProblem is why a gateway's key can't be read, for status.
// Only env: and file: are looked at: status never runs a command or
// asks 1Password or the keychain, which could prompt.
func (d Deps) GatewayKeyProblem(name string) string {
	g, ok := d.Gateways[name]
	if !ok {
		return "there is no [gateway." + name + "]"
	}
	if g.Key == "" {
		return ""
	}
	ref, err := config.ParseSecretRef(g.Key)
	if err != nil {
		return "gateway " + name + ": key: " + err.Error()
	}
	if ref.Kind != "env" && ref.Kind != "file" {
		return ""
	}
	if _, err := config.ResolveSecret(context.Background(), ref, config.SecretEnv{Home: d.Home, Getenv: d.getenv}); err != nil {
		return "gateway " + name + ": AFK can't read its key: " + err.Error()
	}
	return ""
}

func (d Deps) getenv(k string) string {
	if d.Getenv == nil {
		return os.Getenv(k)
	}
	return d.Getenv(k)
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// LocalEngine is the engine on this machine that lists the model, or
// why there is none (for a status to say before a call finds out).
func (d Deps) LocalEngine(ctx context.Context, model string) (string, error) {
	return d.localWith(ctx, model)
}

// localWith is the first engine on this machine that lists the model.
func (d Deps) localWith(ctx context.Context, model string) (string, error) {
	if len(d.LocalURLs) == 0 {
		return "", errors.New("local engines are off (local.engines), so there is no engine to ask")
	}
	for _, u := range d.LocalURLs {
		base := strings.TrimRight(u, "/")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/models", nil)
		if err != nil {
			continue
		}
		resp, err := d.client().Do(req)
		if err != nil {
			continue
		}
		var list struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			continue
		}
		for _, m := range list.Data {
			if m.ID == model {
				return base, nil
			}
		}
	}
	return "", fmt.Errorf("no engine on this machine lists the model %s (is it running and pulled?)", model)
}

// chat is one OpenAI-format chat completion. sent says the request
// went out, so the gateway may have charged for it.
func chat(ctx context.Context, c *http.Client, base, key, model, system, prompt string) (text string, tok *Tokens, sent bool, err error) {
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	body := struct {
		Model    string `json:"model"`
		Messages []msg  `json:"messages"`
		Stream   bool   `json:"stream"`
	}{Model: model}
	if system != "" {
		body.Messages = append(body.Messages, msg{"system", system})
	}
	body.Messages = append(body.Messages, msg{"user", prompt})
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return "", nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	// A redirect isn't followed: the first request already reached the
	// gateway (so a later dial failure mustn't read as nothing sent),
	// and the key isn't handed on to another address.
	nc := *c
	nc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := nc.Do(req)
	if err != nil {
		// A connection that never opened sent nothing; anything later
		// (a timeout while waiting) may have been charged.
		var op *net.OpError
		sent := !(errors.As(err, &op) && op.Op == "dial")
		if ctx.Err() != nil {
			return "", nil, sent, errors.New("no answer in time")
		}
		return "", nil, sent, err
	}
	defer resp.Body.Close()
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage *struct {
			Prompt     *int `json:"prompt_tokens"`
			Completion *int `json:"completion_tokens"`
		} `json:"usage"`
		Error any `json:"error"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return "", nil, true, err
	}
	derr := json.Unmarshal(raw, &out)
	if derr == nil && out.Usage != nil && out.Usage.Prompt != nil && out.Usage.Completion != nil {
		tok = &Tokens{Input: *out.Usage.Prompt, Output: *out.Usage.Completion}
	}
	if resp.StatusCode != http.StatusOK {
		return "", tok, true, fmt.Errorf("the model answered %s", resp.Status)
	}
	if derr != nil || len(out.Choices) == 0 {
		return "", tok, true, errors.New("the answer isn't an OpenAI chat completion")
	}
	return out.Choices[0].Message.Content, tok, true, nil
}

// meter is the metered month: the tokens a metered gateway reported,
// counted against assist.monthly_tokens. A month in which one answer
// came back without its usage stops there: AFK can't keep a cap it
// can't count, and never estimates.
type meter struct {
	path  string
	lock  *statefile.Lock
	month string
	st    meterState
}

type meterState struct {
	Month      string `json:"month"`
	Tokens     int    `json:"tokens"`
	Unreported int    `json:"unreported,omitempty"`
	// Unreadable is a count file AFK couldn't open or read: metered
	// assist stays off until it is fixed or deleted.
	Unreadable bool `json:"-"`
}

// MeterFile is where the metered month is kept, in AFK's state.
func MeterFile(state string) string { return filepath.Join(state, "assist", "metered.json") }

func (d Deps) openMeter(ctx context.Context) (*meter, error) {
	if d.State == "" {
		return nil, errors.New("no state folder to count metered tokens in")
	}
	p := MeterFile(d.State)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	// Held across the call, so two calls can't both pass the cap; a
	// second one waits no longer than its own deadline.
	wait := 10 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(dl))
	}
	l, err := statefile.Acquire(p+".lock", max(wait, 0), 5*time.Minute)
	if errors.Is(err, statefile.ErrBusy) {
		return nil, errors.New("another assist call is using the metered gateway; try again when it is done")
	}
	if err != nil {
		return nil, err
	}
	m := &meter{path: p, lock: l, month: d.now().UTC().Format("2006-01")}
	m.st = ReadMeter(d.State, d.now())
	return m, nil
}

// ReadMeter is this month's metered count.
func ReadMeter(state string, now time.Time) meterState {
	month := now.UTC().Format("2006-01")
	var st meterState
	b, err := os.ReadFile(MeterFile(state))
	switch {
	case err == nil:
		if json.Unmarshal(b, &st) != nil {
			// A count AFK can't read is no reason to start again from 0.
			return meterState{Month: month, Unreported: 1, Unreadable: true}
		}
	case !errors.Is(err, fs.ErrNotExist):
		// Nor is a count file AFK can't open.
		return meterState{Month: month, Unreported: 1, Unreadable: true}
	}
	if st.Month != month {
		st = meterState{Month: month}
	}
	return st
}

func (m *meter) close() { m.lock.Release() }

func (m *meter) allow(a config.AssistSettings, gw string) error {
	switch {
	case !a.AllowMetered:
		return fmt.Errorf("gateway %s may cost money (its cost isn't \"free\"), and assist.allow_metered is off", gw)
	case a.MonthlyTokens <= 0:
		return errors.New("assist.monthly_tokens is 0: set the most a metered gateway may use a month first")
	case m.st.Unreadable:
		return fmt.Errorf("AFK can't read its metered count (%s), so it can't keep assist.monthly_tokens; metered assist stays off until that file is fixed or deleted", m.path)
	case m.st.Unreported > 0:
		return fmt.Errorf("a metered answer this month came back without its usage, so AFK can't keep assist.monthly_tokens; metered assist stops until %s", nextMonth(m.month))
	case m.st.Tokens >= a.MonthlyTokens:
		return fmt.Errorf("assist has used its %d metered tokens for this month (%d reported); it starts again in %s", a.MonthlyTokens, m.st.Tokens, nextMonth(m.month))
	}
	return nil
}

// begin marks a call about to go out as unreported, on disk.
func (m *meter) begin() error {
	m.st.Unreported++
	return m.save()
}

// end settles the mark begin made: the reported usage takes its place,
// a call that never went out takes it away, and one that went out with
// no usage keeps it.
func (m *meter) end(t *Tokens, sent bool) error {
	switch {
	case t != nil:
		m.st.Unreported--
		m.st.Tokens += t.Input + t.Output
	case !sent:
		m.st.Unreported--
	default:
		return nil
	}
	return m.save()
}

func (m *meter) save() error {
	b, _ := json.Marshal(m.st)
	return statefile.WriteJSON(m.path, b)
}

func nextMonth(month string) string {
	t, err := time.Parse("2006-01", month)
	if err != nil {
		return "next month"
	}
	return t.AddDate(0, 1, 0).Format("January 2006")
}

// lines splits s into lines, without the empty one after a final
// newline.
func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// Diff marks the lines that differ between a and b ("- " and "+ "),
// with the lines around each change for context.
func Diff(a, b string) string {
	x, y := lines(a), lines(b)
	n, m := len(x), len(y)
	if n*m > 4_000_000 {
		// Too long to compare line by line: every line, old then new,
		// so all of it can still be read before a yes.
		var sb strings.Builder
		fmt.Fprintf(&sb, "(%d and %d lines; too long to compare line by line, so here is all of both)\n", n, m)
		for _, l := range x {
			sb.WriteString("- " + l + "\n")
		}
		for _, l := range y {
			sb.WriteString("+ " + l + "\n")
		}
		return sb.String()
	}
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if x[i] == y[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	type op struct {
		mark byte
		line string
	}
	var ops []op
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && x[i] == y[j]:
			ops = append(ops, op{' ', x[i]})
			i++
			j++
		case i < n && (j == m || lcs[i+1][j] >= lcs[i][j+1]):
			ops = append(ops, op{'-', x[i]})
			i++
		default:
			ops = append(ops, op{'+', y[j]})
			j++
		}
	}
	const around = 2
	keep := make([]bool, len(ops))
	for k, o := range ops {
		if o.mark != ' ' {
			for c := max(0, k-around); c <= min(len(ops)-1, k+around); c++ {
				keep[c] = true
			}
		}
	}
	var out strings.Builder
	last := -1
	for k, o := range ops {
		if !keep[k] {
			continue
		}
		if k > last+1 {
			out.WriteString("  ...\n")
		}
		out.WriteString(string(o.mark) + " " + o.line + "\n")
		last = k
	}
	return out.String()
}
