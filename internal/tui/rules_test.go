package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// The card names the rules that shaped the routes it lists, and Why says
// what each removed.
func TestTheCardNamesTheRulesThatApplied(t *testing.T) {
	c := fixtureCard(t, -1)
	if out := ansi.Strip(renderCard(c, 80)); strings.Contains(out, "rule") {
		t.Fatalf("no rule applied, yet the card mentions one:\n%s", out)
	}
	c.Rules = []engine.RuleInfo{{Name: "security work goes to Claude", Source: "config", Use: []string{"claude"}, Applies: true, Removed: 4}}
	for _, w := range []int{80, 60} {
		if out := ansi.Strip(renderCard(c, w)); !strings.Contains(out, " rule: security work goes to Claude") {
			t.Errorf("width %d: the card doesn't name the rule:\n%s", w, out)
		}
	}
	c.Rules = append(c.Rules, engine.RuleInfo{Name: "no free tiers here", Source: "project", Never: []string{"free"}, Applies: true, Removed: 1})
	if out := ansi.Strip(renderCard(c, 80)); !strings.Contains(out, " rules: security work goes to Claude · no free tiers here") {
		t.Errorf("the card doesn't name both rules:\n%s", out)
	}
	why := ansi.Strip(join(NewTheme(true).WhyLines(c, 80)))
	for _, want := range []string{"rules", "security work goes to Claude", "use claude", "removed 4 routes", "no free tiers here", "removed 1 route", "this project's"} {
		if !strings.Contains(why, want) {
			t.Errorf("Why lacks %q:\n%s", want, why)
		}
	}
}

// Why says when a rule removed a route only because AFK couldn't tell
// which sign-in it runs on, with or without a note, and in a narrow
// window the reason takes more rows and isn't cut.
func TestWhySaysWhatARuleCouldNotTell(t *testing.T) {
	c := fixtureCard(t, -1)
	c.Rules = []engine.RuleInfo{{Name: "paid plans only", Source: "config", Use: []string{"plan"}, Applies: true, Removed: 3, Unsure: 1}}
	squash := func(w int) string {
		// The text of the box's rows, without the frame or the breaks
		// between rows.
		var words []string
		for _, l := range strings.Split(ansi.Strip(join(NewTheme(true).WhyLines(c, w))), "\n") {
			words = append(words, strings.Fields(strings.Trim(l, "│ "))...)
		}
		return strings.Join(words, " ")
	}
	for _, w := range []int{80, 40} {
		if got := squash(w); !strings.Contains(got, "removed 3 routes") || !strings.Contains(got, "1 of them because AFK can't tell which sign-in they run on") {
			t.Errorf("width %d: Why doesn't say one route was unplaced:\n%s", w, got)
		}
	}
	c.Rules[0].Removed, c.Rules[0].Unsure, c.Rules[0].Note = 1, 1, "taken to apply: too many folders"
	for _, w := range []int{80, 40} {
		got := squash(w)
		if !strings.Contains(got, "because AFK can't tell which sign-in it runs on") || !strings.Contains(got, "taken to apply, not checked in full (afk rules test)") {
			t.Errorf("width %d:\n%s", w, got)
		}
	}
}

// A rule's rows in the Config tab sit in their own group, the rule's name
// first and its parts under it.
func TestRuleRowsInTheConfigTab(t *testing.T) {
	for key, want := range map[string]string{
		"route.rule.paid plans only.name":  "paid plans only",
		"route.rule.paid plans only.task":  "  for tasks",
		"route.rule.paid plans only.repo":  "  in folder",
		"route.rule.paid plans only.use":   "  use only",
		"route.rule.paid plans only.never": "  never use",
		"route.rule.v1.2 clients.never":    "  never use",
		"project rule.no free tiers here":  "no free tiers here",
		"route rule (add)":                 cfgKnown["route rule (add)"].label,
	} {
		m := cfgInfo(key)
		if m.group != "Route rules" || m.label != want || m.desc == "" {
			t.Errorf("%s: group %q label %q desc %q", key, m.group, m.label, m.desc)
		}
	}
}
