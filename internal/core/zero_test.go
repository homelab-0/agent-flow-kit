package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bench"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/modelprice"
)

func freeOpenCode(t *testing.T, c *Core) {
	t.Helper()
	c.Accounts = func(_ context.Context, h string) (harness.Account, bool) {
		if h != "opencode" {
			return harness.Account{}, false
		}
		return harness.Account{ModelsKnown: true, Models: []string{"opencode/big-pickle", "opencode/fake-free"}}, true
	}
	s := modelprice.Snapshot{Checked: c.now().Add(-time.Second), Models: map[string]string{"opencode/big-pickle": "free", "opencode/fake-free": "metered"}}
	if err := s.Save(bench.CatalogPath(c.Home, c.Getenv)); err != nil {
		t.Fatal(err)
	}
}

func TestStrictCostRouting(t *testing.T) {
	c := rulesCore(t, "[route]\nzero_spend=true\nallow_metered=true\n")
	freeOpenCode(t, c)
	pick, _, err := c.PickRoute(t.Context(), engine.RouteFlags{}, "fix the test")
	if err != nil || pick.Harness != "opencode" || pick.Model != "opencode/big-pickle" || pick.CostClass != "free" {
		t.Fatalf("%+v %v", pick, err)
	}
	for _, f := range []engine.RouteFlags{{Harness: "claude", Model: "opus"}, {Harness: "opencode", Model: "opencode/fake-free"}, {Harness: "opencode", Model: "other/big-pickle"}} {
		if _, _, err := c.PickRoute(t.Context(), f, "fix the test"); err == nil || !strings.Contains(err.Error(), "route.zero_spend") {
			t.Errorf("unsafe pin: %v %v", f, err)
		}
	}
	pin, _, err := c.PickRoute(t.Context(), engine.RouteFlags{Harness: "opencode", Model: "opencode/big-pickle"}, "fix the test")
	if err != nil || pin.CostClass != "free" {
		t.Fatalf("pin %+v %v", pin, err)
	}
	if err := c.admitCost(t.Context(), pin, nil); err != nil {
		t.Fatal(err)
	}
	c.Accounts = func(context.Context, string) (harness.Account, bool) { return harness.Account{}, false }
	if err := c.admitCost(t.Context(), pick, nil); err == nil {
		t.Fatal("delisted model launched")
	}
	freeOpenCode(t, c)
	if err := (modelprice.Snapshot{Checked: c.now(), Models: map[string]string{"opencode/big-pickle": "metered"}}).Save(bench.CatalogPath(c.Home, c.Getenv)); err != nil {
		t.Fatal(err)
	}
	if err := c.admitCost(t.Context(), pick, nil); err == nil {
		t.Fatal("price change ignored")
	}
	if _, _, err := c.PickRoute(t.Context(), engine.RouteFlags{}, "fix the test"); err == nil {
		t.Fatal("unexpected fallback")
	}
}

func TestZeroSpendPrintRechecksPriceBeforeStarting(t *testing.T) {
	c := rulesCore(t, "[route]\nzero_spend=true\n")
	freeOpenCode(t, c)
	starts := 0
	c.Headless = func(_ context.Context, argv, _ []string, _ string) ([]byte, []byte, int) {
		starts++
		if !strings.Contains(strings.Join(argv, " "), "run --format json -m opencode/big-pickle ") {
			t.Fatalf("wrong model: %q", argv)
		}
		return []byte(`{"type":"text","part":{"type":"text","text":"done"}}` + "\n"), nil, 0
	}
	req := PrintRequest{Prompt: "fix the failing test"}
	res, err := c.Print(t.Context(), req, nil)
	if err != nil || !res.OK || res.Output != "done" || starts != 1 {
		t.Fatalf("free run: %+v %v, starts=%d", res, err, starts)
	}
	attempts := 0
	req.BeforeAttempt = func(context.Context, engine.Route) error {
		attempts++
		s := modelprice.Snapshot{Checked: c.now(), Models: map[string]string{"opencode/big-pickle": modelprice.Metered}}
		if err := s.Save(bench.CatalogPath(c.Home, c.Getenv)); err != nil {
			t.Fatal(err)
		}
		return nil
	}
	res, err = c.Print(t.Context(), req, nil)
	if err != nil || !res.AdmissionDenied || res.Launched || starts != 1 || attempts != 1 || !strings.Contains(res.Error, "verified zero price") {
		t.Fatalf("price changed: %+v %v, starts=%d attempts=%d", res, err, starts, attempts)
	}
}
