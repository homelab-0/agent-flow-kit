package harness

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// Codex CLI (checked against 0.172.0; workspace fields against the
// app-server protocol of 2026-12-07).
//
// `codex app-server --listen stdio://` speaks JSON-RPC, one document per
// line. `account/rateLimits/read` gives the plan, its usage windows, the
// credit balance and, on a business or enterprise workspace, the
// member's monthly credit or spend cap (individualLimit) and whether a
// workspace limit stops them now; `model/list` gives the account's
// models. Neither
// starts a session or spends quota. When the app server doesn't answer,
// the models come from `codex debug models`.
type codexReporter struct{}

func init() { registerReporter("codex", codexReporter{}) }

func (codexReporter) Report(ctx context.Context, _ Env, bin string) Account {
	// The app server gets part of the time, so that `codex debug models`
	// can still run when it doesn't answer.
	actx, cancel := context.WithTimeout(ctx, codexAppServerLimit)
	rep, _ := codexAppServer(actx, bin)
	cancel()
	if !rep.ModelsKnown {
		a, _ := Lookup("codex")
		rep.Models, rep.ModelsKnown = listModels(ctx, bin, a.Manifest.ModelList)
	}
	if len(rep.Windows) == 0 && len(rep.ModelWindows) == 0 && rep.UsageNote == "" {
		rep.UsageNote = "Codex didn't report its limits"
	}
	return rep
}

// codexAppServerLimit is how long the app server may take, inside
// ReportLimit.
const codexAppServerLimit = 5 * time.Second

// codexAppServer asks the app server for the rate limits and the models.
func codexAppServer(ctx context.Context, bin string) (Account, bool) {
	var rep Account
	cmd := exec.CommandContext(ctx, bin, "app-server", "--listen", "stdio://")
	cmd.Env = QuietEnv()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return rep, false
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return rep, false
	}
	cmd.WaitDelay = time.Second
	if cmd.Start() != nil {
		return rep, false
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	for _, l := range []string{
		`{"id":1,"method":"initialize","params":{"clientInfo":{"name":"afk","version":"1"}}}`,
		`{"method":"initialized"}`,
		`{"id":2,"method":"account/rateLimits/read"}`,
		`{"id":3,"method":"model/list","params":{}}`,
	} {
		if _, err := io.WriteString(stdin, l+"\n"); err != nil {
			return rep, false
		}
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	limits, models := false, false
	page := 3
	cursors := map[string]bool{}
	var listed Account
	for (!limits || !models) && sc.Scan() {
		var msg struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		switch msg.ID {
		case 2:
			limits = true
			if len(msg.Result) == 0 || string(msg.Result) == "null" {
				rep.UsageNote = codexLimitsError(msg.Error)
				continue
			}
			ParseCodexRateLimits(msg.Result, &rep)
		case page:
			if models {
				continue
			}
			var result struct {
				Data []json.RawMessage `json:"data"`
				Next *string           `json:"nextCursor"`
			}
			if json.Unmarshal(msg.Result, &result) != nil || result.Data == nil {
				models = true
				continue
			}
			ParseCodexModels(msg.Result, &listed)
			if result.Next == nil || *result.Next == "" {
				rep.Models, rep.ModelsKnown, rep.DefaultModel = listed.Models, listed.ModelsKnown, listed.DefaultModel
				models = true
				continue
			}
			// Never let a partial list remove valid models from routing.
			if page >= 34 || cursors[*result.Next] || len(*result.Next) > 8192 {
				models = true
				continue
			}
			cursors[*result.Next] = true
			page++
			if err := json.NewEncoder(stdin).Encode(map[string]any{"id": page, "method": "model/list", "params": map[string]string{"cursor": *result.Next}}); err != nil {
				return rep, limits
			}

		}
	}
	return rep, limits || rep.ModelsKnown
}

// codexLimitsError says why Codex answered account/rateLimits/read with
// an error: its own message, cut short, on one line.
func codexLimitsError(raw json.RawMessage) string {
	var e struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &e)
	m := strings.Join(strings.Fields(e.Message), " ")
	if m == "" {
		return "Codex couldn't read its limits"
	}
	if r := []rune(m); len(r) > 120 {
		m = string(r[:120]) + "…"
	}
	return "Codex couldn't read its limits: " + m
}

