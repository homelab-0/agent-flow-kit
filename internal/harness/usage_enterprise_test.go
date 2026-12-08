package harness

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Claude Code's own /usage read, over the control channel: a Max plan
// gives its windows and Fable limit, as the vendor lookup reads them.
func TestClaudeGetUsageMaxPlan(t *testing.T) {
	out := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"afk-usage","response":{"session":{"total_cost_usd":0},"subscription_type":"max","rate_limits_available":true,"rate_limits":{"five_hour":null,"seven_day":{"utilization":40,"resets_at":"2026-12-10T09:00:00Z"},"extra_usage":{"is_enabled":true,"monthly_limit":5000,"used_credits":1250,"currency":"USD"},"limits":[{"kind":"weekly_scoped","group":"weekly","percent":100,"resets_at":"2026-12-10T09:00:00Z","scope":{"model":{"display_name":"Fable"}}}],"model_scoped":[{"display_name":"Fable","utilization":100,"resets_at":"2026-12-10T09:00:00Z"}]},"behaviors":null}}}` + "\n")
	u, ok := ParseClaudeGetUsage(out)
	if !ok || !u.Available || u.Subscription != "max" || u.RateLimits == nil {
		t.Fatalf("usage = %+v, %v", u, ok)
	}
	var rep Account
	applyClaudeUsage(&rep, u)
	if len(rep.Windows) != 1 || rep.Windows[0].Minutes != 10080 || rep.Windows[0].UsedPct != 40 || rep.Windows[0].Label != "" {
		t.Errorf("windows = %+v", rep.Windows)
	}
	if len(rep.ModelWindows) != 1 || rep.ModelWindows[0].Model != "Fable" {
		t.Errorf("model windows = %+v", rep.ModelWindows)
	}
	// Beyond a plan with windows, extra usage stays extra.
	if rep.Extra == nil || rep.Extra.Limit != "50.00" || rep.Extra.Spent != "12.50" || rep.UsageNote != "" || rep.Plan != "max" {
		t.Errorf("rep = %+v extra %+v", rep, rep.Extra)
	}
}

// An enterprise seat billed by usage has no 5-hour or weekly window: its
// monthly usage credits cap is then the plan's own limit.
func TestClaudeEnterpriseUsageCredits(t *testing.T) {
	body := []byte(`{"five_hour":null,"seven_day":null,"extra_usage":{"is_enabled":true,"monthly_limit":25000,"used_credits":21057,"utilization":84.2,"currency":"USD"}}`)
	var rep Account
	applyClaudeUsage(&rep, ClaudeUsage{Subscription: "enterprise", Available: true, RateLimits: body})
	want := []Window{{Label: "Usage credits", Period: PeriodMonthly, UsedPct: 84.2, Amount: "210.57 of 250.00 USD"}}
	if !reflect.DeepEqual(rep.Windows, want) || rep.Extra != nil || rep.UsageNote != "" || rep.Plan != "enterprise" {
		t.Errorf("rep = %+v", rep)
	}
	// No utilization: used over limit.
	rep = Account{}
	applyClaudeUsage(&rep, ClaudeUsage{Subscription: "enterprise", Available: true, RateLimits: []byte(`{"extra_usage":{"is_enabled":true,"monthly_limit":1000,"used_credits":250}}`)})
	if len(rep.Windows) != 1 || rep.Windows[0].UsedPct != 25 || rep.Windows[0].Amount != "2.50 of 10.00 USD" {
		t.Errorf("windows = %+v", rep.Windows)
	}
	// The spend object, in minor units with an exponent.
	rep = Account{}
	applyClaudeUsage(&rep, ClaudeUsage{Subscription: "enterprise", Available: true, RateLimits: []byte(`{"extra_usage":{"is_enabled":false,"monthly_limit":null},"spend":{"used":{"amount_minor":5732,"currency":"USD","exponent":2},"limit":{"amount_minor":150000,"currency":"USD","exponent":2},"enabled":true}}`)})
	if len(rep.Windows) != 1 || rep.Windows[0].Label != "Spend limit" || rep.Windows[0].Amount != "57.32 of 1500.00 USD" {
		t.Errorf("spend windows = %+v", rep.Windows)
	}
}

// What the usage service doesn't give is said, never made up.
func TestClaudeUsageSaysWhyThereIsNoFigure(t *testing.T) {
	cases := []struct {
		name string
		u    ClaudeUsage
		want string
	}{
		{"api key", ClaudeUsage{}, "isn't on a Claude plan"},
		{"no scope", ClaudeUsage{Subscription: "max"}, "can't be read"},
		{"fetch failed", ClaudeUsage{Subscription: "max", Available: true}, "couldn't read"},
		// The per-member spend limit Anthropic shows only on claude.ai.
		{"enterprise nulls", ClaudeUsage{Subscription: "enterprise", Available: true, RateLimits: []byte(`{"five_hour":null,"seven_day":null,"extra_usage":{"is_enabled":false,"monthly_limit":null,"used_credits":null},"spend":{"used":{"amount_minor":0,"currency":"USD","exponent":2},"limit":null,"enabled":false}}`)}, "Settings > Usage"},
		{"unlimited credits", ClaudeUsage{Subscription: "enterprise", Available: true, RateLimits: []byte(`{"extra_usage":{"is_enabled":true,"monthly_limit":null}}`)}, "no cap"},
	}
	for _, c := range cases {
		var rep Account
		applyClaudeUsage(&rep, c.u)
		if len(rep.Windows) != 0 || !strings.Contains(rep.UsageNote, c.want) {
			t.Errorf("%s: windows %+v note %q", c.name, rep.Windows, rep.UsageNote)
		}
	}
	// A Claude Code without get_usage answers an error: no reading.
	if _, ok := ParseClaudeGetUsage([]byte(`{"type":"control_response","response":{"subtype":"error","request_id":"afk-usage","error":"Unsupported"}}`)); ok {
		t.Error("an error answer was read as usage")
	}
}

// Claude Code reporting usage itself: no login is read, and the reading
// isn't the vendor lookup's.
func TestAskClaudeReadsItsOwnUsage(t *testing.T) {
	dir := t.TempDir()
	stub(t, dir, "claude", `if [ "$1" = auth ]; then echo '{"loggedIn":true,"subscriptionType":"enterprise"}'; exit 0; fi
