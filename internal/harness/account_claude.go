package harness

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"time"
)

// Claude Code (checked against 2.1.337).
//
// `claude auth status` prints the plan as JSON.
//
// The models and the plan's usage come over print mode's control
// channel: with --input-format stream-json Claude Code answers a
// list_models and a get_usage control request, and exits when its input
// ends. No message is sent, so no turn runs and nothing is spent. It does
// run the person's SessionStart hooks, as any start of Claude Code does.
//
// get_usage is Claude Code's own /usage read: Claude Code asks Anthropic
// with the login it keeps (a file, or the macOS Keychain), and AFK never
// sees that login. Its rate_limits is the usage service's answer as
// Anthropic sent it (the same document the opt-in vendor lookup reads),
// and rate_limits_available is false when no plan limit applies (an API
// key, Amazon Bedrock, Google Vertex). Older Claude Code builds answer
// get_usage with an error; then only a run's rate_limit_event, or the
// opt-in vendor lookup, gives a figure.
type claudeReporter struct{}

func init() { registerReporter("claude", claudeReporter{}) }

// The control requests written to Claude Code's stdin.
const (
	claudeModelsID   = "afk-models"
	claudeUsageID    = "afk-usage"
	claudeListModels = `{"type":"control_request","request_id":"` + claudeModelsID + `","request":{"subtype":"list_models"}}` + "\n"
	claudeGetUsage   = `{"type":"control_request","request_id":"` + claudeUsageID + `","request":{"subtype":"get_usage","skip_behaviors":true}}` + "\n"
)

func (claudeReporter) Report(ctx context.Context, _ Env, bin string) Account {
	rep := Account{UsageNote: "Claude Code reports usage only with a run"}
	if out, ok := run(ctx, bin, "auth", "status"); ok {
		rep.Plan = ParseClaudePlan(out)
	}
	out := claudeControl(ctx, bin, claudeListModels+claudeGetUsage, claudeModelsID, claudeUsageID)
	rep.Models, rep.DefaultModel = ParseClaudeModels(out)
	rep.ModelsKnown = len(rep.Models) > 0
	if u, ok := ParseClaudeGetUsage(out); ok {
		applyClaudeUsage(&rep, u)
	}
	return rep
}

// claudeControl writes control requests to Claude Code in print mode and
// reads its stdout until every id in want has an answer, the output ends
// or ctx runs out; then it closes Claude Code's input, which ends it. The
// output read so far is returned either way.
// claudeExitGrace is how long Claude Code gets to exit after its answers.
var claudeExitGrace = 2 * time.Second

