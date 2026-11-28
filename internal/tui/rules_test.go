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
