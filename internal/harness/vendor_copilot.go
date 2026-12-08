package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// GitHub's Copilot user service, as Copilot's own CLI asks it (checked
// against copilot 1.0.122).
//
// GET https://api.github.com/copilot_internal/user with the GitHub login
// Copilot runs on answers the plan and its quotas:
//
//	{"copilot_plan":"business","access_type_sku":"copilot_for_business_seat_quota",
//	 "quota_reset_date":"2027-01-01","token_based_billing":true,
//	 "quota_snapshots":{"premium_interactions":{"entitlement":1900,"remaining":1450,
//	   "percent_remaining":76.3,"unlimited":false,"overage_permitted":true,
//	   "quota_reset_at":1798761600,"token_based_billing":true},
//	   "chat":{"unlimited":true},"completions":{"unlimited":true}}}
//
// premium_interactions is the monthly allowance a seat draws on: premium
// requests, or AI credits on usage-based billing. Copilot's 5-hour and
// weekly session limits come only in the headers of a model call, so a
// lookup can't see them.
//
// The login is the one Copilot itself uses, in its order:
// COPILOT_GITHUB_TOKEN, GH_TOKEN, GITHUB_TOKEN, then gh's (`gh auth
// token`). Copilot's own keychain entry is never opened.

var copilotUserURL = "https://api.github.com/copilot_internal/user"

// copilotGH is the gh command that prints gh's login; a variable for
// tests.
var copilotGH = "gh"

func (copilotReporter) Vendor() string { return "GitHub" }

// LoginUsed says which login the lookup reads: a token variable or gh's
// login, never Copilot's own keychain entry.
func (copilotReporter) LoginUsed() string {
	return "a GitHub token from COPILOT_GITHUB_TOKEN, GH_TOKEN or GITHUB_TOKEN, else gh's login (never Copilot's own keychain login)"
}

func (copilotReporter) VendorUsage(ctx context.Context, e Env, rep *Account) {
	url, ok := copilotUserURLFor(copilotHost(e))
	if !ok {
		rep.UsageNote = "Copilot's quota lookup works only on github.com and GHE.com hosts"
		return
	}
	tok, from := copilotToken(ctx, e)
	if tok == "" {
		rep.UsageNote = "Copilot has no GitHub login AFK can use here (no token variable, and gh isn't signed in), so GitHub can't be asked"
		return
	}
	body, err := vendorGet(ctx, url, map[string]string{
		"Authorization": "token " + tok,
		"Accept":        "application/json",
	})
	if errors.Is(err, errVendorRefused) {
		fix := "sign in again with gh auth login"
		if from != "gh's login" {
			fix = "check that token, or unset it to use gh's login"
		}
		rep.UsageNote = "GitHub refused the token from " + from + "; " + fix
		return
	}
	if err != nil {
		rep.UsageNote = vendorNote("GitHub", "copilot", err)
		return
	}
	u, ok := ParseCopilotUser(body)
	if !ok {
		rep.UsageNote = "GitHub's Copilot service gave no figure (nothing in its answer)"
		return
	}
	if u.Plan != "" {
		rep.Plan = u.Plan
	}
	switch {
	case u.Window != nil:
		rep.Windows = []Window{*u.Window}
		rep.UsageNote, rep.UsageSource = "", SourceVendor
		if u.Overage {
			rep.Extra = &Extra{Enabled: true}
		}
	case u.Unlimited:
		rep.UsageSource = SourceVendor
		rep.UsageNote = "GitHub reports no monthly limit on this Copilot plan; its 5-hour and weekly limits show only inside copilot, with /usage"
	default:
		rep.UsageNote = "GitHub reports no monthly allowance for this Copilot seat; your organization's AI credits pool shows in its billing settings"
	}
}

// copilotUserURLFor is the Copilot user service for a GitHub host: the
// public one for github.com (or no host), api.<name>.ghe.com for a GHE.com
// one. ok is false for any other host (a GitHub Enterprise Server).
func copilotUserURLFor(host string) (string, bool) {
	h, ok := copilotHostName(host)
	switch {
	case !ok:
		return "", false
	case h == "github.com":
		return copilotUserURL, true
	}
	return "https://api." + h + "/copilot_internal/user", true
}