read -r a; read -r b
echo '{"type":"control_response","response":{"subtype":"success","request_id":"afk-models","response":{"models":[{"value":"opus"}]}}}'
echo '{"type":"control_response","response":{"subtype":"success","request_id":"afk-usage","response":{"subscription_type":"enterprise","rate_limits_available":true,"rate_limits":{"five_hour":{"utilization":12,"resets_at":"2026-12-08T03:00:00Z"},"seven_day":{"utilization":56,"resets_at":"2026-12-12T03:00:00Z"}},"behaviors":null}}}'
while read -r more; do :; done`)
	rep, _ := Ask(context.Background(), Env{BinDir: dir, Home: t.TempDir()}, "claude")
	if len(rep.Windows) != 2 || rep.UsageSource != "" || rep.UsageNote != "" || rep.Plan != "enterprise" || !rep.ModelsKnown {
		t.Errorf("claude = %+v", rep)
	}
}

const codexEnterprise = `{"ordinaryUsageAllowed":true,"rateLimits":{"limitId":"codex","planType":"enterprise","primary":null,"secondary":null,"credits":{"hasCredits":true,"unlimited":false,"balance":null},"individualLimit":{"unit":"credit","limit":"1000","used":"120.5","remainingPercent":88,"resetsAt":1798761600}},"rateLimitsByLimitId":{"codex":{"limitId":"codex","planType":"enterprise","primary":null,"secondary":null,"individualLimit":{"unit":"credit","limit":"1000","used":"120.5","remainingPercent":88,"resetsAt":1798761600}}},"accountId":"acct-secret"}`

// A workspace member's monthly credit cap is the plan's limit, as Codex's
// own status card shows it.
func TestCodexMonthlyCreditLimit(t *testing.T) {
	var rep Account
	ParseCodexRateLimits([]byte(codexEnterprise), &rep)
	want := []Window{{Label: "Monthly credit limit", Period: PeriodMonthly, UsedPct: 12, ResetsAt: 1798761600, Amount: "120.5 of 1000 credits"}}
	if rep.Plan != "enterprise" || !reflect.DeepEqual(rep.Windows, want) || rep.UsageNote != "" {
		t.Errorf("rep = %+v", rep)
	}
	// In dollars.
	rep = Account{}
	ParseCodexRateLimits([]byte(`{"rateLimits":{"planType":"enterprise_cbp_usage_based","individualLimit":{"unit":"usd","limit":"500.00","used":"490.00","remainingPercent":2,"resetsAt":1798761600}}}`), &rep)
	if len(rep.Windows) != 1 || rep.Windows[0].Label != "Monthly spend limit" || rep.Windows[0].UsedPct != 98 || rep.Windows[0].Amount != "490.00 of 500.00 USD" {
		t.Errorf("usd = %+v", rep.Windows)
	}
}

func TestCodexWorkspaceStates(t *testing.T) {
	cases := []struct {
		name, body, note string
		spent            bool
	}{
		{"credits unlimited", `{"rateLimits":{"planType":"enterprise","credits":{"hasCredits":true,"unlimited":true}}}`, "unlimited", false},
		{"cap unlimited", `{"rateLimits":{"planType":"business","individualLimit":{"limit":"unlimited","used":"3","remainingPercent":100,"resetsAt":1}}}`, "no spend cap", false},
		{"workspace credits", `{"rateLimits":{"planType":"business","credits":{"hasCredits":true,"unlimited":false,"balance":"812"}}}`, "workspace's credits", false},
		{"no limit at all", `{"rateLimits":{"planType":"team"}}`, "workspace admin", false},
		{"owner out of credits", `{"rateLimits":{"planType":"business","rateLimitReachedType":"workspace_owner_credits_depleted"}}`, "out of credits", true},
		{"member cap reached", `{"rateLimits":{"planType":"enterprise","spendControlReached":true}}`, "spend limit", true},
	}
	for _, c := range cases {
		var rep Account
		ParseCodexRateLimits([]byte(c.body), &rep)
		if !strings.Contains(rep.UsageNote, c.note) {
			t.Errorf("%s: note %q", c.name, rep.UsageNote)
		}
		if got := usedUp(rep.Windows); got != c.spent {
			t.Errorf("%s: spent %v, windows %+v", c.name, got, rep.Windows)
		}
	}
	// A personal plan with no limits keeps the old wording.
	var pro Account
	ParseCodexRateLimits([]byte(`{"rateLimits":{"planType":"pro","primary":null}}`), &pro)
	if pro.UsageNote != "" {
		t.Errorf("pro note = %q", pro.UsageNote)
	}
}

func TestCodexLimitsError(t *testing.T) {
	if got := codexLimitsError([]byte(`{"code":-32600,"message":"codex account authentication required to read rate limits"}`)); !strings.Contains(got, "authentication required") {
		t.Errorf("note = %q", got)
	}
	if got := codexLimitsError(nil); got != "Codex couldn't read its limits" {
		t.Errorf("empty = %q", got)
	}
}

func TestParseCopilotUser(t *testing.T) {
	u, ok := ParseCopilotUser([]byte(`{"login":"someone","copilot_plan":"business","token_based_billing":true,"quota_reset_date":"2027-01-01",
		"organization_list":[{"login":"acme"}],
		"quota_snapshots":{"premium_interactions":{"entitlement":1900,"remaining":1450,"percent_remaining":76.3,"unlimited":false,"overage_permitted":true,"token_based_billing":true},
		"chat":{"unlimited":true},"completions":{"unlimited":true}}}`))
	if !ok || u.Plan != "business" || !u.Overage || u.Window == nil {
		t.Fatalf("user = %+v", u)
	}
	w := *u.Window
	if w.Label != "AI credits" || w.Period != PeriodMonthly || w.Amount != "450 of 1900 AI credits" || w.ResetsAt != 1798761600 || w.UsedPct < 23.6 || w.UsedPct > 23.8 {
		t.Errorf("window = %+v", w)
	}
	// Premium requests, with the reset in the snapshot.
	u, _ = ParseCopilotUser([]byte(`{"copilot_plan":"enterprise","quota_snapshots":{"premium_interactions":{"entitlement":1000,"quota_remaining":1000,"percent_remaining":100,"quota_reset_at":1798000000}}}`))
	if u.Window == nil || u.Window.Label != "Premium requests" || u.Window.UsedPct != 0 || u.Window.ResetsAt != 1798000000 || u.Window.Amount != "0 of 1000 requests" {
		t.Errorf("premium = %+v", u.Window)
	}
	// Unlimited, and -1 as unlimited.
	for _, body := range []string{
		`{"copilot_plan":"enterprise","quota_snapshots":{"premium_interactions":{"unlimited":true}}}`,
		`{"copilot_plan":"enterprise","quota_snapshots":{"premium_interactions":{"entitlement":-1,"percent_remaining":100}}}`,
	} {
		if u, ok := ParseCopilotUser([]byte(body)); !ok || !u.Unlimited || u.Window != nil {
			t.Errorf("%s = %+v", body, u)
		}
	}
	if _, ok := ParseCopilotUser([]byte(`{"message":"Not Found"}`)); ok {
		t.Error("an error answer was read")
	}
}

func TestCopilotUserURLFor(t *testing.T) {
	for host, want := range map[string]string{
		"":                       copilotUserURL,
		"github.com":             copilotUserURL,
		"acme.ghe.com":           "https://api.acme.ghe.com/copilot_internal/user",
		"https://acme.ghe.com/":  "https://api.acme.ghe.com/copilot_internal/user",
		"github.example.com":     "",
		"evil.ghe.com@other.com": "",
		"a.b.ghe.com":            "",
		"evil#.ghe.com":          "",
		"evil?.ghe.com":          "",
		"evil%2f.ghe.com":        "",
		"-x.ghe.com":             "",
		"acme.ghe.com:8443":      "",
	} {
		got, ok := copilotUserURLFor(host)
		if got != want || ok != (want != "") {
			t.Errorf("%q = %q, %v", host, got, ok)
		}
	}
}

// The Copilot lookup sends Copilot's own GitHub login, once, to GitHub,
// and only when the person turned it on.
func TestAskCopilotVendorUsage(t *testing.T) {
	dir := t.TempDir()
	stub(t, dir, "copilot", `exit 1`)
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		if r.URL.Path != "/copilot_internal/user" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"copilot_plan":"business","quota_snapshots":{"premium_interactions":{"entitlement":300,"remaining":30,"percent_remaining":10,"quota_reset_at":1798761600}}}`))
	}))
	defer srv.Close()
	old := copilotUserURL
	copilotUserURL = srv.URL + "/copilot_internal/user"
	t.Cleanup(func() { copilotUserURL = old })
	e := Env{BinDir: dir, Home: t.TempDir(), Getenv: func(k string) string {
		if k == "GH_TOKEN" {
			return "gho_test"
		}
		return ""
	}}
	rep, _ := Ask(context.Background(), e, "copilot")
	if len(auth) != 0 || len(rep.Windows) != 0 || !strings.Contains(rep.UsageNote, "/usage") {
		t.Fatalf("asked without the switch: %v %+v", auth, rep)
	}
	rep, _ = AskWith(context.Background(), e, "copilot", AskOptions{VendorUsage: true})
	if len(auth) != 1 || auth[0] != "token gho_test" {
		t.Fatalf("auth = %v", auth)
	}
	if rep.Plan != "business" || len(rep.Windows) != 1 || rep.Windows[0].UsedPct != 90 || rep.UsageSource != SourceVendor || rep.Windows[0].Amount != "270 of 300 requests" {
		t.Errorf("copilot = %+v", rep)
	}
}

