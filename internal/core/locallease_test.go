package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// A headless run on a local route holds the model for the run and lets
// it go after; one whose lease fails (a stopped server that won't start)
// doesn't run at all.
func TestHeadlessLocalLease(t *testing.T) {
	c, _ := testCore(t)
	ran := 0
	c.Headless = func(context.Context, []string, []string, string) ([]byte, []byte, int) {
		ran++
		return []byte(`{"result":"ok"}`), nil, 0
	}
	old := LocalLease
	t.Cleanup(func() { LocalLease = old })
	leased, released := 0, 0
	LocalLease = func(_ context.Context, _ *Core, r engine.Route, note func(string)) (func(), error) {
		leased++
		if r.Model == "broken" {
			return nil, errors.New("AFK couldn't start x again")
		}
		return func() { released++ }, nil
	}
	if _, started := c.runHeadless(context.Background(), localRoute("http://127.0.0.1:11434"), "", PrintRequest{Prompt: "hi"}, nil); !started || ran != 1 || leased != 1 || released != 1 {
		t.Fatalf("started=%v ran=%d leased=%d released=%d", started, ran, leased, released)
	}
	bad := localRoute("http://127.0.0.1:11434")
	bad.Model = "broken"
	out, started := c.runHeadless(context.Background(), bad, "", PrintRequest{Prompt: "hi"}, nil)
	if started || ran != 1 || !strings.Contains(out.LaunchError, "couldn't start x again") {
		t.Fatalf("started=%v ran=%d out=%+v", started, ran, out)
	}
	// Any other route is never leased.
	r := engine.Route{Harness: "claude", Model: "fable", LaunchClass: "claude-native"}
	c.runHeadless(context.Background(), r, "", PrintRequest{Prompt: "hi"}, nil)
	if leased != 2 {
		t.Fatalf("leased %d", leased)
	}
}
