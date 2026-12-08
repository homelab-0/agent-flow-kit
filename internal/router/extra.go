package router

import (
	"strconv"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// Extra usage is what a plan lets its CLI spend once the plan's own
// windows run out: Codex's credits, Claude's extra usage, Grok's prepaid
// balance. It is billed beyond the plan, so AFK counts it as
// pay-per-token. A spent plan whose CLI reported extra usage it can still
// draw on is a last-resort route: picked only with route.allow_metered
// on, and only when no other route is left.

// ExtraUsable reports whether a plan's extra usage, as its CLI reported
// it, is on and not known to be used up. A balance or cap AFK can't read
// as a number counts as usable: the CLI's own answer decides, and a run
// it refuses sets the plan aside like any failed run.
func ExtraUsable(x *harness.Extra) bool {
	if x == nil || !x.Enabled || x.Blocked {
		return false
	}
	if x.Unlimited {
		return true
	}
	if x.Limit != "" {
		if lim, ok := amount(x.Limit); ok {
			if spent, ok := amount(x.Spent); ok && spent >= lim {
				return false
			}
		}
		return true
	}
	if x.Balance != "" {
		if b, ok := amount(x.Balance); ok {
			return b > 0
		}
		if noDigitButZero(x.Balance) {
			// "$0.00", "0,00": nothing left, whatever the format.
			return false
		}
	}
	return true
}

// noDigitButZero reports whether a figure has digits and all are 0.
func noDigitButZero(s string) bool {
	digits := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			if r != '0' {
				return false
			}
			digits++
		}
	}
	return digits > 0
}

// amount reads a figure only when it is a plain decimal ("56656.97",
// "0", "-3.5"). Anything else (a thousands or decimal comma, a currency
// sign, "Inf") is not read: what it means is left to the CLI.
func amount(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	digits, dots := 0, 0
	for i, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '.':
			dots++
		case r == '-' && i == 0:
		default:
			return 0, false
		}
	}
	if digits == 0 || dots > 1 {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}

// OnExtra reports whether a plan pool is spent by a reading of its own
// usage, and its extra usage can still be drawn on. A pool set aside by a
// failed run is not: a run that failed on a plan with extra usage on
// failed on the extra usage too.
func OnExtra(p Pool) bool {
	return p.State == "exhausted" && !p.SetAside && !strings.HasPrefix(p.QuotaSource, "runtime_signal:") && ExtraUsable(p.Extra)
}

// ExtraText is a plan's extra usage in words: "credits 56656.97",
// "12.50 of 50 USD used", "unlimited", "on".
func ExtraText(x *harness.Extra) string {
	t := extraText(x)
	if t != "" && x.Blocked {
		t += ", blocked by the workspace"
	}
	return t
}

func extraText(x *harness.Extra) string {
	switch {
	case x == nil || !x.Enabled:
		return ""
	case x.Unlimited:
		return "unlimited"
	case x.Limit != "":
		spent := x.Spent
		if spent == "" {
			spent = "an unknown amount"
		}
		t := spent + " of " + x.Limit
		if x.Currency != "" {
			t += " " + x.Currency
		}
		return t + " used"
	case x.Balance != "":
		// As the CLI reported it: AFK doesn't reformat a figure.
		return "credits " + x.Balance
	}
	return "on"
}

// ExtraNote is the sentence said for a route on a plan's extra usage.
func ExtraNote(harness string, x *harness.Extra) string {
	t := harness + "'s plan is spent, so this run draws on its extra usage, billed beyond the plan"
	if w := ExtraText(x); w != "" && w != "on" {
		t += " (" + w + ")"
	}
	return t
}