// A refused token is named by where it came from, with the fix for that
// source, not "open copilot".
func TestCopilotRefusedTokenSaysWhere(t *testing.T) {
	dir := t.TempDir()
	stub(t, dir, "copilot", `exit 1`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	old := copilotUserURL
	copilotUserURL = srv.URL + "/copilot_internal/user"
	t.Cleanup(func() { copilotUserURL = old })
	env := func(v string) Env {
		return Env{BinDir: dir, Home: t.TempDir(), Getenv: func(k string) string {
			if k == v {
				return "gho_test"
			}
			return ""
		}}
	}
	rep, _ := AskWith(context.Background(), env("GITHUB_TOKEN"), "copilot", AskOptions{VendorUsage: true})
	if !strings.Contains(rep.UsageNote, "token from GITHUB_TOKEN") || strings.Contains(rep.UsageNote, "open copilot") {
		t.Errorf("note = %q", rep.UsageNote)
	}
	oldGH := copilotGH
	copilotGH = filepath.Join(dir, "gh")
	t.Cleanup(func() { copilotGH = oldGH })
	stub(t, dir, "gh", `[ "$1 $2" = "auth token" ] && echo gho_from_gh`)
	rep, _ = AskWith(context.Background(), env(""), "copilot", AskOptions{VendorUsage: true})
	if !strings.Contains(rep.UsageNote, "gh's login") || !strings.Contains(rep.UsageNote, "gh auth login") {
		t.Errorf("note = %q", rep.UsageNote)
	}
}

// A Claude Code that keeps running after it answered (a slow hook) is
// stopped instead of holding up the report.
func TestClaudeThatLingersIsStopped(t *testing.T) {
	dir := t.TempDir()
	stub(t, dir, "claude", `if [ "$1" = auth ]; then echo '{"loggedIn":true,"subscriptionType":"max"}'; exit 0; fi
read -r a; read -r b
echo '{"type":"control_response","response":{"subtype":"success","request_id":"afk-models","response":{"models":[{"value":"opus"}]}}}'
echo '{"type":"control_response","response":{"subtype":"success","request_id":"afk-usage","response":{"subscription_type":"max","rate_limits_available":true,"rate_limits":{"seven_day":{"utilization":5,"resets_at":"2026-12-12T03:00:00Z"}}}}}'
exec sleep 30`)
	start := time.Now()
	rep, _ := Ask(context.Background(), Env{BinDir: dir, Home: t.TempDir()}, "claude")
	if took := time.Since(start); took > 6*time.Second {
		t.Errorf("took %s", took)
	}
	if len(rep.Windows) != 1 || rep.Windows[0].UsedPct != 5 {
		t.Errorf("claude = %+v", rep)
	}
}

// An answer from Claude Code's cached reading has no "limits"; the
// weekly limits on some models come in its model_scoped list instead.
func TestClaudeModelScopedFromCache(t *testing.T) {
	ws, _ := ParseClaudeUsage([]byte(`{"seven_day":{"utilization":40,"resets_at":"2026-12-12T03:00:00Z"},"model_scoped":[{"display_name":"Fable","utilization":91,"utilization_precise":91.4,"resets_at":"2026-12-12T03:00:00.000Z"}]}`))
	if len(ws) != 2 || ws[1].Model != "Fable" || ws[1].Minutes != 10080 || ws[1].UsedPct != 91.4 || ws[1].ResetsAt == 0 {
		t.Errorf("windows = %+v", ws)
	}
	// Not twice when both lists name it.
	ws, _ = ParseClaudeUsage([]byte(`{"seven_day":{"utilization":40},"limits":[{"kind":"weekly_scoped","group":"weekly","percent":91,"scope":{"model":{"display_name":"Fable"}}}],"model_scoped":[{"display_name":"Fable","utilization":91,"resets_at":null}]}`))
	if len(ws) != 2 {
		t.Errorf("windows = %+v", ws)
	}
}

// Extra usage on a personal plan is extra usage, never the plan's cap;
// a cap the organization switched off is no cap.
func TestClaudeCreditsOnlyForOrgSeats(t *testing.T) {
	body := []byte(`{"five_hour":null,"seven_day":null,"extra_usage":{"is_enabled":true,"monthly_limit":5000,"used_credits":100,"utilization":2}}`)
	rep := Account{Plan: "max"}
	applyClaudeLimits(&rep, body, "max")
	if len(rep.Windows) != 0 || rep.Extra == nil || rep.Extra.Limit != "50.00" {
		t.Errorf("max = %+v", rep)
	}
	rep = Account{Plan: "enterprise"}
	applyClaudeLimits(&rep, []byte(`{"extra_usage":{"is_enabled":false,"monthly_limit":5000,"used_credits":100}}`), "enterprise")
	if len(rep.Windows) != 0 || !strings.Contains(rep.UsageNote, "Settings > Usage") {
		t.Errorf("disabled = %+v", rep)
	}
}

// usedUp reports a window at 100%.
func usedUp(ws []Window) bool {
	for _, w := range ws {
		if w.Model == "" && w.UsedPct >= 100 {
			return true
		}
	}
	return false
}

// A workspace stop is its own marker, also beside a full window that will
// reset, and keeps the plan off its credits.
func TestCodexWorkspaceStopOutlastsWindows(t *testing.T) {
	var rep Account
	ParseCodexRateLimits([]byte(`{"rateLimits":{"planType":"business","primary":{"usedPercent":100,"windowDurationMins":300,"resetsAt":1798761600},"credits":{"hasCredits":true,"unlimited":false,"balance":"812"},"rateLimitReachedType":"workspace_member_usage_limit_reached"}}`), &rep)
	marker := false
	for _, w := range rep.Windows {
		if w.Label == "Workspace limit" && w.UsedPct == 100 && w.ResetsAt == 0 {
			marker = true
		}
	}
	if !marker || len(rep.Windows) != 2 {
		t.Errorf("windows = %+v", rep.Windows)
	}
	if rep.Extra == nil || !rep.Extra.Enabled || !rep.Extra.Blocked || rep.Windows[0].Label != "Workspace limit" {
		t.Errorf("extra = %+v", rep.Extra)
	}
}

// With the lookup on, a Claude Code that answered get_usage is not asked
// about again with its saved login, and its note stays.
func TestClaudeAnswerSkipsTheLookup(t *testing.T) {
	dir := t.TempDir()
	stub(t, dir, "claude", `if [ "$1" = auth ]; then echo '{"loggedIn":true,"subscriptionType":"enterprise"}'; exit 0; fi
read -r a; read -r b
echo '{"type":"control_response","response":{"subtype":"success","request_id":"afk-models","response":{"models":[{"value":"opus"}]}}}'
echo '{"type":"control_response","response":{"subtype":"success","request_id":"afk-usage","response":{"subscription_type":"enterprise","rate_limits_available":true,"rate_limits":{"five_hour":null,"seven_day":null}}}}'`)
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked++ }))
	defer srv.Close()
	old := claudeUsageURL
	claudeUsageURL = srv.URL
	t.Cleanup(func() { claudeUsageURL = old })
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"tok"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, _ := AskWith(context.Background(), Env{BinDir: dir, Home: home}, "claude", AskOptions{VendorUsage: true})
	if asked != 0 || !strings.Contains(rep.UsageNote, "Settings > Usage") {
		t.Errorf("asked %d, note %q", asked, rep.UsageNote)
	}
}