// ParseCodexRateLimits reads an account/rateLimits/read result into rep.
// The account id in the same document is not decoded.
//
// rateLimits is the plan's own limit (limit id "codex"). Newer Codex
// builds also send rateLimitsByLimitId: every limit the account has, by
// id. Any limit there besides "codex" caps some models alone (a model
// with a quota of its own); its windows are kept with Window.Model set to
// the limit's name, so they show and never stand for the whole plan. A
// plan with no such limit simply has none in the answer.
func ParseCodexRateLimits(result []byte, rep *Account) {
	type window struct {
		UsedPercent        *float64 `json:"usedPercent"`
		WindowDurationMins int      `json:"windowDurationMins"`
		ResetsAt           int64    `json:"resetsAt"`
	}
	type snapshot struct {
		LimitID   string  `json:"limitId"`
		LimitName string  `json:"limitName"`
		PlanType  string  `json:"planType"`
		Primary   *window `json:"primary"`
		Secondary *window `json:"secondary"`
		Credits   *struct {
			HasCredits bool   `json:"hasCredits"`
			Unlimited  bool   `json:"unlimited"`
			Balance    string `json:"balance"`
		} `json:"credits"`
		// IndividualLimit is the spend cap a business or enterprise
		// workspace sets for this member (Codex shows it as "Monthly
		// credit limit").
		IndividualLimit *codexSpendLimit `json:"individualLimit"`
		// SpendControlReached and RateLimitReachedType say a workspace
		// limit stops this member now.
		SpendControlReached  *bool  `json:"spendControlReached"`
		RateLimitReachedType string `json:"rateLimitReachedType"`
	}
	var d struct {
		OrdinaryUsageAllowed *bool               `json:"ordinaryUsageAllowed"`
		RateLimits           snapshot            `json:"rateLimits"`
		ByLimitID            map[string]snapshot `json:"rateLimitsByLimitId"`
		Resets               *struct {
			AvailableCount int `json:"availableCount"`
		} `json:"rateLimitResetCredits"`
	}
	if json.Unmarshal(result, &d) != nil {
		return
	}
	// The plan's own limit is "codex": the "codex" entry of the map, else
	// rateLimits when it names no other limit. Every other limit, from
	// the map or rateLimits, caps some models alone.
	main, haveMain := d.ByLimitID["codex"]
	if id := d.RateLimits.LimitID; !haveMain && (id == "" || id == "codex") {
		main, haveMain = d.RateLimits, true
	}
	if main.PlanType == "" {
		main.PlanType = d.RateLimits.PlanType
	}
	if d.RateLimits.LimitID == "" || d.RateLimits.LimitID == "codex" {
		if main.Credits == nil {
			main.Credits = d.RateLimits.Credits
		}
		if main.IndividualLimit == nil {
			main.IndividualLimit = d.RateLimits.IndividualLimit
		}
		if main.SpendControlReached == nil {
			main.SpendControlReached = d.RateLimits.SpendControlReached
		}
		if main.RateLimitReachedType == "" {
			main.RateLimitReachedType = d.RateLimits.RateLimitReachedType
		}
	}
	rep.Plan = main.PlanType
	add := func(s snapshot, model string) {
		for _, w := range []*window{s.Primary, s.Secondary} {
			if w == nil || w.UsedPercent == nil {
				continue
			}
			win := Window{Minutes: w.WindowDurationMins, UsedPct: *w.UsedPercent, ResetsAt: w.ResetsAt, Model: model}
			if model == "" {
				rep.Windows = append(rep.Windows, win)
			} else {
				rep.ModelWindows = append(rep.ModelWindows, win)
			}
		}
	}
	name := func(id string, s snapshot) string {
		if n := strings.TrimSpace(s.LimitName); n != "" {
			return n
		}
		return id
	}
	if haveMain {
		add(main, "")
		if w, ok := main.IndividualLimit.window(); ok {
			rep.Windows = append(rep.Windows, w)
		}
	}
	others := map[string]snapshot{}
	for id, s := range d.ByLimitID {
		if id != "codex" {
			others[id] = s
		}
	}
	if id := d.RateLimits.LimitID; id != "" && id != "codex" {
		if _, listed := others[id]; !listed {
			others[id] = d.RateLimits
		}
	}
	ids := make([]string, 0, len(others))
	for id := range others {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		add(others[id], name(id, others[id]))
	}
	if c := main.Credits; c != nil {
		rep.Extra = &Extra{Enabled: c.HasCredits || c.Unlimited, Unlimited: c.Unlimited, Balance: c.Balance}
	}
	// Free full resets the account was granted, which it spends in Codex.
	if r := d.Resets; r != nil && r.AvailableCount > 0 {
		if rep.Extra == nil {
			rep.Extra = &Extra{}
		}
		rep.Extra.FreeResets = r.AvailableCount
	}
	if !haveMain {
		return
	}
	// A workspace limit that stops this member now, as Codex words it.
	// With no figure of its own it counts as a limit used up, so routing
	// keeps off the plan; Codex gives no reset for it.
	stop := codexStopReason(main.RateLimitReachedType)
	if stop == "" && main.SpendControlReached != nil && *main.SpendControlReached {
		stop = "your workspace's spend limit for you is reached"
	}
	if stop != "" {
		// Always its own marker, and first, so that it is the figure: an
		// ordinary window that is full now resets, and must not decide
		// when the workspace's stop ends. The credits can't carry on past
		// a workspace stop either: they stay shown, but blocked.
		rep.Windows = append([]Window{{Label: "Workspace limit", UsedPct: 100}}, rep.Windows...)
		if rep.Extra != nil {
			rep.Extra.Blocked = true
		}
		rep.UsageNote = "Codex says " + stop
		return
	}
	if len(rep.Windows) > 0 {
		return
	}
	// No limit at all: say what Codex did report about the plan.
	plan := main.PlanType
	if plan == "" {
		plan = "this"
	}
	switch c, lim := main.Credits, main.IndividualLimit; {
	case c != nil && c.Unlimited:
		rep.UsageNote = "Codex reports no usage limit on the " + plan + " plan: it runs on the workspace's credits, which are unlimited"
	case lim != nil && strings.EqualFold(strings.TrimSpace(lim.Limit), "unlimited"):
		rep.UsageNote = "Codex reports no usage limit on the " + plan + " plan, and no spend cap set for you"
	case c != nil && c.HasCredits:
		rep.UsageNote = "Codex reports no 5-hour, weekly or monthly limit on the " + plan + " plan: it runs on the workspace's credits"
	case d.OrdinaryUsageAllowed != nil && !*d.OrdinaryUsageAllowed:
		rep.UsageNote = "Codex says the " + plan + " plan's included usage can't be used right now, and gives no figure"
	case codexWorkspacePlan(main.PlanType):
		rep.UsageNote = "Codex reports no usage limit for you on the " + plan + " plan; your workspace admin sees its usage"
	}
}

