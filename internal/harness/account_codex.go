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

// Codex CLI (checked against 0.172.0).
//
// `codex app-server --listen stdio://` speaks JSON-RPC, one document per
// line. `account/rateLimits/read` gives the plan, its usage windows and
// the credit balance, and `model/list` the account's models. Neither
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
	if len(rep.Windows) == 0 && len(rep.ModelWindows) == 0 {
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
	got := 0
	for got < 2 && sc.Scan() {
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
			got++
			ParseCodexRateLimits(msg.Result, &rep)
		case 3:
			got++
			ParseCodexModels(msg.Result, &rep)
		}
	}
	return rep, got > 0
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
	}
	var d struct {
		RateLimits snapshot            `json:"rateLimits"`
		ByLimitID  map[string]snapshot `json:"rateLimitsByLimitId"`
		Resets     *struct {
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
	if main.Credits == nil && (d.RateLimits.LimitID == "" || d.RateLimits.LimitID == "codex") {
		main.Credits = d.RateLimits.Credits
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
	for _, m := range d.Data {
		name := m.Model
		if name == "" {
			name = m.ID
		}
		if m.Hidden || !modelNameRE.MatchString(name) {
			continue
		}
		rep.Models = append(rep.Models, name)
		if m.IsDefault {
			rep.DefaultModel = name
		}
	}
	rep.ModelsKnown = len(rep.Models) > 0
}
