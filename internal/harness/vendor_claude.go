package harness

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Anthropic's usage service, as Claude Code's own /usage screen asks it
// (checked against Claude Code 2.1.332's login file).
//
// GET https://api.anthropic.com/api/oauth/usage with the access token
// Claude Code saved answers
//
//	{"five_hour":{"utilization":12,"resets_at":"2026-11-28T15:00:00Z"},
//	 "seven_day":{"utilization":40,"resets_at":"..."},
//	 "extra_usage":{"is_enabled":true,"monthly_limit":5000,"used_credits":1250}}
//
// The login is ~/.claude/.credentials.json (CLAUDE_CONFIG_DIR moves it).
// On macOS Claude Code keeps it in the keychain, which AFK doesn't open:
// there the lookup says so and gives no figure. A Claude Code that
// answers get_usage (see account_claude.go) reports the same figures
// itself, on every system, so this lookup is only for older builds.

var claudeUsageURL = "https://api.anthropic.com/api/oauth/usage"

func (claudeReporter) Vendor() string { return "Anthropic" }

func (claudeReporter) VendorUsage(ctx context.Context, e Env, rep *Account) {
	if rep.cliAnswered {
		// Claude Code already asked Anthropic with its own login; asking
		// again with the saved one would only repeat that answer.
		return
	}
	dir := e.getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir = filepath.Join(e.Home, ".claude")
	}
	raw, ok := readLogin(filepath.Join(dir, ".credentials.json"))
	if !ok {
		rep.UsageNote = "Claude Code's saved login isn't in a file here (on macOS it is in the Keychain), so Anthropic can't be asked; a newer Claude Code reports usage itself"
		return
	}
	var login struct {
		OAuth struct {
			AccessToken string          `json:"accessToken"`
			ExpiresAt   json.RawMessage `json:"expiresAt"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(raw, &login) != nil || login.OAuth.AccessToken == "" {
		rep.UsageNote = "Claude Code isn't signed in with a plan, so Anthropic can't be asked"
		return
	}
	if at := flexTime(login.OAuth.ExpiresAt); at != 0 && at <= time.Now().Unix() {
		// Renewing a login is Claude Code's job; AFK never does it.
		rep.UsageNote = "Claude Code's saved login has expired; open claude once to renew it"
		return
	}
	body, err := vendorGet(ctx, claudeUsageURL, map[string]string{
		"Authorization":  "Bearer " + login.OAuth.AccessToken,
		"anthropic-beta": "oauth-2025-04-20",
		"Accept":         "application/json",
	})
	if err != nil {
		rep.UsageNote = vendorNote("Anthropic", "claude", err)
		return
	}
	if applyClaudeLimits(rep, body, rep.Plan) {
		rep.UsageSource = SourceVendor
	}
}

// ParseClaudeUsage reads Anthropic's usage answer: the 5-hour and weekly
// windows, every limit the plan puts on some models alone
// ("seven_day_opus", "seven_day_fable", ...), and extra usage when the
// answer has it.
//
// A plan lists only the limits it has: a key that is missing or null is
// a limit this plan doesn't have (a plan without Fable has no Fable
// figure), so nothing is assumed from the plan's name.
func ParseClaudeUsage(body []byte) ([]Window, *Extra) {
	type window struct {
		Utilization    *float64        `json:"utilization"`
		UsedPercentage *float64        `json:"used_percentage"`
		ResetsAt       json.RawMessage `json:"resets_at"`
	}
	var d struct {
		Extra *struct {
			IsEnabled     bool     `json:"is_enabled"`
			MonthlyLimit  *float64 `json:"monthly_limit"`
			UsedCredits   *float64 `json:"used_credits"`
			Currency      string   `json:"currency"`
			DecimalPlaces *int     `json:"decimal_places"`
		} `json:"extra_usage"`
		Limits []struct {
			Kind           string          `json:"kind"`
			Group          string          `json:"group"`
			Percent        *float64        `json:"percent"`
			PercentPrecise *float64        `json:"percent_precise"`
			ResetsAt       json.RawMessage `json:"resets_at"`
			Scope          *struct {
				Model *struct {
					ID          string `json:"id"`
					DisplayName string `json:"display_name"`
				} `json:"model"`
			} `json:"scope"`
		} `json:"limits"`
		// ModelScoped is Claude Code's own list of the weekly limits on
		// some models, in its get_usage answer. It is there when "limits"
		// was left out (an answer from Claude Code's cached reading).
		ModelScoped []struct {
			DisplayName        string          `json:"display_name"`
			Utilization        *float64        `json:"utilization"`
			UtilizationPrecise *float64        `json:"utilization_precise"`
			ResetsAt           json.RawMessage `json:"resets_at"`
		} `json:"model_scoped"`
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(body, &d) != nil || json.Unmarshal(body, &keys) != nil {
		return nil, nil
	}
	var out []Window
	add := func(key string, minutes int, model string) {
		var w *window
		if json.Unmarshal(keys[key], &w) != nil || w == nil {
			return
		}
		used := w.Utilization
		if used == nil {
			used = w.UsedPercentage
		}
		if used == nil {
			return
		}
		out = append(out, Window{Minutes: minutes, UsedPct: pct(*used), ResetsAt: flexTime(w.ResetsAt), Model: model})
	}
	add("five_hour", 300, "")
	add("seven_day", 10080, "")
	// The limits on some models alone, in a steady order.
	var scoped []string
	for k := range keys {
		if model, _, ok := claudeScopedKey(k); ok && model != "" {
			scoped = append(scoped, k)
		}
	}
	sort.Strings(scoped)
	for _, k := range scoped {
		model, minutes, _ := claudeScopedKey(k)
		add(k, minutes, model)
	}
	// Newer answers list every limit in "limits", the ones on some models
	// alone as "*_scoped" with the model's name (the weekly Fable limit is
	// only there). One already read from a key above isn't read twice.
	for _, l := range d.Limits {
		if !strings.HasSuffix(l.Kind, "_scoped") || l.Scope == nil || l.Scope.Model == nil {
			continue
		}
		model := strings.TrimSpace(l.Scope.Model.DisplayName)
		if model == "" {
			model = strings.TrimSpace(l.Scope.Model.ID)
		}
		used := l.PercentPrecise
		if used == nil {
			used = l.Percent
		}
		minutes := 0
		switch l.Group {
		case "weekly":
			minutes = 10080
		case "five_hour", "5h", "session":
			minutes = 300
		}
		if model == "" || used == nil || hasModelWindow(out, model, minutes) {
			continue
		}
		out = append(out, Window{Minutes: minutes, UsedPct: pct(*used), ResetsAt: flexTime(l.ResetsAt), Model: model})
	}
	for _, m := range d.ModelScoped {
		model := strings.TrimSpace(m.DisplayName)
		used := m.UtilizationPrecise
		if used == nil {
			used = m.Utilization
		}
		if model == "" || used == nil || hasModelWindow(out, model, 10080) {
			continue
		}
		out = append(out, Window{Minutes: 10080, UsedPct: pct(*used), ResetsAt: flexTime(m.ResetsAt), Model: model})
	}
	if d.Extra == nil {
		return out, nil
	}
	x := &Extra{Enabled: d.Extra.IsEnabled, Currency: d.Extra.Currency}
	// Amounts come in the currency's smallest unit (cents).
	places := 2
	if p := d.Extra.DecimalPlaces; p != nil && *p >= 0 && *p <= 6 {
		places = *p
	}
	div := 1.0
	for i := 0; i < places; i++ {
		div *= 10
	}
	if l := d.Extra.MonthlyLimit; l != nil && *l > 0 {
		x.Limit = money(*l / div)
		if u := d.Extra.UsedCredits; u != nil && *u >= 0 {
			x.Spent = money(*u / div)
		}
		if x.Currency == "" {
			x.Currency = "USD"
		}
	}
	return out, x
}

// claudeScopedKey reads a key of Anthropic's usage answer that names a
// limit on some models alone: "seven_day_<name>" or "five_hour_<name>".
// model is how the models are named for people ("Fable", "Opus"); ""
// for keys that aren't a model limit (the plan's own windows, and the
// limits on other apps signed in to the same plan). ok is false for any
// other key.
func claudeScopedKey(k string) (model string, minutes int, ok bool) {
	var rest string
	switch {
	case strings.HasPrefix(k, "seven_day_"):
		rest, minutes = strings.TrimPrefix(k, "seven_day_"), 10080
	case strings.HasPrefix(k, "five_hour_"):
		rest, minutes = strings.TrimPrefix(k, "five_hour_"), 300
	default:
		return "", 0, false
	}
	if rest == "" {
		return "", 0, false
	}
	if name, known := claudeLimitNames[rest]; known {
		return name, minutes, true
	}
	// Other suffixes are Anthropic's own code names (seven_day_omelette)
	// and say nothing of which models they cap: they are not read. A
	// limit on a model is also listed in "limits", with the model's name.
	return "", 0, false
}

// claudeLimitNames are the limit keys AFK knows, by their suffix. ""
// marks a limit that isn't on models (a share of the plan used by other
// apps): it is left out, since no route of AFK's runs under it.
var claudeLimitNames = map[string]string{
	"opus":       "Opus",
	"sonnet":     "Sonnet",
	"haiku":      "Haiku",
	"fable":      "Fable",
	"oauth_apps": "",
	"cowork":     "",
}

// hasModelWindow reports a window on model's models of that length.
func hasModelWindow(ws []Window, model string, minutes int) bool {
	for _, w := range ws {
		if w.Model != "" && ModelKey(w.Model) == ModelKey(model) && w.Minutes == minutes {
			return true
		}
	}
	return false
}

// ClaudeLimitKey reports whether key is one of Anthropic's limit keys
// beyond the plan's own windows that AFK knows: a model's limit (model
// set) or a share of the plan used elsewhere (model "", such as
// seven_day_oauth_apps).
func ClaudeLimitKey(key string) (model string, minutes int, known bool) {
	return claudeScopedKey(key)
}

// ClaudeLimitModel names the models a Claude limit key caps alone
// ("seven_day_fable" is "Fable", 10080 minutes). ok is false for the
// plan's own windows and any key that isn't a known model limit.
func ClaudeLimitModel(key string) (model string, minutes int, ok bool) {
	model, minutes, ok = claudeScopedKey(key)
	return model, minutes, ok && model != ""
}
