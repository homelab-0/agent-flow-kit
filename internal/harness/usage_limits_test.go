package harness

import (
	"reflect"
	"testing"
	"time"
)

// Anthropic's answer for a Max plan on 2026-12-03 (ids left out): the
// weekly Fable limit is only in "limits", and every seven_day_<model> key
// is null.
const claudeFableAnswer = `{"five_hour":null,
 "seven_day":{"utilization":83.0,"utilization_precise":82.4,"resets_at":"2026-12-04T21:00:00.320047+00:00","limit_dollars":null},
 "seven_day_oauth_apps":null,"seven_day_opus":null,"seven_day_sonnet":null,"seven_day_cowork":null,"seven_day_omelette":null,
 "tangelo":null,"pace":null,
 "extra_usage":{"is_enabled":false,"monthly_limit":20000,"used_credits":0.0,"utilization":0.0,"currency":"USD","decimal_places":2,"disabled_reason":"out_of_credits"},
 "limits":[
  {"kind":"weekly_all","group":"weekly","percent":83,"severity":"warning","resets_at":"2026-12-04T21:00:00.320047+00:00","scope":null,"is_active":false,"percent_precise":82.4},
  {"kind":"weekly_scoped","group":"weekly","percent":100,"severity":"critical","resets_at":"2026-12-04T21:00:00.320166+00:00","scope":{"model":{"id":null,"display_name":"Fable"},"surface":null},"is_active":true,"percent_precise":100.0}],
 "weekly_scoped_shares":[{"limit_index":1,"used_percent_of_weekly":50,"allowance_percent_of_weekly":50}]}`

func TestClaudeUsageReadsTheFableLimit(t *testing.T) {
	w, x := ParseClaudeUsage([]byte(claudeFableAnswer))
	reset := time.Date(2026, 12, 4, 21, 0, 0, 0, time.UTC).Unix()
	want := []Window{
		{Minutes: 10080, UsedPct: 83, ResetsAt: reset},
		{Minutes: 10080, UsedPct: 100, ResetsAt: reset, Model: "Fable"},
	}
	if !reflect.DeepEqual(w, want) {
		t.Fatalf("windows = %+v, want %+v", w, want)
	}
	if x == nil || x.Enabled || x.Limit != "200.00" {
		t.Errorf("extra = %+v", x)
	}
}

func TestClaudeUsageWithoutFableHasNoFableFigure(t *testing.T) {
	// A plan without Fable lists no scoped limit: nothing is assumed.
	w, _ := ParseClaudeUsage([]byte(`{"five_hour":{"utilization":10},"seven_day":{"utilization":20},"seven_day_opus":null,"limits":[{"kind":"weekly_all","group":"weekly","percent":20,"scope":null}]}`))
	for _, x := range w {
		if x.Model != "" {
			t.Fatalf("a plan without a model limit got %+v", x)
		}
	}
	if len(w) != 2 {
		t.Fatalf("windows = %+v", w)
	}
}

func TestClaudeUsageReadsModelKeysOnce(t *testing.T) {
	// The older per-model keys still count, the same limit in "limits"
	// ("Claude Opus") isn't read twice, and a code name that names no
	// model (seven_day_newthing) isn't taken for one.
	w, _ := ParseClaudeUsage([]byte(`{"seven_day":{"utilization":20},
		"seven_day_opus":{"utilization":40,"resets_at":1795000000},
		"seven_day_oauth_apps":{"utilization":5},
		"seven_day_newthing":{"utilization":7},
		"limits":[{"kind":"weekly_scoped","group":"weekly","percent":40,"scope":{"model":{"display_name":"Claude Opus"}}}]}`))
	want := []Window{
		{Minutes: 10080, UsedPct: 20},
		{Minutes: 10080, UsedPct: 40, ResetsAt: 1795000000, Model: "Opus"},
	}
	if !reflect.DeepEqual(w, want) {
		t.Fatalf("windows = %+v, want %+v", w, want)
	}
}

// Codex 0.173.0's answer on a Pro plan (2026-12-03, ids left out): one
// limit, "codex"; no model (Astra or any other) has its own.
const codexProAnswer = `{"ordinaryUsageAllowed":true,
 "rateLimits":{"limitId":"codex","limitName":null,"normalModelSlug":null,"primary":{"usedPercent":3,"windowDurationMins":10080,"resetsAt":1796823268},"secondary":null,"credits":{"hasCredits":true,"unlimited":false,"balance":"56656.9766350000"},"planType":"pro"},
 "rateLimitsByLimitId":{"codex":{"limitId":"codex","primary":{"usedPercent":3,"windowDurationMins":10080,"resetsAt":1796823268},"secondary":null,"planType":"pro"}},
 "rateLimitResetCredits":{"availableCount":2,"credits":[{"id":"x","status":"available"},{"id":"y","status":"available"}]},
 "accountId":"acct-secret"}`