// gheHost is one GHE.com host: a single DNS label under ghe.com.
var gheHost = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.ghe\.com$`)

// copilotHostName is the GitHub host as Copilot would read it, cut down
// to a bare name: github.com (also for no host) or a GHE.com host. ok is
// false for anything else, so the token never goes to a host that only
// looks like GitHub's.
func copilotHostName(host string) (string, bool) {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimPrefix(strings.TrimPrefix(h, "https://"), "http://")
	h = strings.TrimSuffix(h, "/")
	switch {
	case h == "" || h == "github.com":
		return "github.com", true
	case gheHost.MatchString(h):
		return h, true
	}
	return "", false
}

// copilotHost is the GitHub host Copilot CLI uses: COPILOT_GH_HOST, else
// GH_HOST.
func copilotHost(e Env) string {
	if h := strings.TrimSpace(e.getenv("COPILOT_GH_HOST")); h != "" {
		return h
	}
	return e.getenv("GH_HOST")
}

// copilotToken is a GitHub token from the variables Copilot reads, else
// gh's login. It is never
// kept, logged or put in an error.
func copilotToken(ctx context.Context, e Env) (tok, from string) {
	for _, v := range []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"} {
		if t := strings.TrimSpace(e.getenv(v)); t != "" {
			return t, v
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	args := []string{"auth", "token"}
	if h, ok := copilotHostName(copilotHost(e)); ok {
		// Always named, so gh never answers for another host it reads
		// from GH_HOST.
		args = append(args, "--hostname", h)
	}
	cmd := exec.CommandContext(ctx, copilotGH, args...)
	cmd.Env = QuietEnv()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, nil
	cmd.WaitDelay = time.Second
	if cmd.Run() != nil {
		return "", ""
	}
	t := strings.TrimSpace(out.String())
	if strings.ContainsAny(t, " \n\t") {
		return "", ""
	}
	return t, "gh's login"
}

// CopilotUser is what AFK reads of GitHub's Copilot user answer: the plan
// and the monthly allowance, never the login or the organizations.
type CopilotUser struct {
	Plan string
	// Window is the monthly allowance (premium requests, or AI credits),
	// when it has a limit.
	Window *Window
	// Unlimited: the allowance has no limit.
	Unlimited bool
	// Overage: usage may go on beyond the allowance, billed.
	Overage bool
}

// ParseCopilotUser reads GitHub's Copilot user answer. ok is false when
// it isn't one.
func ParseCopilotUser(body []byte) (CopilotUser, bool) {
	type snapshot struct {
		Entitlement      *float64        `json:"entitlement"`
		Remaining        *float64        `json:"remaining"`
		QuotaRemaining   *float64        `json:"quota_remaining"`
		PercentRemaining *float64        `json:"percent_remaining"`
		Unlimited        bool            `json:"unlimited"`
		OveragePermitted bool            `json:"overage_permitted"`
		QuotaResetAt     json.RawMessage `json:"quota_reset_at"`
		TokenBased       bool            `json:"token_based_billing"`
	}
	var d struct {
		Plan       string `json:"copilot_plan"`
		ResetDate  string `json:"quota_reset_date"`
		ResetUTC   string `json:"quota_reset_date_utc"`
		TokenBased bool   `json:"token_based_billing"`
		Snapshots  *struct {
			Premium *snapshot `json:"premium_interactions"`
		} `json:"quota_snapshots"`
	}
	if json.Unmarshal(body, &d) != nil || (d.Plan == "" && d.Snapshots == nil) {
		return CopilotUser{}, false
	}
	u := CopilotUser{Plan: d.Plan}
	if d.Snapshots == nil || d.Snapshots.Premium == nil {
		return u, true
	}
	p := d.Snapshots.Premium
	u.Overage = p.OveragePermitted
	if p.Unlimited || p.Entitlement != nil && *p.Entitlement < 0 {
		u.Unlimited = true
		return u, true
	}
	if p.Entitlement == nil || *p.Entitlement <= 0 || p.PercentRemaining == nil {
		return u, true
	}
	label, unit := "Premium requests", "requests"
	if p.TokenBased || d.TokenBased {
		label, unit = "AI credits", "AI credits"
	}
	w := Window{Label: label, Period: PeriodMonthly, UsedPct: pct(100 - *p.PercentRemaining)}
	w.ResetsAt = flexTime(p.QuotaResetAt)
	if w.ResetsAt == 0 {
		for _, s := range []string{d.ResetUTC, d.ResetDate} {
			if t := copilotResetDate(s); t != 0 {
				w.ResetsAt = t
				break
			}
		}
	}
	left := p.Remaining
	if left == nil {
		left = p.QuotaRemaining
	}
	if left != nil {
		used := math.Max(0, *p.Entitlement-*left)
		w.Amount = number(used) + " of " + number(*p.Entitlement) + " " + unit
	}
	u.Window = &w
	return u, true
}

// copilotResetDate reads GitHub's quota reset date: RFC 3339, or a day
// ("2027-01-01", midnight UTC).
func copilotResetDate(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.Unix()
	}
	return flexTime(json.RawMessage(strconv.Quote(s)))
}

// number is a count as people write it: whole when it is whole, else to
// two places.
func number(v float64) string {
	if v == math.Trunc(v) {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strconv.FormatFloat(v, 'f', 2, 64)
}