// codexSpendLimit is a member's spend cap in a Codex workspace.
type codexSpendLimit struct {
	// Unit is "credit" (also when absent) or "usd".
	Unit string `json:"unit"`
	// Limit and Used are decimal amounts as Codex sends them; Limit is
	// "unlimited" when no cap applies.
	Limit            string   `json:"limit"`
	Used             string   `json:"used"`
	RemainingPercent *float64 `json:"remainingPercent"`
	ResetsAt         int64    `json:"resetsAt"`
}

// window is the cap as a plan limit, the way Codex's own status card
// shows it: "Monthly credit limit", used = 100 - remaining. ok is false
// for no cap, an unlimited one, or one without a share.
func (l *codexSpendLimit) window() (Window, bool) {
	if l == nil || l.RemainingPercent == nil || strings.EqualFold(strings.TrimSpace(l.Limit), "unlimited") {
		return Window{}, false
	}
	label, unit := "Monthly credit limit", "credits"
	if strings.EqualFold(l.Unit, "usd") {
		label, unit = "Monthly spend limit", "USD"
	}
	w := Window{Label: label, Period: PeriodMonthly, UsedPct: pct(100 - *l.RemainingPercent), ResetsAt: l.ResetsAt}
	if used, lim := strings.TrimSpace(l.Used), strings.TrimSpace(l.Limit); used != "" && lim != "" {
		w.Amount = used + " of " + lim + " " + unit
	}
	return w, true
}

// codexStopReason is a reached workspace limit in words, "" for none (or
// for the plan's own windows, which carry their figure).
func codexStopReason(kind string) string {
	switch kind {
	case "workspace_owner_credits_depleted":
		return "the workspace is out of credits; its owner can add more"
	case "workspace_member_credits_depleted":
		return "your credit allowance in this workspace is used up"
	case "workspace_owner_usage_limit_reached":
		return "the workspace's usage limit is reached"
	case "workspace_member_usage_limit_reached":
		return "your usage limit in this workspace is reached"
	}
	return ""
}

// codexWorkspacePlan reports a ChatGPT workspace plan (business,
// enterprise, edu), where limits and credits can be the workspace's.
func codexWorkspacePlan(plan string) bool {
	switch {
	case plan == "team", plan == "business", plan == "enterprise", plan == "ent26",
		strings.HasPrefix(plan, "enterprise_"), strings.HasPrefix(plan, "self_serve_business"),
		plan == "edu", strings.HasPrefix(plan, "edu_"):
		return true
	}
	return false
}

// ParseCodexModels reads a model/list result into rep.
func ParseCodexModels(result []byte, rep *Account) {
	var d struct {
		Data []struct {
			ID        string `json:"id"`
			Model     string `json:"model"`
			Hidden    bool   `json:"hidden"`
			IsDefault bool   `json:"isDefault"`
		} `json:"data"`
	}
	if json.Unmarshal(result, &d) != nil {
		return
	}
	seen := map[string]bool{}
	for _, m := range rep.Models {
		seen[m] = true
	}
	for _, m := range d.Data {
		name := m.Model
		if name == "" {
			name = m.ID
		}
		if m.Hidden || !modelNameRE.MatchString(name) {
			continue
		}
		if !seen[name] {
			rep.Models = append(rep.Models, name)
			seen[name] = true
		}
		if m.IsDefault {
			rep.DefaultModel = name
		}
	}
	rep.ModelsKnown = len(rep.Models) > 0
}