func TestCodexProHasOneLimit(t *testing.T) {
	var rep Account
	ParseCodexRateLimits([]byte(codexProAnswer), &rep)
	want := []Window{{Minutes: 10080, UsedPct: 3, ResetsAt: 1796823268}}
	if rep.Plan != "pro" || !reflect.DeepEqual(rep.Windows, want) {
		t.Fatalf("plan %q windows %+v", rep.Plan, rep.Windows)
	}
	if rep.Extra == nil || rep.Extra.FreeResets != 2 || rep.Extra.Balance != "56656.9766350000" {
		t.Errorf("extra = %+v", rep.Extra)
	}
}

func TestCodexModelLimitIsKeptApart(t *testing.T) {
	var rep Account
	ParseCodexRateLimits([]byte(`{"rateLimits":{"limitId":"codex","planType":"pro","primary":{"usedPercent":10,"windowDurationMins":300}},
	 "rateLimitsByLimitId":{"codex":{"limitId":"codex","primary":{"usedPercent":10,"windowDurationMins":300}},
	  "codex_spark":{"limitId":"codex_spark","limitName":"GPT-Spark","primary":{"usedPercent":60,"windowDurationMins":10080}}}}`), &rep)
	if want := []Window{{Minutes: 300, UsedPct: 10}}; !reflect.DeepEqual(rep.Windows, want) {
		t.Fatalf("windows %+v", rep.Windows)
	}
	if want := []Window{{Minutes: 10080, UsedPct: 60, Model: "GPT-Spark"}}; !reflect.DeepEqual(rep.ModelWindows, want) {
		t.Fatalf("model windows %+v", rep.ModelWindows)
	}
	// rateLimits naming another limit: the "codex" entry is the plan's.
	var other Account
	ParseCodexRateLimits([]byte(`{"rateLimits":{"limitId":"codex_spark","planType":"pro","primary":{"usedPercent":60,"windowDurationMins":10080}},
	 "rateLimitsByLimitId":{"codex":{"limitId":"codex","primary":{"usedPercent":10,"windowDurationMins":300}},
	  "codex_spark":{"limitId":"codex_spark","primary":{"usedPercent":60,"windowDurationMins":10080}}}}`), &other)
	if other.Plan != "pro" || !reflect.DeepEqual(other.Windows, []Window{{Minutes: 300, UsedPct: 10}}) ||
		!reflect.DeepEqual(other.ModelWindows, []Window{{Minutes: 10080, UsedPct: 60, Model: "codex_spark"}}) {
		t.Fatalf("plan %q windows %+v %+v", other.Plan, other.Windows, other.ModelWindows)
	}
	// rateLimits naming another limit and no "codex" entry: no plan
	// figure, and that limit stays a model's.
	var only Account
	ParseCodexRateLimits([]byte(`{"rateLimits":{"limitId":"codex_spark","planType":"pro","primary":{"usedPercent":60,"windowDurationMins":10080}},"rateLimitsByLimitId":{}}`), &only)
	if len(only.Windows) != 0 || len(only.ModelWindows) != 1 || only.ModelWindows[0].Model != "codex_spark" {
		t.Fatalf("windows %+v %+v", only.Windows, only.ModelWindows)
	}
}

func TestParseDevinPlan(t *testing.T) {
	for in, want := range map[string]string{
		"Logged in as someone\nTier: Devin Teams\nPlan: Teams\nUser: u-123\n": "Teams",
		"Logged in; Tier: Devin Pro":                                          "Devin Pro",
		"Not logged in":                                                       "",
	} {
		if got := ParseDevinPlan([]byte(in)); got != want {
			t.Errorf("ParseDevinPlan(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseCursorPlan(t *testing.T) {
	for in, want := range map[string]string{
		`{"subscriptionTier":"pro","userEmail":"a@b.c"}`: "pro",
		`{"subscriptionTier":null}`:                      "",
		`not json`:                                       "",
	} {
		if got := ParseCursorPlan([]byte(in)); got != want {
			t.Errorf("ParseCursorPlan(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestModelKey(t *testing.T) {
	for in, want := range map[string]string{"Fable": "fable", "Claude Fable": "fable", "Fable 5": "fable", " fable ": "fable", "": ""} {
		if got := ModelKey(in); got != want {
			t.Errorf("ModelKey(%q) = %q, want %q", in, got, want)
		}
	}
}