func claudeControl(ctx context.Context, bin, in string, want ...string) []byte {
	cmd := exec.CommandContext(ctx, bin, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose")
	cmd.Env = QuietEnv()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	cmd.WaitDelay = time.Second
	if cmd.Start() != nil {
		return nil
	}
	// Once it has answered, end of input ends Claude Code. One that is
	// still running a moment later (a slow hook) is stopped, so a report
	// never waits on it; its output is drained meanwhile so it can't block
	// on a full pipe.
	defer func() {
		_ = stdin.Close()
		drained := make(chan struct{})
		go func() {
			_, _ = io.Copy(io.Discard, stdout)
			close(drained)
		}()
		select {
		case <-drained:
		case <-time.After(claudeExitGrace):
			_ = cmd.Process.Kill()
		case <-ctx.Done():
		}
		_ = cmd.Wait()
	}()
	if _, err := io.WriteString(stdin, in); err != nil {
		return nil
	}
	left := map[string]bool{}
	for _, id := range want {
		left[id] = true
	}
	var out bytes.Buffer
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for len(left) > 0 && sc.Scan() {
		out.Write(sc.Bytes())
		out.WriteByte('\n')
		var d struct {
			Type     string `json:"type"`
			Response struct {
				RequestID string `json:"request_id"`
			} `json:"response"`
		}
		if json.Unmarshal(sc.Bytes(), &d) == nil && d.Type == "control_response" {
			delete(left, d.Response.RequestID)
		}
	}
	return out.Bytes()
}

// ClaudeUsage is Claude Code's answer to get_usage, as far as AFK reads
// it: never the session's cost or the local transcript scan.
type ClaudeUsage struct {
	// Subscription is the Claude plan ("pro", "max", "team",
	// "enterprise"); "" for an API key or a cloud provider.
	Subscription string
	// Available is false when plan limits don't apply to this login.
	Available bool
	// RateLimits is the usage service's answer as Claude Code passed it
	// on; nil when Claude Code couldn't read it.
	RateLimits json.RawMessage
}

// ParseClaudeGetUsage finds the answer to AFK's get_usage request in
// Claude Code's stream-json output. ok is false when there is none, or
// Claude Code answered with an error (a build without get_usage).
func ParseClaudeGetUsage(out []byte) (ClaudeUsage, bool) {
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var d struct {
			Type     string `json:"type"`
			Response struct {
				Subtype   string `json:"subtype"`
				RequestID string `json:"request_id"`
				Response  *struct {
					Subscription *string         `json:"subscription_type"`
					Available    *bool           `json:"rate_limits_available"`
					RateLimits   json.RawMessage `json:"rate_limits"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(sc.Bytes(), &d) != nil || d.Type != "control_response" || d.Response.RequestID != claudeUsageID {
			continue
		}
		r := d.Response.Response
		if d.Response.Subtype != "success" || r == nil || r.Available == nil {
			return ClaudeUsage{}, false
		}
		u := ClaudeUsage{Available: *r.Available}
		if r.Subscription != nil {
			u.Subscription = *r.Subscription
		}
		if l := bytes.TrimSpace(r.RateLimits); len(l) > 0 && string(l) != "null" {
			u.RateLimits = l
		}
		return u, true
	}
	return ClaudeUsage{}, false
}

// applyClaudeUsage puts what Claude Code's get_usage answered into rep.
func applyClaudeUsage(rep *Account, u ClaudeUsage) {
	if rep.Plan == "" {
		rep.Plan = u.Subscription
	}
	switch {
	case !u.Available && u.Subscription == "":
		rep.cliAnswered = true
		rep.UsageNote = "Claude Code isn't on a Claude plan here (an API key or a cloud provider), so there are no plan limits"
		return
	case !u.Available:
		rep.cliAnswered = true
		rep.UsageNote = "Claude Code says plan limits can't be read with this login"
		return
	case u.RateLimits == nil:
		// The vendor lookup, where it is on, may still read it.
		rep.UsageNote = "Claude Code couldn't read its plan usage just now"
		return
	}
	rep.cliAnswered = true
	applyClaudeLimits(rep, u.RateLimits, u.Subscription)
}

// applyClaudeLimits reads an answer of Anthropic's usage service into
// rep: the plan's windows, the limits on some models alone, and extra
// usage. A business or enterprise seat with no 5-hour or weekly window
// can have a monthly spend cap ("usage credits") as its only limit: that
// cap is then the plan's own limit, not usage beyond it. ok is false when
// the answer has no figure at all; rep.UsageNote then says why.
func applyClaudeLimits(rep *Account, body []byte, plan string) bool {
	windows, extra := ParseClaudeUsage(body)
	own, models := splitModelWindows(windows)
	if len(own) > 0 {
		rep.Windows, rep.ModelWindows = own, models
		rep.UsageNote = ""
		if extra != nil {
			rep.Extra = extra
		}
		return true
	}
	if plan == "" {
		plan = rep.Plan
	}
	// On a team or enterprise seat with no windows, the usage credits or
	// spend limit is the seat's own cap. On a personal plan it is extra
	// usage beyond the plan, never the plan's figure.
	if claudeOrgPlan(plan) {
		if w, ok := claudeCreditsWindow(body); ok {
			rep.Windows, rep.ModelWindows = []Window{w}, models
			rep.UsageNote = ""
			return true
		}
	} else if extra != nil {
		rep.Extra = extra
	}
	rep.ModelWindows = models
	switch {
	case extra != nil && extra.Enabled && extra.Limit == "":
		rep.UsageNote = "Anthropic reports no usage limit for this seat: its usage credits have no cap"
	case claudeOrgPlan(plan):
		rep.UsageNote = "Anthropic reports no limit figure for this " + plan + " seat; a spend limit your organization set shows only in claude.ai, Settings > Usage"
	default:
		rep.UsageNote = "Anthropic's usage service gave no figure (nothing in its answer)"
	}
	return len(models) > 0
}

// claudeCreditsWindow reads the monthly spend cap of a seat with no
// 5-hour or weekly window: extra_usage with a monthly_limit, or "spend"
// with a limit, both in the currency's minor units. The share used is
// Anthropic's own utilization when it gave one, else used over limit.
func claudeCreditsWindow(body []byte) (Window, bool) {
	type minor struct {
		Amount   *float64 `json:"amount_minor"`
		Currency string   `json:"currency"`
		Exponent *int     `json:"exponent"`
	}
	var d struct {
		Extra *struct {
			IsEnabled     bool     `json:"is_enabled"`
			MonthlyLimit  *float64 `json:"monthly_limit"`
			UsedCredits   *float64 `json:"used_credits"`
			Utilization   *float64 `json:"utilization"`
			Currency      string   `json:"currency"`
			DecimalPlaces *int     `json:"decimal_places"`
		} `json:"extra_usage"`
		Spend *struct {
			Used    *minor `json:"used"`
			Limit   *minor `json:"limit"`
			Enabled *bool  `json:"enabled"`
		} `json:"spend"`
	}
	if json.Unmarshal(body, &d) != nil {
		return Window{}, false
	}
	scale := func(places *int) float64 {
		p := 2
		if places != nil && *places >= 0 && *places <= 6 {
			p = *places
		}
		div := 1.0
		for i := 0; i < p; i++ {
			div *= 10
		}
		return div
	}
	cur := func(c string) string {
		if c == "" {
			return "USD"
		}
		return strings.ToUpper(c)
	}
	if x := d.Extra; x != nil && x.IsEnabled && x.MonthlyLimit != nil && *x.MonthlyLimit > 0 {
		w := Window{Label: "Usage credits", Period: PeriodMonthly}
		div := scale(x.DecimalPlaces)
		switch {
		case x.Utilization != nil:
			w.UsedPct = pct(*x.Utilization)
		case x.UsedCredits != nil:
			w.UsedPct = pct(*x.UsedCredits / *x.MonthlyLimit * 100)
		default:
			return Window{}, false
		}
		if x.UsedCredits != nil {
			w.Amount = money(*x.UsedCredits/div) + " of " + money(*x.MonthlyLimit/div) + " " + cur(x.Currency)
		}
		return w, true
	}
	if s := d.Spend; s != nil && (s.Enabled == nil || *s.Enabled) && s.Limit != nil && s.Limit.Amount != nil && *s.Limit.Amount > 0 && s.Used != nil && s.Used.Amount != nil {
		div := scale(s.Limit.Exponent)
		w := Window{Label: "Spend limit", Period: PeriodMonthly, UsedPct: pct(*s.Used.Amount / *s.Limit.Amount * 100)}
		w.Amount = money(*s.Used.Amount/div) + " of " + money(*s.Limit.Amount/div) + " " + cur(s.Limit.Currency)
		return w, true
	}
	return Window{}, false
}

// claudeOrgPlan reports whether a Claude plan is a team or enterprise
// seat, whose organization sets its usage cap.
func claudeOrgPlan(plan string) bool {
	plan = strings.ToLower(plan)
	return plan == "team" || plan == "enterprise" || strings.HasPrefix(plan, "team_") || strings.HasPrefix(plan, "enterprise_")
}

// ParseClaudePlan reads the plan from `claude auth status`. Only the plan
// fields are decoded; the account's email and organisation in the same
// document are never kept.
func ParseClaudePlan(out []byte) string {
	var d struct {
		PlanTier         string `json:"planTier"`
		SubscriptionType string `json:"subscriptionType"`
	}
	if json.Unmarshal(out, &d) != nil {
		return ""
	}
	if d.PlanTier != "" {
		return d.PlanTier
	}
	return d.SubscriptionType
}

// ParseClaudeModels reads the answer to a list_models control request
// from Claude Code's stream-json output:
//
//	{"type":"control_response","response":{"subtype":"success","response":
//	  {"models":[{"value":"default","resolvedModel":"claude-opus-5-5",...},
//	             {"value":"opus","resolvedModel":"claude-opus-5-5",...}]}}}
//
// The models are the names --model takes, in Claude Code's order. The
// "default" entry is not a model of its own: what it resolves to is
// returned as the default.
func ParseClaudeModels(out []byte) (models []string, def string) {
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var d struct {
			Type     string `json:"type"`
			Response struct {
				Subtype  string `json:"subtype"`
				Response struct {
					Models []struct {
						Value         string `json:"value"`
						ResolvedModel string `json:"resolvedModel"`
					} `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(sc.Bytes(), &d) != nil || d.Type != "control_response" || d.Response.Subtype != "success" {
			continue
		}
		seen := map[string]bool{}
		for _, m := range d.Response.Response.Models {
			switch {
			case m.Value == "default":
				def = m.ResolvedModel
			case modelNameRE.MatchString(m.Value) && !seen[m.Value]:
				seen[m.Value] = true
				models = append(models, m.Value)
			}
		}
		if len(models) > 0 {
			return models, def
		}
	}
	return nil, ""
}
